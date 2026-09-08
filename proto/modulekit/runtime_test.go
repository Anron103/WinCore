package modulekit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const testSecret = "not-a-real-token-0123456789"

// RunState is what makes Stop able to wait for work running on goroutines the
// module does not own, without racing its own WaitGroup. Every module had a
// byte-identical copy of it and a byte-identical copy of this test; this is the
// one that is left.
func TestRunStateRefusesWorkOnceStopping(t *testing.T) {
	var r RunState
	if !r.Enter() {
		t.Fatal("Enter() = false on a fresh RunState")
	}
	r.Leave()

	r.BeginStop()
	if r.Enter() {
		t.Fatal("Enter() = true after BeginStop; new work must be refused during shutdown")
	}

	r.Reset()
	if !r.Enter() {
		t.Fatal("Enter() = false after Reset; a module must be startable again")
	}
	r.Leave()
}

func TestRunStateWaitsForInFlightWork(t *testing.T) {
	var r RunState
	if !r.Enter() {
		t.Fatal("Enter() = false")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.BeginStop()
		r.Wait()
	}()

	select {
	case <-done:
		t.Fatal("Wait returned while work was still in flight")
	case <-time.After(50 * time.Millisecond):
	}
	r.Leave()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not return after the in-flight work finished")
	}
}

// A credential must never reach a log line, an error message or a result event.
// Scrub is the last line of defence for text built outside the module — a
// provider's own error body, or a transport error.
func TestScrubRemovesTheSecret(t *testing.T) {
	err := fmt.Errorf("provider returned 401: invalid api key %s", testSecret)
	got := Scrub(err, testSecret)
	if strings.Contains(got.Error(), testSecret) {
		t.Fatalf("scrubbed error still contains the secret: %v", got)
	}
	if !strings.Contains(got.Error(), "<redacted>") {
		t.Errorf("scrubbed error = %q, want a <redacted> marker", got)
	}
}

func TestScrubLeavesCleanErrorsAlone(t *testing.T) {
	err := errors.New("connection refused")
	if got := Scrub(err, testSecret); got != err {
		t.Errorf("Scrub returned a different error (%v) for a secret-free message", got)
	}
	if got := Scrub(nil, testSecret); got != nil {
		t.Errorf("Scrub(nil) = %v, want nil", got)
	}
	if got := Scrub(err, ""); got != err {
		t.Errorf("Scrub with an empty secret altered the error: %v", got)
	}
	if got := ScrubString("nothing to hide", ""); got != "nothing to hide" {
		t.Errorf("ScrubString with an empty secret = %q", got)
	}
}

// ---------------------------------------------------------------- RetryOn429

type fake429 struct{ wait time.Duration }

func (f *fake429) Error() string { return "too many requests" }

func classify429(err error) (time.Duration, bool) {
	var f *fake429
	if !errors.As(err, &f) {
		return 0, false
	}
	return f.wait, true
}

func TestRetryOn429RetriesThenSucceeds(t *testing.T) {
	calls := 0
	got, err := RetryOn429(context.Background(), 4, time.Second,
		func() (string, error) {
			calls++
			if calls < 3 {
				return "", &fake429{wait: time.Millisecond}
			}
			return "sent", nil
		}, classify429)
	if err != nil {
		t.Fatalf("RetryOn429: %v", err)
	}
	if got != "sent" || calls != 3 {
		t.Errorf("got %q after %d calls, want \"sent\" after 3", got, calls)
	}
}

// Anything that is not a rate limit comes back on the first attempt: a bad
// channel id or a revoked token will not get better by being repeated.
func TestRetryOn429DoesNotRetryOtherErrors(t *testing.T) {
	calls := 0
	boom := errors.New("chat not found")
	_, err := RetryOn429(context.Background(), 4, time.Second,
		func() (string, error) { calls++; return "", boom }, classify429)
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want the original", err)
	}
	if calls != 1 {
		t.Errorf("called %d times, want 1", calls)
	}
}

// A wait longer than this module is willing to sit out is a failure now, not in
// thirty seconds' time.
func TestRetryOn429RefusesTooLongAWait(t *testing.T) {
	calls := 0
	_, err := RetryOn429(context.Background(), 4, 100*time.Millisecond,
		func() (string, error) { calls++; return "", &fake429{wait: time.Hour} }, classify429)
	if err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("err = %v, want a refusal naming the ceiling", err)
	}
	if calls != 1 {
		t.Errorf("called %d times, want 1", calls)
	}
}

// The wait is cancelled by ctx, which is what lets Stop return promptly while a
// send is being rate-limited.
func TestRetryOn429HonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RetryOn429(ctx, 4, time.Minute,
		func() (string, error) { return "", &fake429{wait: time.Second} }, classify429)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestRetryOn429GivesUpAfterTheAttempts(t *testing.T) {
	calls := 0
	_, err := RetryOn429(context.Background(), 3, time.Second,
		func() (string, error) { calls++; return "", &fake429{wait: time.Millisecond} }, classify429)
	if err == nil || !strings.Contains(err.Error(), "all 3 attempts") {
		t.Errorf("err = %v, want it to name the attempt count", err)
	}
	if calls != 3 {
		t.Errorf("called %d times, want 3", calls)
	}
}
