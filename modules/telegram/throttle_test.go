package telegram

import (
	"context"
	"testing"
	"time"
)

// newTestThrottle is a throttle on a clock the test controls, so the
// arithmetic is exercised without sleeping through it.
func newTestThrottle(interval time.Duration) (*throttle, func(time.Duration)) {
	now := time.Date(2026, 7, 26, 12, 0, 0, 0, time.UTC)
	t := newThrottle(interval)
	t.now = func() time.Time { return now }
	return t, func(d time.Duration) { now = now.Add(d) }
}

// The first send goes immediately; each subsequent send to the same chat waits
// one more interval, so a burst is spaced instead of fired unbounded.
func TestThrottleSpacesSendsToOneChat(t *testing.T) {
	th, _ := newTestThrottle(perChatInterval)

	if d := th.reserve("chat"); d != 0 {
		t.Errorf("first reserve = %v, want 0", d)
	}
	if d := th.reserve("chat"); d != perChatInterval {
		t.Errorf("second reserve = %v, want %v", d, perChatInterval)
	}
	if d := th.reserve("chat"); d != 2*perChatInterval {
		t.Errorf("third reserve = %v, want %v", d, 2*perChatInterval)
	}
}

// The rate is Telegram's per-chat rate, so one chat's burst must not delay
// another chat's first message.
func TestThrottleIsPerChat(t *testing.T) {
	th, _ := newTestThrottle(perChatInterval)
	for i := 0; i < 5; i++ {
		th.reserve("busy")
	}
	if d := th.reserve("quiet"); d != 0 {
		t.Errorf("reserve for an idle chat = %v, want 0 — chats must not queue behind each other", d)
	}
}

// Once a chat's window has passed, it starts fresh rather than carrying a debt.
func TestThrottleForgetsAnIdleChat(t *testing.T) {
	th, advance := newTestThrottle(perChatInterval)
	th.reserve("chat")
	th.reserve("chat")
	advance(time.Second)
	if d := th.reserve("chat"); d != 0 {
		t.Errorf("reserve after a quiet second = %v, want 0", d)
	}
}

// A long-lived bot talks to many chats; the ledger must not grow forever.
func TestThrottlePrunesElapsedChats(t *testing.T) {
	th, advance := newTestThrottle(perChatInterval)
	for i := 0; i < chatsBeforePrune; i++ {
		th.reserve(string(rune(i)) + "chat")
	}
	if len(th.next) != chatsBeforePrune {
		t.Fatalf("ledger holds %d chats, want %d", len(th.next), chatsBeforePrune)
	}
	advance(time.Second)
	th.reserve("one more")
	if len(th.next) > 1 {
		t.Errorf("ledger holds %d chats after every window elapsed, want just the new one", len(th.next))
	}
}

// wait must be interruptible: this is what lets Stop return promptly with
// sends still queued behind the rate limit.
func TestThrottleWaitHonoursContextCancel(t *testing.T) {
	th := newThrottle(time.Hour)
	th.reserve("chat") // take the immediate slot; the next one is an hour out

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- th.wait(ctx, "chat") }()
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Error("wait returned nil after its context was cancelled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wait did not return after its context was cancelled")
	}
}

func TestThrottleWaitReturnsImmediatelyForAFreeSlot(t *testing.T) {
	th := newThrottle(perChatInterval)
	start := time.Now()
	if err := th.wait(context.Background(), "chat"); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Errorf("first send waited %v; it should go immediately", elapsed)
	}
}

// The constant the module runs with must actually be Telegram's documented
// per-chat ceiling, not something that drifted.
func TestPerChatIntervalMatchesTheDocumentedRate(t *testing.T) {
	// Integer division loses a few nanoseconds over the second; anything more
	// than that means the rate itself drifted.
	got := time.Duration(perChatRate) * perChatInterval
	if drift := time.Second - got; drift < 0 || drift > time.Microsecond {
		t.Errorf("%d sends of %v = %v, want 1s", perChatRate, perChatInterval, got)
	}
}
