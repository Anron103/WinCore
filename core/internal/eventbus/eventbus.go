// Package eventbus is NexusCore's in-process publish/subscribe backbone.
// Modules and the HTTP API both publish to and subscribe from the same
// *Bus instance — it's the "Event Bus" box in the Core layer described in
// docs/ARCHITECTURE.md §4.
package eventbus

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Event is the unit of data published on the bus. Payload is left as
// arbitrary bytes (typically JSON) rather than typed per-topic — the bus
// itself doesn't know about any particular module's data shape. See the
// docs/ARCHITECTURE.md §7 for how typed data gets modeled once
// it reaches storage.
type Event struct {
	ID        string    `json:"id"`
	Topic     string    `json:"topic"`
	Source    string    `json:"source"`
	Payload   []byte    `json:"payload,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Subscription is a handle returned by Subscribe. Pass it to Unsubscribe
// to stop receiving events; the channel is closed at that point too, so a
// goroutine ranging over C() exits cleanly instead of blocking forever.
type Subscription struct {
	id      uint64
	pattern string
	ch      chan Event
	dropped *atomic.Uint64
}

// C returns the channel events matching this subscription arrive on.
func (s Subscription) C() <-chan Event { return s.ch }

// Dropped reports how many events this subscription has missed because its
// buffer was full when they were published. It is only ever a lower bound on
// "events you did not see" — an event dropped before you subscribed was never
// yours — but it is the difference between a silent gap and a visible one.
func (s Subscription) Dropped() uint64 {
	if s.dropped == nil {
		return 0
	}
	return s.dropped.Load()
}

// Bus is a simple in-process publish/subscribe event bus.
//
// Topic matching supports one trailing wildcard segment: a pattern
// ending in ".*" matches any topic sharing that prefix ("webhook.*"
// matches "webhook.github" and "webhook.stripe.checkout" alike), the
// literal pattern "*" matches every topic, and anything else must match a
// topic exactly. This is deliberately simpler than full MQTT-style
// multi-level wildcarding — it covers the actual v1 need ("give me
// everything under this prefix") without the edge cases a general glob
// matcher brings with it.
type Bus struct {
	mu      sync.RWMutex
	nextID  uint64
	subs    map[uint64]Subscription
	bufSize int

	logger      atomic.Pointer[slog.Logger]
	totalDropps atomic.Uint64
}

// New creates an empty Bus. bufSize sets each subscriber's channel
// buffer; pass 0 for a sensible default (64). A subscriber that falls
// bufSize events behind starts missing events rather than blocking
// Publish — see Publish's doc comment for why that trade-off is
// deliberate.
func New(bufSize int) *Bus {
	if bufSize <= 0 {
		bufSize = 64
	}
	return &Bus{
		subs:    make(map[uint64]Subscription),
		bufSize: bufSize,
	}
}

// Subscribe registers pattern and returns a Subscription whose channel
// receives every future event with a matching topic. Past events are not
// replayed — pair Subscribe with a Store's history (e.g. ListEvents) for
// callers that need both, which is exactly what the SSE endpoint's
// callers do: fetch history once over HTTP, then Subscribe for what
// happens next.
func (b *Bus) Subscribe(pattern string) Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextID++
	sub := Subscription{
		id:      b.nextID,
		pattern: pattern,
		ch:      make(chan Event, b.bufSize),
		dropped: new(atomic.Uint64),
	}
	b.subs[sub.id] = sub
	return sub
}

// SetLogger gives the Bus somewhere to report dropped events. Without one it
// still counts them (Stats, Subscription.Dropped) but says nothing, which is
// the behaviour every caller had before this existed.
func (b *Bus) SetLogger(l *slog.Logger) { b.logger.Store(l) }

// SubscriberStats is one subscriber's view of how it is coping.
type SubscriberStats struct {
	Pattern  string `json:"pattern"`
	Buffered int    `json:"buffered"` // events waiting to be read
	Capacity int    `json:"capacity"`
	Dropped  uint64 `json:"dropped"`
}

// Stats reports every live subscription's buffer occupancy and drop count.
//
// This exists because the bus's central trade-off — drop rather than block, so
// one slow subscriber cannot stall a webhook handler — used to be completely
// invisible: no error, no log line, no counter, just events that never
// arrived. Making the drop *observable* is deliberately separate from changing
// the policy: a bigger buffer is a bigger cliff rather than a fix, and
// blocking trades this problem for a worse one. docs/KNOWN_BUGS.md KB-8.
func (b *Bus) Stats() []SubscriberStats {
	b.mu.RLock()
	defer b.mu.RUnlock()

	out := make([]SubscriberStats, 0, len(b.subs))
	for _, sub := range b.subs {
		out = append(out, SubscriberStats{
			Pattern:  sub.pattern,
			Buffered: len(sub.ch),
			Capacity: cap(sub.ch),
			Dropped:  sub.dropped.Load(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pattern < out[j].Pattern })
	return out
}

// Dropped reports how many deliveries the Bus has dropped in total, across
// every subscriber, for the life of the process.
func (b *Bus) Dropped() uint64 { return b.totalDropps.Load() }

// Unsubscribe stops sub from receiving further events and closes its
// channel. Safe to call more than once.
func (b *Bus) Unsubscribe(sub Subscription) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if existing, ok := b.subs[sub.id]; ok {
		delete(b.subs, sub.id)
		close(existing.ch)
	}
}

// Publish sends evt to every subscription whose pattern matches
// evt.Topic. Publish never blocks on a slow subscriber: if a
// subscriber's buffer is full, evt is dropped for that subscriber only —
// not for anyone else, and not by returning an error to the publisher.
// An event bus that could stall a webhook handler because one subscriber
// fell behind would turn a single module's problem into a Core-wide
// problem, which is exactly the failure mode the gRPC/separate-process
// module design (see docs/ARCHITECTURE.md, "Why modules are separate processes") exists to
// avoid at the process level. This is the same principle applied inside
// the bus itself.
func (b *Bus) Publish(_ context.Context, evt Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, sub := range b.subs {
		if !Matches(sub.pattern, evt.Topic) {
			continue
		}
		select {
		case sub.ch <- evt:
		default:
			// Buffer full — drop for this subscriber rather than block
			// every other subscriber and the publisher along with it.
			// Counted and logged so the gap is visible; see Stats.
			b.noteDrop(sub, evt)
		}
	}
}

// noteDrop records a dropped delivery and, at a bounded rate, says so.
//
// The rate limiting matters as much as the log line: a subscriber that has
// fallen behind drops *continuously*, so logging every drop would bury the
// system in exactly the situation where the log is worth reading. The first
// drop is always reported — that is the transition from "fine" to "losing
// events" — and then every 1000th, which keeps a sustained overflow visible
// without it becoming the only thing in the log.
func (b *Bus) noteDrop(sub Subscription, evt Event) {
	b.totalDropps.Add(1)
	n := sub.dropped.Add(1)
	if n != 1 && n%dropLogEvery != 0 {
		return
	}
	logger := b.logger.Load()
	if logger == nil {
		return
	}
	logger.Warn("eventbus: dropped an event for a subscriber that is not keeping up",
		"pattern", sub.pattern,
		"dropped_for_this_subscriber", n,
		"buffer", cap(sub.ch),
		"topic", evt.Topic,
		"event", evt.ID,
	)
}

const dropLogEvery = 1000

// Matches reports whether topic matches pattern under the rules described
// on Bus: "*" matches everything, a trailing ".*" matches the prefix and
// anything below it, and any other pattern must match exactly.
//
// This is exported so that anything layering topic conditions on top of the
// bus — core/internal/rules is the first — matches topics *identically* to
// the way delivery does, rather than carrying a second copy of these three
// cases that can drift from this one. It is the only topic matcher in the
// Core; there should never be a second.
func Matches(pattern, topic string) bool {
	if pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, ".*"); ok {
		return topic == prefix || strings.HasPrefix(topic, prefix+".")
	}
	return pattern == topic
}
