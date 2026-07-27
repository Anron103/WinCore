package main

import (
	"encoding/json"
	"errors"
	"fmt"
)

// The two topics this module owns. Both sit in the "module.<module_id>."
// namespace the contract requires (Core rejects anything else on publish —
// see proto/module.proto, Event.topic).
const (
	// topicCompletionRequest is the request for one completion. This module
	// subscribes to it; anything on the bus may publish it. Payload is a JSON
	// completionRequest.
	topicCompletionRequest = "module." + moduleID + ".completion_request"

	// topicCompletionResult carries the answer to exactly one
	// topicCompletionRequest, published by this module. Payload is a JSON
	// completionResult. Every request produces one of these, success or
	// failure — see resultFor.
	topicCompletionResult = "module." + moduleID + ".completion_result"
)

// completionRequest is the JSON payload of a topicCompletionRequest event: the
// prompt, plus the parameters a caller may want to vary per request.
//
//	{"prompt": "summarise this thread"}
//	{"request_id": "digest-2026-07-27", "prompt": "…", "max_tokens": 400}
//
// Only prompt is required. Everything else is optional, so fields can be added
// later without breaking an existing publisher — the same additive-only rule
// the proto contract states. Unknown fields are ignored.
//
// The parameters are deliberately the provider-neutral ones: every field here
// has a direct equivalent in any chat-completions API, so a second provider
// implementation would not need the payload to change.
type completionRequest struct {
	// RequestID is the caller's own correlation key, echoed back on the
	// result. It is optional: without one the result is correlated by the
	// Core-assigned id of the request event instead, which the publisher gets
	// back from PublishEvent. See correlationID.
	RequestID string `json:"request_id,omitempty"`

	// Prompt is the user message to complete. Required.
	Prompt string `json:"prompt"`

	// System is an optional system/instruction message sent ahead of the
	// prompt.
	System string `json:"system,omitempty"`

	// Model overrides the model this module was configured with, for this one
	// request. Empty means the configured default.
	Model string `json:"model,omitempty"`

	// MaxTokens caps the length of the completion. Zero means the provider's
	// own default.
	MaxTokens int `json:"max_tokens,omitempty"`

	// Temperature is a pointer so that an explicit 0 (fully deterministic) is
	// distinguishable from "not specified", which must leave the provider's
	// default alone.
	Temperature *float64 `json:"temperature,omitempty"`
}

// completionResult is the JSON payload of a topicCompletionResult event.
//
//	{"request_id": "…", "event_id": "…", "ok": true,
//	 "completion": "…", "model": "…"}
//	{"request_id": "…", "event_id": "…", "ok": false,
//	 "error": "provider returned 503: upstream unavailable"}
//
// ok is what a caller branches on. A failure — a malformed request, a timeout,
// or anything the provider said no to — arrives here as ok:false with a
// human-readable error, never as silence and never as a crashed module.
//
// The API key is never part of this payload, in either branch: error text is
// scrubbed before it is set (see scrub).
type completionResult struct {
	// RequestID correlates this result with its request: the request's own
	// request_id when it supplied one, otherwise the Core-assigned id of the
	// request event.
	RequestID string `json:"request_id"`

	// EventID is always the Core-assigned id of the request event, so a caller
	// that published without a request_id — and a caller that used one — can
	// both correlate.
	EventID string `json:"event_id,omitempty"`

	OK bool `json:"ok"`

	// Completion is the generated text. Present (though possibly empty, if
	// that is what the provider returned) when ok is true.
	Completion string `json:"completion,omitempty"`

	// Model is the model the request was actually sent with: the request's
	// override, or the module's configured default.
	Model string `json:"model,omitempty"`

	// Error explains the failure when ok is false, and is empty otherwise.
	Error string `json:"error,omitempty"`
}

// errEmptyCompletionRequest reports a payload that carried no JSON at all,
// which is worth distinguishing from a well-formed but invalid one.
var errEmptyCompletionRequest = errors.New("completion request: payload is empty")

// parseCompletionRequest decodes and validates one request. It returns a
// descriptive error rather than a partially-filled request, so the caller never
// reaches the provider with one — and answers with a failed result instead.
func parseCompletionRequest(payload []byte) (completionRequest, error) {
	if len(payload) == 0 {
		return completionRequest{}, errEmptyCompletionRequest
	}
	var req completionRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return completionRequest{}, fmt.Errorf("completion request: invalid JSON: %w", err)
	}
	if req.Prompt == "" {
		return completionRequest{}, errors.New("completion request: prompt is required")
	}
	if req.MaxTokens < 0 {
		return completionRequest{}, fmt.Errorf("completion request: max_tokens %d is negative", req.MaxTokens)
	}
	return req, nil
}

// correlationID is the id a result is matched to its request by: the caller's
// own request_id when it supplied one, and otherwise the id Core assigned to
// the request event — which the publisher received back from PublishEvent, so
// there is always something to correlate on even for a request that carried no
// id of its own, or one so malformed that its id could not be read.
func correlationID(requestID, eventID string) string {
	if requestID != "" {
		return requestID
	}
	return eventID
}

// completion converts a validated request into the provider-neutral form the
// completer takes, resolving the model against the module's configured default.
func (r completionRequest) completion(defaultModel string) completion {
	model := r.Model
	if model == "" {
		model = defaultModel
	}
	return completion{
		Prompt:      r.Prompt,
		System:      r.System,
		Model:       model,
		MaxTokens:   r.MaxTokens,
		Temperature: r.Temperature,
	}
}
