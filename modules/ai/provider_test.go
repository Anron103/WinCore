package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "sk-test-DO-NOT-LEAK-0123456789"

// envMap turns a fixed map into the getenv function loadProviderConfig takes,
// so configuration is tested without mutating the process environment.
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadProviderConfig(t *testing.T) {
	cfg, err := loadProviderConfig(envMap(map[string]string{
		envBaseURL: " https://api.example.com/v1 ",
		envModel:   " some-model ",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.BaseURL != "https://api.example.com/v1" || cfg.Model != "some-model" {
		t.Errorf("cfg = %+v, want the trimmed values", cfg)
	}
}

// Neither setting has a default: a default base URL would hardcode the vendor
// this module exists not to name, and a default model would be a name only one
// provider recognises. Both must therefore fail Start with a clear message.
func TestLoadProviderConfigRejectsBadConfiguration(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no base url", map[string]string{envModel: "m"}, envBaseURL},
		{"no model", map[string]string{envBaseURL: "https://api.example.com/v1"}, envModel},
		{"blank base url", map[string]string{envBaseURL: "   ", envModel: "m"}, envBaseURL},
		{"not a url", map[string]string{envBaseURL: "api.example.com", envModel: "m"}, "http or https"},
		{"wrong scheme", map[string]string{envBaseURL: "ftp://api.example.com", envModel: "m"}, "http or https"},
		{"no host", map[string]string{envBaseURL: "https:///v1", envModel: "m"}, "no host"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadProviderConfig(envMap(tc.env))
			if err == nil {
				t.Fatalf("load(%v) succeeded, want an error", tc.env)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestCompletionsEndpoint(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com/v1":                      "https://api.example.com/v1/chat/completions",
		"https://api.example.com/v1/":                     "https://api.example.com/v1/chat/completions",
		"https://api.example.com/openai/v1//":             "https://api.example.com/openai/v1/chat/completions",
		"https://api.example.com/v1/chat/completions":     "https://api.example.com/v1/chat/completions",
		" https://api.example.com/v1/chat/completions/  ": "https://api.example.com/v1/chat/completions",
		"http://localhost:11434/v1":                       "http://localhost:11434/v1/chat/completions",
	}
	for base, want := range cases {
		if got := completionsEndpoint(base); got != want {
			t.Errorf("completionsEndpoint(%q) = %q, want %q", base, got, want)
		}
	}
}

// The happy path, against a real HTTP server speaking the OpenAI-compatible
// shape: the request carries the key as a bearer token (and nowhere else), the
// model and the parameters, and the answer comes back as text.
func TestHTTPCompleterSendsAndReturnsCompletion(t *testing.T) {
	var gotAuth, gotPath, gotType string
	var gotBody chatRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath, gotType = r.Header.Get("Authorization"), r.URL.Path, r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if q := r.URL.RawQuery; q != "" {
			t.Errorf("request carried a query string %q; the key must travel in a header only", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"some-model","choices":[{"message":{"role":"assistant","content":"hello there"}}]}`)
	}))
	defer srv.Close()

	temp := 0.25
	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL + "/v1", Model: "some-model"}, testKey, srv.Client())
	got, err := c.Complete(context.Background(), completion{
		Prompt: "say hello", System: "be terse", Model: "some-model", MaxTokens: 16, Temperature: &temp,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "hello there" {
		t.Errorf("completion = %q, want %q", got, "hello there")
	}
	if gotAuth != "Bearer "+testKey {
		t.Errorf("Authorization = %q, want a bearer token", gotAuth)
	}
	if gotPath != "/v1"+chatCompletionsPath {
		t.Errorf("path = %q, want %q", gotPath, "/v1"+chatCompletionsPath)
	}
	if gotType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotType)
	}
	if gotBody.Model != "some-model" || gotBody.MaxTokens != 16 || gotBody.Temperature == nil || *gotBody.Temperature != 0.25 {
		t.Errorf("request body = %+v, want the completion's parameters", gotBody)
	}
	if len(gotBody.Messages) != 2 ||
		gotBody.Messages[0].Role != "system" || gotBody.Messages[0].Content != "be terse" ||
		gotBody.Messages[1].Role != "user" || gotBody.Messages[1].Content != "say hello" {
		t.Errorf("messages = %+v, want the system instruction then the prompt", gotBody.Messages)
	}
}

// Without a system instruction there is exactly one message, so a provider that
// rejects an empty system turn is never sent one.
func TestHTTPCompleterOmitsEmptySystemMessage(t *testing.T) {
	got := messagesFor(completion{Prompt: "hi"})
	if len(got) != 1 || got[0].Role != "user" {
		t.Fatalf("messages = %+v, want just the user prompt", got)
	}
}

// A provider refusal is an ordinary error carrying the status and the
// provider's own explanation — the caller turns it into a failed result event.
func TestHTTPCompleterReportsProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"unknown model 'nope'"}}`)
	}))
	defer srv.Close()

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	_, err := c.Complete(context.Background(), completion{Prompt: "hi", Model: "nope"})
	if err == nil {
		t.Fatal("Complete succeeded against a 400")
	}
	var perr *providerError
	if !errors.As(err, &perr) {
		t.Fatalf("error is %T, want *providerError", err)
	}
	if perr.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", perr.StatusCode)
	}
	if !strings.Contains(err.Error(), "unknown model") {
		t.Errorf("error = %q, want the provider's own message", err)
	}
}

// A non-JSON error body is still reported, so an HTML error page from a proxy
// does not become a silent, unexplained failure.
func TestHTTPCompleterReportsNonJSONErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream unavailable")
	}))
	defer srv.Close()

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	_, err := c.Complete(context.Background(), completion{Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "upstream unavailable") {
		t.Fatalf("error = %v, want the raw body quoted", err)
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("error = %q, want the status code", err)
	}
}

// Some providers answer 200 with an error object. That is a failure too.
func TestHTTPCompleterReportsErrorObjectOn200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"error":{"message":"content policy"}}`)
	}))
	defer srv.Close()

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	if _, err := c.Complete(context.Background(), completion{Prompt: "hi"}); err == nil ||
		!strings.Contains(err.Error(), "content policy") {
		t.Fatalf("error = %v, want the error object reported", err)
	}
}

func TestHTTPCompleterReportsEmptyChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	defer srv.Close()

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	if _, err := c.Complete(context.Background(), completion{Prompt: "hi"}); err == nil ||
		!strings.Contains(err.Error(), "no completion") {
		t.Fatalf("error = %v, want an empty-choices error", err)
	}
}

// The constraint, at the provider boundary: a provider that echoes the key back
// in its error body must not get it into an error this module then logs or
// publishes.
func TestHTTPCompleterNeverEchoesTheAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		// The unhelpful-but-real shape: the provider quotes the credential it
		// rejected.
		_, _ = io.WriteString(w, `{"error":{"message":"invalid api key `+testKey+`"}}`)
	}))
	defer srv.Close()

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	_, err := c.Complete(context.Background(), completion{Prompt: "hi"})
	if err == nil {
		t.Fatal("Complete succeeded against a 401")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("the API key came back in the error: %v", err)
	}
	if !strings.Contains(err.Error(), "<redacted>") {
		t.Errorf("error = %q, want a <redacted> marker where the key was", err)
	}
}

// A provider error body cannot fill a log line or a result event.
func TestHTTPCompleterTruncatesHugeErrorBodies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, strings.Repeat("x", 100_000))
	}))
	defer srv.Close()

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	_, err := c.Complete(context.Background(), completion{Prompt: "hi"})
	if err == nil {
		t.Fatal("Complete succeeded against a 500")
	}
	if len(err.Error()) > maxErrorBody+64 {
		t.Errorf("error is %d bytes; it must be bounded", len(err.Error()))
	}
}

// A provider that stops answering costs one deadline, not a stuck goroutine.
func TestHTTPCompleterHonoursContextDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)

	c := newHTTPCompleter(providerConfig{BaseURL: srv.URL}, testKey, srv.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := c.Complete(ctx, completion{Prompt: "hi"})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Complete succeeded despite the deadline")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Complete did not return after its context deadline")
	}
}

// HealthCheck's provider half: an answer — even a refusal — means the provider
// is there. Only silence, a rejected key, a wrong route, or an outage mean it
// is not.
func TestReachableAfter(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"success", nil, true},
		{"rate limited", &providerError{StatusCode: http.StatusTooManyRequests}, true},
		{"bad request", &providerError{StatusCode: http.StatusBadRequest}, true},
		{"unauthorized", &providerError{StatusCode: http.StatusUnauthorized}, false},
		{"forbidden", &providerError{StatusCode: http.StatusForbidden}, false},
		{"not found", &providerError{StatusCode: http.StatusNotFound}, false},
		{"server error", &providerError{StatusCode: http.StatusServiceUnavailable}, false},
		{"transport error", errors.New("dial tcp: connection refused"), false},
		{"wrapped provider error", errors.Join(errors.New("ctx"), &providerError{StatusCode: 429}), true},
	}
	for _, tc := range cases {
		if got := reachableAfter(tc.err); got != tc.want {
			t.Errorf("%s: reachableAfter = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate(short) = %q, want it unchanged", got)
	}
	got := truncate("0123456789", 4)
	if !strings.HasPrefix(got, "0123") || got == "0123456789" {
		t.Errorf("truncate = %q, want a bounded, marked string", got)
	}
}

func TestProviderErrorMessage(t *testing.T) {
	if got := (&providerError{StatusCode: 503}).Error(); !strings.Contains(got, "503") {
		t.Errorf("error = %q, want the status code", got)
	}
	if got := (&providerError{StatusCode: 400, Message: "why"}).Error(); !strings.Contains(got, "why") {
		t.Errorf("error = %q, want the provider's message", got)
	}
}
