package telegram

import (
	"context"
	"sync"
	"time"
)

// Telegram's send limits, as this module treats them.
//
// perChatRate is the ceiling the Bot API documents for one chat — roughly 30
// messages per second — expressed as the minimum spacing between two sends to
// the same chat. Telegram's guidance for *groups* is stricter still (about one
// message per second sustained), and it enforces both by answering 429 with a
// Retry-After, which sendWithBackoff honours. This throttle is the cheap half
// of respecting the limit: it keeps a burst of bus events from being fired at
// Telegram unbounded in the first place, so the 429 path stays the exception.
const (
	perChatRate     = 30
	perChatInterval = time.Second / perChatRate

	// chatsBeforePrune caps how many chats the throttle remembers before it
	// discards the ones whose window has long since passed. A long-lived bot in
	// many chats would otherwise grow this map forever.
	chatsBeforePrune = 1024
)

// throttle spaces out sends per chat: at most one send per interval to any one
// chat, with different chats never waiting on each other.
//
// It is a reservation ledger rather than a queue of goroutines — reserve
// returns how long the caller must wait and records that the slot is taken, so
// concurrent senders to the same chat each get their own slot instead of all
// waking at once and racing.
type throttle struct {
	interval time.Duration
	// now is injectable so the tests can exercise the arithmetic without
	// sleeping through it.
	now func() time.Time

	mu   sync.Mutex
	next map[string]time.Time
}

func newThrottle(interval time.Duration) *throttle {
	return &throttle{
		interval: interval,
		now:      time.Now,
		next:     make(map[string]time.Time),
	}
}

// reserve claims the next send slot for key and returns how long to wait before
// using it. Zero means "go now".
func (t *throttle) reserve(key string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	if len(t.next) >= chatsBeforePrune {
		t.pruneLocked(now)
	}

	at := t.next[key]
	if at.Before(now) {
		at = now
	}
	t.next[key] = at.Add(t.interval)
	return at.Sub(now)
}

// pruneLocked drops chats whose reservation has already elapsed: they are
// indistinguishable from a chat never seen before. Caller holds t.mu.
func (t *throttle) pruneLocked(now time.Time) {
	for key, at := range t.next {
		if at.Before(now) {
			delete(t.next, key)
		}
	}
}

// wait blocks until this send's slot for key comes up, or until ctx is done —
// which is what lets Stop return promptly with sends still queued behind the
// rate limit.
func (t *throttle) wait(ctx context.Context, key string) error {
	return t.waitFor(ctx, t.reserve(key))
}

// waitFor blocks for d, or until ctx is done.
//
// It is split out of wait so a caller can reserve on one goroutine and serve
// the wait on another. reserve() is a map update under a mutex and never
// blocks, so reserving in arrival order on the receive loop keeps two sends to
// one chat in that order — which workers racing for the same chat's slot would
// not — while the sleeping happens off the loop.
func (t *throttle) waitFor(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
