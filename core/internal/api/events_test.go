package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
)

func eventsServer(t *testing.T, events int) http.Handler {
	t.Helper()
	st := memstore.New()
	for i := range events {
		if err := st.SaveEvent(context.Background(), eventbus.Event{
			ID: fmt.Sprintf("evt-%05d", i), Topic: "t", Source: "s",
		}); err != nil {
			t.Fatal(err)
		}
	}
	srv := New(eventbus.New(8), st, module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")),
		Config{}, quietLogger())
	return srv.Handler()
}

// BUG-15: ?limit= accepted any positive integer and pgstore applied LIMIT only
// when > 0, with no ceiling. ?limit=1000000000 loads the whole events table
// into memory and JSON-encodes it. Admin-authenticated, so self-inflicted
// rather than anonymous — but handleListRuns bounds its default and this
// bounded nothing.
func TestEventLimitIsClamped(t *testing.T) {
	h := eventsServer(t, maxEventLimit+50)

	body, code := doJSON(h, http.MethodGet, "/api/v1/events?limit=1000000000", "")
	if code != http.StatusOK {
		t.Fatalf("code = %d: %s", code, body)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode: %v — %s", err, body)
	}
	if len(got) > maxEventLimit {
		t.Fatalf("?limit=1000000000 returned %d events; the ceiling is %d", len(got), maxEventLimit)
	}
}

// KB-31 is an open defect and stays open: a non-positive limit still becomes
// the default rather than "no limit". Clamping the top must not quietly change
// the bottom.
func TestANonPositiveLimitStillMeansTheDefault(t *testing.T) {
	h := eventsServer(t, 300)
	body, code := doJSON(h, http.MethodGet, "/api/v1/events?limit=0", "")
	if code != http.StatusOK {
		t.Fatalf("code = %d: %s", code, body)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 100 {
		t.Errorf("?limit=0 returned %d events, want the default 100", len(got))
	}
}

// BUG-16: the webhook route read its body through io.LimitReader where every
// other route uses http.MaxBytesReader. LimitReader truncates silently, so an
// oversized body was verified against a partial payload — the HMAC did not
// match, and the caller got 401 "invalid or missing signature" for a request
// whose signature was fine. A confusing answer to a question nobody asked.
func TestAnOversizedWebhookBodyIsReportedAsTooLarge(t *testing.T) {
	srv := New(eventbus.New(8), memstore.New(), module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")),
		Config{WebhookSecret: "shhh"}, quietLogger())

	body := strings.Repeat("x", maxWebhookBodyBytes+1024)
	got, code := doJSON(srv.Handler(), http.MethodPost, "/api/v1/webhooks/github", body)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code = %d, want %d — the body was truncated and blamed on the signature: %s",
			code, http.StatusRequestEntityTooLarge, got)
	}
}
