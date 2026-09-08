package discord

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// fakeSender stands in for *discordgo.Session: it records the calls and
// replays a scripted sequence of results, so the retry logic is exercised
// without a Discord session or any network.
//
// It is mutex-guarded because sends are made on a bounded worker pool rather
// than on the receive loop, so two of them genuinely overlap.
type fakeSender struct {
	mu       sync.Mutex
	results  []error
	calls    int
	last     *discordgo.MessageSend
	contents []string
}

func (f *fakeSender) ChannelMessageSendComplex(_ string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = data
	f.contents = append(f.contents, data.Content)
	i := f.calls
	f.calls++
	if i < len(f.results) && f.results[i] != nil {
		return nil, f.results[i]
	}
	return &discordgo.Message{ID: "sent"}, nil
}

// sent returns the message contents that went out, in the order they were sent.
func (f *fakeSender) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.contents...)
}

// rateLimited builds the error DiscordGo returns for a 429 when
// ShouldRetryOnRateLimit is false — which is how this module runs.
func rateLimited(retryAfter time.Duration) error {
	return &discordgo.RateLimitError{
		RateLimit: &discordgo.RateLimit{
			URL:             "https://discord.com/api/v9/channels/123/messages",
			TooManyRequests: &discordgo.TooManyRequests{RetryAfter: retryAfter},
		},
	}
}

var testReq = sendRequest{ChannelID: "123", Content: "hello"}

func TestSendWithBackoffFirstTry(t *testing.T) {
	f := &fakeSender{}
	if _, err := sendWithBackoff(context.Background(), f, testReq); err != nil {
		t.Fatalf("sendWithBackoff: %v", err)
	}
	if f.calls != 1 {
		t.Errorf("calls = %d, want 1", f.calls)
	}
	if f.last == nil || f.last.Content != "hello" {
		t.Errorf("sent = %+v, want content hello", f.last)
	}
}

// A 429 must be retried, not dropped — the whole point of step 5.
func TestSendWithBackoffRetriesRateLimit(t *testing.T) {
	f := &fakeSender{results: []error{rateLimited(time.Millisecond), rateLimited(time.Millisecond), nil}}
	if _, err := sendWithBackoff(context.Background(), f, testReq); err != nil {
		t.Fatalf("sendWithBackoff: %v", err)
	}
	if f.calls != 3 {
		t.Errorf("calls = %d, want 3 (two 429s then success)", f.calls)
	}
}

// Retries are bounded: a permanently rate-limited endpoint must not spin.
func TestSendWithBackoffGivesUp(t *testing.T) {
	results := make([]error, maxSendAttempts)
	for i := range results {
		results[i] = rateLimited(time.Millisecond)
	}
	f := &fakeSender{results: results}
	_, err := sendWithBackoff(context.Background(), f, testReq)
	if err == nil {
		t.Fatal("sendWithBackoff = nil, want an error after exhausting attempts")
	}
	if f.calls != maxSendAttempts {
		t.Errorf("calls = %d, want %d", f.calls, maxSendAttempts)
	}
}

// Anything that isn't a 429 is returned immediately: repeating a bad channel
// id or a revoked token would only waste requests.
func TestSendWithBackoffDoesNotRetryOtherErrors(t *testing.T) {
	boom := errors.New("400 Bad Request")
	f := &fakeSender{results: []error{boom}}
	_, err := sendWithBackoff(context.Background(), f, testReq)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if f.calls != 1 {
		t.Errorf("calls = %d, want 1 (no retry on a non-429)", f.calls)
	}
}

// An absurd Retry-After is refused rather than waited out, so Stop is never
// blocked behind a multi-minute sleep.
func TestSendWithBackoffRefusesLongRetryAfter(t *testing.T) {
	f := &fakeSender{results: []error{rateLimited(maxRetryAfterWait + time.Second)}}
	start := time.Now()
	_, err := sendWithBackoff(context.Background(), f, testReq)
	if err == nil {
		t.Fatal("sendWithBackoff = nil, want an error for an over-long Retry-After")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %s; it should refuse rather than wait", elapsed)
	}
	if f.calls != 1 {
		t.Errorf("calls = %d, want 1", f.calls)
	}
}

// The wait is cancellable, which is what lets Stop return promptly while a
// send is being rate-limited.
func TestSendWithBackoffHonoursContextCancel(t *testing.T) {
	f := &fakeSender{results: []error{rateLimited(10 * time.Second)}}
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
	// Discord's value is used as given...
	got, ok := retryAfter(rateLimited(2 * time.Second))
	if !ok || got != 2*time.Second {
		t.Errorf("retryAfter = %v, %v; want 2s, true", got, ok)
	}
	// ...but a zero is floored, so a retry isn't immediately re-limited.
	got, ok = retryAfter(rateLimited(0))
	if !ok || got != minRetryAfterFloor {
		t.Errorf("retryAfter = %v, %v; want %v, true", got, ok, minRetryAfterFloor)
	}
}
