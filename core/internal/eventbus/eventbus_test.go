// Tests for the event bus.
//
// This package had none, which is the wrong way round: it is the component
// every other one is built on, and it holds three things that are easy to
// break silently.
//
//  1. Matches is documented as "the only topic matcher in the Core; there
//     should never be a second" — core/internal/rules calls it precisely so
//     that a rule's idea of a match and delivery's idea cannot drift. A change
//     here changes rule evaluation and workflow triggering at the same time.
//
//  2. Drop-rather-than-block is the central trade-off (KB-8). It is deliberate
//     and it must stay deliberate: the failure mode of getting it wrong is a
//     webhook handler stalled by a slow dashboard, and the failure mode of
//     "fixing" it with a bigger buffer is the same cliff further away.
//
//  3. Unsubscribe closes the subscriber's channel while Publish may be sending
//     on it. That is correct only because both take the same mutex, and it is
//     the kind of correctness a well-meaning refactor removes.
package eventbus

import (
	"context"
	"sync"
	"testing"
	"time"
)

func testEvent(topic string) Event {
	return Event{ID: "e-" + topic, Topic: topic, Source: "test", CreatedAt: time.Now().UTC()}
}

// recv reads one event, or reports that none arrived. Every wait in this file
// goes through it so that a hang shows up as a named failure rather than as
// the whole package timing out.
func recv(t *testing.T, sub Subscription) (Event, bool) {
	t.Helper()
	select {
	case evt, ok := <-sub.C():
		return evt, ok
	case <-time.After(time.Second):
		return Event{}, false
	}
}

// ---------------------------------------------------------------- Matches

func TestMatches(t *testing.T) {
	cases := []struct {
		pattern, topic string
		want           bool
		why            string
	}{
		{"*", "anything.at.all", true, "the catch-all matches everything"},
		{"*", "", true, "the catch-all matches even an empty topic"},
		{"webhook.github", "webhook.github", true, "an exact pattern matches itself"},
		{"webhook.github", "webhook.gitlab", false, "an exact pattern matches nothing else"},
		{"webhook.github", "webhook.github.push", false, "an exact pattern is not a prefix"},
		{"webhook.*", "webhook.github", true, "a trailing .* matches one segment below"},
		{"webhook.*", "webhook.stripe.checkout", true, "a trailing .* matches several segments below"},
		{"webhook.*", "webhook", true, "a trailing .* also matches the bare prefix, as documented"},
		{"webhook.*", "webhooks.github", false, "a trailing .* must not match a longer sibling prefix"},
		{"webhook.*", "hook.github", false, "a trailing .* is anchored at the start"},
		{"module.ai.*", "module.ai.completion_result", true, "nested prefixes work"},
		{"module.ai.*", "module.discord.send", false, "a nested prefix does not leak sideways"},
		{"", "", true, "an empty pattern matches an empty topic exactly"},
		{"", "anything", false, "an empty pattern is not a wildcard"},
	}
	for _, c := range cases {
		if got := Matches(c.pattern, c.topic); got != c.want {
			t.Errorf("Matches(%q, %q) = %v, want %v — %s", c.pattern, c.topic, got, c.want, c.why)
		}
	}
}

// TestMatchesSiblingPrefixIsNotAMatch is the case worth its own name: naive
// prefix matching with strings.HasPrefix(topic, "webhook") would let
// "webhooks.github" through, which would silently widen every rule using a
// wildcard. The separator check is what prevents it.
func TestMatchesSiblingPrefixIsNotAMatch(t *testing.T) {
	if Matches("webhook.*", "webhooks.github") {
		t.Error(`Matches("webhook.*", "webhooks.github") = true; ` +
			"a wildcard must not match a longer sibling prefix, or every rule silently widens")
	}
}

// ------------------------------------------------------------- delivery

func TestPublishDeliversToMatchingSubscribersOnly(t *testing.T) {
	b := New(4)
	hits := b.Subscribe("webhook.*")
	misses := b.Subscribe("module.ping.*")

	b.Publish(context.Background(), testEvent("webhook.github"))

	evt, ok := recv(t, hits)
	if !ok {
		t.Fatal("the matching subscriber received nothing")
	}
	if evt.Topic != "webhook.github" {
		t.Errorf("received topic %q, want webhook.github", evt.Topic)
	}
	select {
	case unexpected := <-misses.C():
		t.Errorf("a non-matching subscriber received %q", unexpected.Topic)
	default:
	}
}

func TestPublishFansOutToEverySubscriber(t *testing.T) {
	b := New(4)
	subs := []Subscription{b.Subscribe("*"), b.Subscribe("*"), b.Subscribe("a.*")}

	b.Publish(context.Background(), testEvent("a.b"))

	for i, sub := range subs {
		if _, ok := recv(t, sub); !ok {
			t.Errorf("subscriber %d received nothing; fan-out is not reaching everyone", i)
		}
	}
}

func TestSubscribeDoesNotReplayPastEvents(t *testing.T) {
	// Documented behaviour, and the SSE endpoint depends on it: it fetches
	// history over HTTP and then subscribes. If Subscribe replayed, every
	// dashboard connection would show duplicates.
	b := New(4)
	b.Publish(context.Background(), testEvent("before.subscribe"))

	sub := b.Subscribe("*")
	select {
	case evt := <-sub.C():
		t.Errorf("Subscribe replayed %q; history is the Store's job, not the bus's", evt.Topic)
	case <-time.After(50 * time.Millisecond):
	}
}

// ------------------------------------------------------------ the drop

// TestPublishDropsRatherThanBlocks is KB-8's premise. If this ever fails
// because Publish blocked, the bus has stopped being non-blocking and one slow
// subscriber can now stall every publisher — read KB-8 before "fixing" it.
func TestPublishDropsRatherThanBlocks(t *testing.T) {
	b := New(2)
	sub := b.Subscribe("*")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			b.Publish(context.Background(), testEvent("flood"))
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a full subscriber buffer; the bus must drop instead")
	}

	if got := sub.Dropped(); got == 0 {
		t.Error("50 events into a buffer of 2 dropped nothing; the drop counter is not counting")
	}
	if got, want := b.Dropped(), sub.Dropped(); got != want {
		t.Errorf("Bus.Dropped() = %d but the only subscriber dropped %d", got, want)
	}
}

// TestDropIsObservable is the fixed half of KB-8: the drop still happens, but
// it is no longer silent. Stats is what the operator sees.
func TestDropIsObservable(t *testing.T) {
	b := New(1)
	b.Subscribe("visible.*")
	for i := 0; i < 10; i++ {
		b.Publish(context.Background(), testEvent("visible.thing"))
	}

	stats := b.Stats()
	if len(stats) != 1 {
		t.Fatalf("Stats() returned %d entries, want 1", len(stats))
	}
	s := stats[0]
	if s.Pattern != "visible.*" {
		t.Errorf("Stats().Pattern = %q, want visible.*", s.Pattern)
	}
	if s.Capacity != 1 {
		t.Errorf("Stats().Capacity = %d, want 1", s.Capacity)
	}
	if s.Dropped == 0 {
		t.Error("Stats().Dropped = 0 after overflowing a buffer of 1; the gap is invisible again")
	}
	if s.Buffered > s.Capacity {
		t.Errorf("Stats() reports %d buffered in a capacity of %d", s.Buffered, s.Capacity)
	}
}

func TestStatsIsSortedByPattern(t *testing.T) {
	// Stats ranges over a map, so without the sort the output order changes
	// between calls — which makes it useless for anything that diffs it.
	b := New(2)
	for _, p := range []string{"z.*", "a.*", "m.*"} {
		b.Subscribe(p)
	}
	stats := b.Stats()
	for i := 1; i < len(stats); i++ {
		if stats[i-1].Pattern > stats[i].Pattern {
			t.Fatalf("Stats() is not sorted: %q came before %q", stats[i-1].Pattern, stats[i].Pattern)
		}
	}
}

func TestNewClampsNonPositiveBuffer(t *testing.T) {
	for _, size := range []int{0, -1} {
		b := New(size)
		sub := b.Subscribe("*")
		if got := cap(sub.C()); got != 64 {
			t.Errorf("New(%d) gave a buffer of %d, want the documented default of 64", size, got)
		}
	}
}

// --------------------------------------------------------- unsubscribe

func TestUnsubscribeClosesTheChannel(t *testing.T) {
	// A goroutine ranging over C() must exit rather than block forever.
	b := New(2)
	sub := b.Subscribe("*")
	b.Unsubscribe(sub)

	if _, ok := recv(t, sub); ok {
		t.Error("the channel was still open after Unsubscribe; a ranging goroutine would leak")
	}
}

func TestUnsubscribeIsIdempotent(t *testing.T) {
	// Documented as safe to call more than once. Without the map check this
	// closes a closed channel and panics — and the second call is exactly what
	// a deferred Unsubscribe next to an explicit one produces.
	b := New(2)
	sub := b.Subscribe("*")
	b.Unsubscribe(sub)
	b.Unsubscribe(sub)
}

func TestPublishAfterUnsubscribeDoesNotPanic(t *testing.T) {
	// Sending on a closed channel panics. This passes only because Unsubscribe
	// removes the subscription under the same lock Publish reads it under.
	b := New(2)
	sub := b.Subscribe("*")
	b.Unsubscribe(sub)
	b.Publish(context.Background(), testEvent("after.unsubscribe"))
}

func TestUnsubscribeLeavesOtherSubscribersAlone(t *testing.T) {
	b := New(4)
	going := b.Subscribe("*")
	staying := b.Subscribe("*")

	b.Unsubscribe(going)
	b.Publish(context.Background(), testEvent("still.delivered"))

	if _, ok := recv(t, staying); !ok {
		t.Error("unsubscribing one subscriber stopped delivery to another")
	}
}

// ------------------------------------------------------------- races

// TestConcurrentPublishSubscribeUnsubscribe is the reason the mutex discipline
// exists. Run with -race it covers the close-while-sending hazard that makes
// Unsubscribe's write lock load-bearing rather than incidental.
func TestConcurrentPublishSubscribeUnsubscribe(t *testing.T) {
	b := New(8)
	b.SetLogger(nil) // exercise the nil-logger path under contention

	var wg sync.WaitGroup
	stop := make(chan struct{})

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					b.Publish(context.Background(), testEvent("racy.topic"))
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					sub := b.Subscribe("racy.*")
					<-time.After(time.Millisecond)
					b.Unsubscribe(sub)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = b.Stats()
				_ = b.Dropped()
			}
		}
	}()

	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func TestDroppedOnZeroSubscriptionIsSafe(t *testing.T) {
	// A zero Subscription has a nil counter. Dropped must not dereference it —
	// callers get these back from maps and slices that may not be populated.
	var zero Subscription
	if got := zero.Dropped(); got != 0 {
		t.Errorf("zero Subscription.Dropped() = %d, want 0", got)
	}
}
