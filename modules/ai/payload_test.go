package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Both topics must sit in this module's own namespace, or Core rejects the
// publish outright (grpcmodule.checkTopicScope).
func TestTopicsAreInThisModulesNamespace(t *testing.T) {
	for _, topic := range []string{topicCompletionRequest, topicCompletionResult} {
		prefix := "module." + moduleID + "."
		if !strings.HasPrefix(topic, prefix) || topic == prefix {
			t.Errorf("topic %q is outside the %q namespace Core enforces", topic, prefix)
		}
	}
	if topicCompletionRequest != "module.ai.completion_request" {
		t.Errorf("request topic = %q, want module.ai.completion_request", topicCompletionRequest)
	}
	if topicCompletionResult != "module.ai.completion_result" {
		t.Errorf("result topic = %q, want module.ai.completion_result", topicCompletionResult)
	}
}

// The minimum a publisher has to send is a prompt.
func TestParseCompletionRequestMinimal(t *testing.T) {
	req, err := parseCompletionRequest([]byte(`{"prompt":"say hello"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Prompt != "say hello" {
		t.Errorf("prompt = %q, want %q", req.Prompt, "say hello")
	}
	if req.RequestID != "" || req.Model != "" || req.MaxTokens != 0 || req.Temperature != nil {
		t.Errorf("unset optional fields came back populated: %+v", req)
	}
}

func TestParseCompletionRequestFullAndIgnoresUnknownFields(t *testing.T) {
	payload := []byte(`{
		"request_id": "digest-1",
		"prompt": "summarise",
		"system": "be terse",
		"model": "some-model",
		"max_tokens": 400,
		"temperature": 0,
		"future_field": {"added": "later"}
	}`)
	req, err := parseCompletionRequest(payload)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.RequestID != "digest-1" || req.System != "be terse" || req.Model != "some-model" || req.MaxTokens != 400 {
		t.Errorf("parsed = %+v, want the payload's values", req)
	}
	// An explicit temperature of 0 must be distinguishable from "not
	// specified", or a caller can never ask for a deterministic completion.
	if req.Temperature == nil {
		t.Fatal("temperature 0 was parsed as unset; it must be distinguishable from absent")
	}
	if *req.Temperature != 0 {
		t.Errorf("temperature = %v, want 0", *req.Temperature)
	}
}

func TestParseCompletionRequestRejectsBadPayloads(t *testing.T) {
	cases := []struct {
		name    string
		payload []byte
		want    string
	}{
		{"empty", nil, "payload is empty"},
		{"not json", []byte(`not json`), "invalid JSON"},
		{"no prompt", []byte(`{"model":"x"}`), "prompt is required"},
		{"empty prompt", []byte(`{"prompt":""}`), "prompt is required"},
		{"negative max_tokens", []byte(`{"prompt":"hi","max_tokens":-1}`), "negative"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCompletionRequest(tc.payload)
			if err == nil {
				t.Fatalf("parse(%s) succeeded, want an error", tc.payload)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

// A result is correlated by the caller's own request_id when it supplied one,
// and by the Core-assigned event id otherwise — so there is always something to
// match on, including for a request too malformed to read an id from.
func TestCorrelationID(t *testing.T) {
	if got := correlationID("mine", "evt-1"); got != "mine" {
		t.Errorf("with a request_id: %q, want %q", got, "mine")
	}
	if got := correlationID("", "evt-1"); got != "evt-1" {
		t.Errorf("without a request_id: %q, want the event id %q", got, "evt-1")
	}
	if got := correlationID("", ""); got != "" {
		t.Errorf("with neither: %q, want empty", got)
	}
}

// The request's own model wins; the module's configured model is the fallback.
func TestCompletionResolvesModel(t *testing.T) {
	req := completionRequest{Prompt: "hi"}
	if got := req.completion("configured").Model; got != "configured" {
		t.Errorf("model = %q, want the configured default", got)
	}
	req.Model = "override"
	if got := req.completion("configured").Model; got != "override" {
		t.Errorf("model = %q, want the per-request override", got)
	}
}

func TestCompletionCarriesParameters(t *testing.T) {
	temp := 0.2
	req := completionRequest{Prompt: "hi", System: "sys", MaxTokens: 12, Temperature: &temp}
	got := req.completion("m")
	if got.Prompt != "hi" || got.System != "sys" || got.MaxTokens != 12 {
		t.Errorf("completion = %+v, want the request's parameters", got)
	}
	if got.Temperature == nil || *got.Temperature != 0.2 {
		t.Errorf("temperature = %v, want 0.2", got.Temperature)
	}
}

// The result payload is what every consumer branches on, so its JSON shape is
// pinned here: ok always present, and the optional halves omitted rather than
// sent empty.
func TestCompletionResultJSONShape(t *testing.T) {
	ok, err := json.Marshal(completionResult{
		RequestID: "r1", EventID: "e1", OK: true, Completion: "hello", Model: "m",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"request_id":"r1"`, `"event_id":"e1"`, `"ok":true`, `"completion":"hello"`, `"model":"m"`} {
		if !strings.Contains(string(ok), want) {
			t.Errorf("success result %s is missing %s", ok, want)
		}
	}
	if strings.Contains(string(ok), `"error"`) {
		t.Errorf("success result %s carries an error field", ok)
	}

	failed, err := json.Marshal(completionResult{RequestID: "r1", EventID: "e1", OK: false, Error: "boom"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"ok":false`, `"error":"boom"`} {
		if !strings.Contains(string(failed), want) {
			t.Errorf("failed result %s is missing %s", failed, want)
		}
	}
	if strings.Contains(string(failed), `"completion"`) {
		t.Errorf("failed result %s carries a completion field", failed)
	}
}
