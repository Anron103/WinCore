package modulekit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// RunState tracks the in-flight work Stop has to wait for.
//
// A module's real work runs on goroutines it does not own — a bot library's
// dispatch, an fsnotify watcher, a worker pool — so Stop cannot simply cancel a
// context and return. It has to know when the last of them has finished, and it
// has to stop new ones starting while it waits.
//
// The stopping flag is what makes that sound. sync.WaitGroup forbids Add after
// Wait has begun, so the check and the Add are one critical section: a handler
// that arrives during Stop is refused rather than counted. Every module needs
// exactly this, and every module had written it out by hand — five identical
// copies of the one piece of concurrency in the tree that is genuinely subtle.
type RunState struct {
	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
}

// Enter registers one unit of work, or reports that the module is stopping and
// the work must not begin. Every Enter that returns true is paired with Leave.
func (r *RunState) Enter() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return false
	}
	r.wg.Add(1)
	return true
}

// Leave marks one unit of work finished.
func (r *RunState) Leave() { r.wg.Done() }

// BeginStop refuses further work. Call it before waiting.
func (r *RunState) BeginStop() {
	r.mu.Lock()
	r.stopping = true
	r.mu.Unlock()
}

// Wait blocks until every unit of work that Enter admitted has left.
func (r *RunState) Wait() { r.wg.Wait() }

// Reset re-arms the state for another Start after a Stop.
func (r *RunState) Reset() {
	r.mu.Lock()
	r.stopping = false
	r.mu.Unlock()
}

// Scrub removes secret from an error's text.
//
// The constraint every module carries is that a credential never appears in a
// log line, an error message or a result event — and the only way to guarantee
// that for text built elsewhere (a vendor library's error, a provider's error
// body, a transport failure) is to check. Three modules had written this out;
// it is the kind of guarantee that must not depend on which copy you got.
func Scrub(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	msg := err.Error()
	scrubbed := ScrubString(msg, secret)
	if scrubbed == msg {
		return err
	}
	return errors.New(scrubbed)
}

// ScrubString is Scrub for a bare string, which is what a provider's error body
// arrives as.
func ScrubString(s, secret string) string {
	if secret == "" || !strings.Contains(s, secret) {
		return s
	}
	return strings.ReplaceAll(s, secret, "<redacted>")
}

// Secret reads one secret from Core.
//
// A secret that is not set is a plain, expected misconfiguration and is
// reported as one, naming the key and the route that sets it. Neither branch
// can leak the value: only the key name is ever formatted into the error, which
// is the whole reason this is one function rather than three.
//
// what names the credential in the message — "the bot token", "the provider API
// key" — because "store it in Core" is not enough to act on.
func Secret(ctx context.Context, core modulev1.CoreServiceClient, moduleID, key, what string) (string, error) {
	resp, err := core.GetSecret(ctx, &modulev1.GetSecretRequest{Key: key})
	if err != nil {
		return "", fmt.Errorf("%s: get secret %q: %w", moduleID, key, err)
	}
	if !resp.GetFound() || resp.GetValue() == "" {
		return "", fmt.Errorf("%s: secret %q is not set; store %s in Core "+
			"(PUT /api/v1/secrets/%s) before starting this module", moduleID, key, what, key)
	}
	return resp.GetValue(), nil
}

// RetryOn429 calls send until it succeeds, until it fails with something that is
// not a rate limit, or until the attempts run out.
//
// retryAfter is the module's four lines: whether this error is that vendor's
// 429, and how long the service asked us to wait. Everything around it — the
// attempt count, the ceiling on a single wait, and honouring ctx — is the same
// argument in every module that talks to a rate-limited API, and was written
// out twice.
//
// A wait here is bounded, counted and cancelled by ctx, which is what lets Stop
// return promptly while a send is being rate-limited. Anything that is not a
// 429 is returned on the first attempt: a bad channel id or a revoked token
// will not get better by being repeated.
func RetryOn429[T any](
	ctx context.Context,
	attempts int,
	maxWait time.Duration,
	send func() (T, error),
	retryAfter func(error) (time.Duration, bool),
) (T, error) {
	var zero T
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		v, err := send()
		if err == nil {
			return v, nil
		}
		wait, ok := retryAfter(err)
		if !ok {
			return zero, err
		}
		lastErr = err
		if wait > maxWait {
			return zero, fmt.Errorf("rate limited for %s, longer than the %s this module will wait: %w",
				wait, maxWait, err)
		}
		if attempt == attempts {
			break
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(wait):
		}
	}
	return zero, fmt.Errorf("rate limited on all %d attempts: %w", attempts, lastErr)
}
