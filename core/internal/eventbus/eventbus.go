// Package eventbus is NexusCore's in-process publish/subscribe backbone.
// Modules and the HTTP API both publish to and subscribe from the same
// *Bus instance — it's the "Event Bus" box in the Core layer described in
// docs/NexusCore_Consolidated_Architecture.md §4.
package eventbus

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Event is the unit of data published on the bus. Payload is left as
// arbitrary bytes (typically JSON) rather than typed per-topic — the bus
// itself doesn't know about any particular module's data shape. See the
// consolidated architecture doc §7 for how typed data gets modeled once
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
}

// C returns the channel events matching this subscription arrive on.
func (s Subscription) C() <-chan Event { return s.ch }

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
	}
	b.subs[sub.id] = sub
	return sub
}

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
// module design (see docs/architecture-review.md problem #1) exists to
// avoid at the process level. This is the same principle applied inside
// the bus itself.
func (b *Bus) Publish(_ context.Context, evt Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, sub := range b.subs {
		if !matches(sub.pattern, evt.Topic) {
			continue
		}
		select {
		case sub.ch <- evt:
		default:
			// Buffer full — drop for this subscriber rather than block
			// every other subscriber and the publisher along with it.
		}
	}
}

func matches(pattern, topic string) bool {
	if pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, ".*"); ok {
		return topic == prefix || strings.HasPrefix(topic, prefix+".")
	}
	return pattern == topic
}
