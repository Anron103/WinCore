package telegram

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// fakeSender stands in for *bot.Bot: it records the calls and replays a
// scripted sequence of results, so the retry logic is exercised without a bot
// instance or any network.
//
// It is mutex-guarded because sends are made on a bounded worker pool rather
// than on the receive loop, so two of them genuinely overlap.
type fakeSender struct {
	mu      sync.Mutex
	results []error
	calls   int
	last    *bot.SendMessageParams
	texts   []string
}

func (f *fakeSender) SendMessage(_ context.Context, params *bot.SendMessageParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = params
	f.texts = append(f.texts, params.Text)
	i := f.calls
	f.calls++
	if i < len(f.results) && f.results[i] != nil {
		return nil, f.results[i]
	}
	return &models.Message{ID: 1}, nil
}

// sent returns the texts that went out, in the order they were sent.
func (f *fakeSender) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

// rateLimited builds the error the bot library returns for a 429. retry_after
// is whole seconds on the wire, so 0 is the only value a test can use without
// waiting — and 0 is floored to minRetryAfterFloor, which is the behaviour
// TestRetryAfter pins.
func rateLimited(retryAfterSeconds int) error {
	return &bot.TooManyRequestsError{Message: "too many requests", RetryAfter: retryAfterSeconds}
}

var testReq = sendRequest{ChatID: chatID{id: 123}, Text: "hello"}

func TestSendWithBackoffFirstTry(t *testing.T) {
	f := &fakeSender{}
	if _, err := sendWithBackoff(context.Background(), f, testReq); err != nil {
		t.Fatalf("sendWithBackoff: %v", err)
	}
	if f.calls != 1 {
		t.Errorf("calls = %d, want 1", f.calls)
	}
	if f.last == nil || f.last.Text != "hello" {
		t.Errorf("sent = %+v, want text hello", f.last)
	}
}

// A 429 must be retried, not dropped — the second half of respecting the rate
// limit, after the throttle.
func TestSendWithBackoffRetriesRateLimit(t *testing.T) {
	f := &fakeSender{results: []error{rateLimited(0), rateLimited(0), nil}}
	if _, err := sendWithBackoff(context.Background(), f, testReq); err != nil {
		t.Fatalf("sendWithBackoff: %v", err)
	}
	if f.calls != 3 {
		t.Errorf("calls = %d, want 3 (two 429s then success)", f.calls)
	}
}

// Retries are bounded: a permanently rate-limited chat must not spin.
func TestSendWithBackoffGivesUp(t *testing.T) {
	results := make([]error, maxSendAttempts)
	for i := range results {
		results[i] = rateLimited(0)
	}
	f := &fakeSender{results: results}
	if _, err := sendWithBackoff(context.Background(), f, testReq); err == nil {
		t.Fatal("sendWithBackoff = nil, want an error after exhausting attempts")
	}
	if f.calls != maxSendAttempts {
		t.Errorf("calls = %d, want %d", f.calls, maxSendAttempts)
	}
}

// Anything that isn't a 429 is returned immediately: repeating a bad chat id or
// a revoked token would only waste requests.
func TestSendWithBackoffDoesNotRetryOtherErrors(t *testing.T) {
	f := &fakeSender{results: []error{bot.ErrorBadRequest}}
	_, err := sendWithBackoff(context.Background(), f, testReq)
	if !errors.Is(err, bot.ErrorBadRequest) {
		t.Fatalf("err = %v, want %v", err, bot.ErrorBadRequest)
	}
	if f.calls != 1 {
		t.Errorf("calls = %d, want 1 (no retry on a non-429)", f.calls)
	}
}

// An absurd retry_after is refused rather than waited out, so Stop is never
// blocked behind a multi-minute sleep.
func TestSendWithBackoffRefusesLongRetryAfter(t *testing.T) {
	f := &fakeSender{results: []error{rateLimited(int(maxRetryAfterWait/time.Second) + 1)}}
	start := time.Now()
	if _, err := sendWithBackoff(context.Background(), f, testReq); err == nil {
		t.Fatal("sendWithBackoff = nil, want an error for an over-long retry_after")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %s; it should refuse rather than wait", elapsed)
	}
	if f.calls != 1 {
		t.Errorf("calls = %d, want 1", f.calls)
	}
}

// The wait is cancellable, which is what lets Stop return promptly while a send
// is being rate-limited.
func TestSendWithBackoffHonoursContextCancel(t *testing.T) {
	f := &fakeSender{results: []error{rateLimited(10)}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := sendWithBackoff(ctx, f, testReq)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestRetryAfter(t *testing.T) {
	if _, ok := retryAfter(errors.New("nope")); ok {
		t.Error("retryAfter reported a plain error as a rate limit")
	}
	if _, ok := retryAfter(nil); ok {
		t.Error("retryAfter reported nil as a rate limit")
	}
	// Telegram's value is used as given...
	got, ok := retryAfter(rateLimited(2))
	if !ok || got != 2*time.Second {
		t.Errorf("retryAfter = %v, %v; want 2s, true", got, ok)
	}
	// ...but a zero is floored, so a retry isn't immediately re-limited.
	got, ok = retryAfter(rateLimited(0))
	if !ok || got != minRetryAfterFloor {
		t.Errorf("retryAfter = %v, %v; want %v, true", got, ok, minRetryAfterFloor)
	}
}
