package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"nexuscore/proto/modulekit"
	"strings"
)

// completer is this module's internal AI interface: one prompt in, one
// completion out. It is the seam the module is built around, and it names no
// vendor — a second provider is a second implementation of these two lines and
// nothing else changes.
//
// It takes the provider-neutral completion struct rather than a bare prompt
// string because a completion_request payload carries parameters as well as a
// prompt; every field of completion has a direct equivalent in any
// chat-completions API, so the interface stays as portable as a bare string
// would have been.
type completer interface {
	Complete(ctx context.Context, req completion) (string, error)
}

// completion is one request in provider-neutral terms.
type completion struct {
	// Prompt is the user message. Never empty by the time it gets here.
	Prompt string
	// System is an optional instruction message sent ahead of Prompt.
	System string
	// Model is already resolved: the request's override or the module's
	// configured default.
	Model string
	// MaxTokens caps the completion length; zero leaves it to the provider.
	MaxTokens int
	// Temperature is nil when the caller did not specify one, which must leave
	// the provider's own default alone rather than send a zero.
	Temperature *float64
}

// providerConfig is the non-secret half of this module's configuration. It
// arrives over the environment at spawn time, per the contract's rule that only
// live traffic travels over gRPC (proto/module.proto, CoreService).
//
// Neither field has a default. A default base URL would be a vendor hardcoded
// into a module whose whole point is not naming one, and a default model would
// be a name that only one provider recognises.
type providerConfig struct {
	// BaseURL is the root of an OpenAI-compatible API, e.g.
	// "https://api.example.com/v1". The full chat-completions URL is derived
	// from it (see completionsEndpoint).
	BaseURL string
	// Model is the model name sent with each request when the request itself
	// does not override it.
	Model string
}

// chatCompletionsPath is the one path shape this implementation speaks. It is
// the de-facto standard chat-completions route that multiple providers serve
// under their own base URLs, which is what makes a single implementation
// reusable across them.
const chatCompletionsPath = "/chat/completions"

// maxErrorBody caps how much of a provider's error response is quoted back in
// an error, so one unhappy provider cannot fill the log or a result event.
const maxErrorBody = 512

// loadProviderConfig reads the two non-secret settings from the environment and
// validates them, so a misconfiguration is a clear Start failure rather than a
// module that comes up and fails every request.
func loadProviderConfig(getenv func(string) string) (providerConfig, error) {
	// Per *instance*, not per binary: two AI instances are two providers, and
	// before this they read one pair of variables and were the same provider
	// twice. See modules/notepadpp/folder.go.
	baseURL, envBaseURL := modulekit.SettingFrom(getenv, moduleID, defaultModuleID, settingBaseURL)
	model, envModel := modulekit.SettingFrom(getenv, moduleID, defaultModuleID, settingModel)
	cfg := providerConfig{
		BaseURL: baseURL,
		Model:   model,
	}
	if cfg.BaseURL == "" {
		return providerConfig{}, fmt.Errorf("ai: %s is not set; it must be the base URL of an "+
			"OpenAI-compatible API (e.g. https://api.example.com/v1)", envBaseURL)
	}
	if cfg.Model == "" {
		return providerConfig{}, fmt.Errorf("ai: %s is not set; it must be a model name the "+
			"configured provider recognises", envModel)
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return providerConfig{}, fmt.Errorf("ai: %s is not a valid URL: %w", envBaseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return providerConfig{}, fmt.Errorf("ai: %s must be an http or https URL, got %q", envBaseURL, cfg.BaseURL)
	}
	if u.Host == "" {
		return providerConfig{}, fmt.Errorf("ai: %s has no host: %q", envBaseURL, cfg.BaseURL)
	}
	return cfg, nil
}

// completionsEndpoint turns a configured base URL into the chat-completions
// URL. A base URL that already names the route is accepted as-is, because an
// operator handed "the endpoint" is at least as likely to paste the whole thing
// as the root of it, and silently posting to ".../chat/completions/chat/completions"
// would be a confusing way to find that out.
func completionsEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, chatCompletionsPath) {
		return base
	}
	return base + chatCompletionsPath
}

// providerError is a response the provider rejected the request with. It is
// separate from a transport error because the two mean different things to
// HealthCheck: a provider that answers "400" is reachable, one that does not
// answer at all is not (see reachableAfter).
type providerError struct {
	StatusCode int
	// Message is the provider's own explanation, already truncated and
	// scrubbed of the API key.
	Message string
}

func (e *providerError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("provider returned %d", e.StatusCode)
	}
	return fmt.Sprintf("provider returned %d: %s", e.StatusCode, e.Message)
}

// reachableAfter reports what one completion attempt says about the provider
// being usable at all, which is the half of HealthCheck this module cannot know
// any other way.
//
// The rule is the same one the Telegram module applies to its poll loop: an
// answer — even a refusal — means the provider is there. So a 429 is healthy
// (being rate-limited means we are being served) and so is a 400 (one bad
// request says nothing about the next). A transport error, a 401/403 (the key
// is wrong or revoked), a 404 (the base URL does not serve this route) and any
// 5xx are not.
func reachableAfter(err error) bool {
	if err == nil {
		return true
	}
	var perr *providerError
	if !errors.As(err, &perr) {
		// A transport error, a timeout, or a malformed response body: nothing
		// usable came back.
		return false
	}
	switch {
	case perr.StatusCode == http.StatusUnauthorized,
		perr.StatusCode == http.StatusForbidden,
		perr.StatusCode == http.StatusNotFound,
		perr.StatusCode >= http.StatusInternalServerError:
		return false
	default:
		return true
	}
}

// httpCompleter is the one concrete completer wired up: an OpenAI-compatible
// chat-completions endpoint over HTTP. That request shape was chosen because
// several providers serve it under their own base URLs, so this single
// implementation is not locked to the vendor that originated it.
type httpCompleter struct {
	client   *http.Client
	endpoint string
	// apiKey is sent as a bearer token and never appears anywhere else: not in
	// a URL, not in a log line, and not in an error — every error this type
	// builds from foreign text is scrubbed of it first.
	apiKey string
}

// newHTTPCompleter builds the provider client for one Start.
func newHTTPCompleter(cfg providerConfig, apiKey string, client *http.Client) completer {
	return &httpCompleter{
		client:   client,
		endpoint: completionsEndpoint(cfg.BaseURL),
		apiKey:   apiKey,
	}
}

// chatRequest is the OpenAI-compatible request body.
type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatResponse is the part of the OpenAI-compatible response body this module
// reads. Everything else the provider sends is ignored, so a provider with
// extra fields — or extra choices — needs no change here.
type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Complete sends one chat-completions request and returns the generated text.
//
// Every failure is returned as an error, never a panic and never a retry loop:
// the caller turns it into a failed result event, which is what a caller
// waiting on a completion needs to see. ctx carries the deadline, so a provider
// that stops responding costs one timeout rather than a stuck goroutine.
func (c *httpCompleter) Complete(ctx context.Context, req completion) (string, error) {
	body, err := json.Marshal(chatRequest{
		Model:       req.Model,
		Messages:    messagesFor(req),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	})
	if err != nil {
		return "", fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	// The key travels in a header and nowhere else — never in the URL, which
	// is the thing that ends up in logs and error messages.
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.client.Do(httpReq)
	if err != nil {
		// A URL in a transport error is this module's own endpoint, which is
		// not a secret — but scrub anyway: the constraint is that the key
		// cannot appear in an error, and an error built elsewhere is exactly
		// the case that cannot be reasoned about locally.
		return "", modulekit.Scrub(err, c.apiKey)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", &providerError{StatusCode: resp.StatusCode, Message: errorMessage(resp.Body, c.apiKey)}
	}

	var decoded chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return "", fmt.Errorf("decode response: %w", modulekit.Scrub(err, c.apiKey))
	}
	// Some providers answer 200 with an error object rather than a status code.
	if decoded.Error != nil && decoded.Error.Message != "" {
		return "", &providerError{
			StatusCode: resp.StatusCode,
			Message:    truncate(modulekit.ScrubString(decoded.Error.Message, c.apiKey), maxErrorBody),
		}
	}
	if len(decoded.Choices) == 0 {
		return "", errors.New("provider returned no completion choices")
	}
	return decoded.Choices[0].Message.Content, nil
}

// messagesFor builds the message list: the optional system instruction, then
// the prompt.
func messagesFor(req completion) []chatMessage {
	msgs := make([]chatMessage, 0, 2)
	if req.System != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: req.System})
	}
	return append(msgs, chatMessage{Role: "user", Content: req.Prompt})
}

// errorMessage extracts a human-readable explanation from an error response
// body, preferring the standard {"error":{"message":…}} shape and falling back
// to the raw text. The result is bounded and scrubbed, because it is foreign
// text that ends up in a log line and in a result event.
func errorMessage(body io.Reader, apiKey string) string {
	raw, err := io.ReadAll(io.LimitReader(body, maxErrorBody))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var decoded chatResponse
	if err := json.Unmarshal(raw, &decoded); err == nil && decoded.Error != nil && decoded.Error.Message != "" {
		return truncate(modulekit.ScrubString(decoded.Error.Message, apiKey), maxErrorBody)
	}
	return truncate(modulekit.ScrubString(strings.TrimSpace(string(raw)), apiKey), maxErrorBody)
}

// truncate bounds a foreign string, marking that it was cut so a reader does
// not mistake the tail for the whole message.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
