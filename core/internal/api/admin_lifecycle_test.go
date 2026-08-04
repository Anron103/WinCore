// Tests for the events a start or stop publishes — docs/KNOWN_BUGS.md KB-43.
//
// These exist because the defect they cover was invisible from inside the
// project: `web/mock/server.js` published `module.<name>.started` on its
// start/stop route, the real Core published nothing at all, and nothing
// compared the two. MANUAL_TESTS.md §5 was written against the mock and told
// operators to start and stop a module to generate events — an instruction that
// worked against the fixture and did nothing against a Core, which is the worst
// kind of wrong because it looks like a broken event stream.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/store/memstore"
)

// failingStore is a Store whose SaveEvent always fails, so the trade
// publishLifecycle makes can be checked rather than asserted in a comment.
type failingStore struct{ store.Store }

func (failingStore) SaveEvent(context.Context, eventbus.Event) error {
	return errors.New("store is down")
}

func newLifecycleServer(t *testing.T) (*Server, *eventbus.Bus, *memstore.Store) {
	t.Helper()
	bus := eventbus.New(0)
	st := memstore.New()
	return &Server{
		bus:    bus,
		st:     st,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, bus, st
}

// TestLifecycleTopicIsOutsideEveryModuleNamespace is the regression guard.
//
// module.ValidName documents that a module id becomes the topic prefix
// "module.<id>.", and modules/ping publishes its own "module.ping.started"
// there with a comment saying the topic must be in its own namespace. Core
// publishing to the same place would put two events on one topic for a single
// start — one meaning "the operator did this", one meaning "the module says it
// is up" — with no way for a subscriber to tell them apart.
//
// A module id cannot contain a dot, so "core.*" is unreachable for every module
// that can ever be registered.
func TestLifecycleTopicIsOutsideEveryModuleNamespace(t *testing.T) {
	for _, status := range []module.Status{module.StatusRunning, module.StatusStopped} {
		topic := lifecycleTopic(status)
		if !strings.HasPrefix(topic, "core.") {
			t.Errorf("lifecycleTopic(%s) = %q; must be under \"core.\"", status, topic)
		}
		if strings.HasPrefix(topic, "module.") {
			t.Errorf("lifecycleTopic(%s) = %q; that namespace belongs to the module itself (KB-43)",
				status, topic)
		}
	}
	if lifecycleTopic(module.StatusRunning) == lifecycleTopic(module.StatusStopped) {
		t.Error("start and stop publish the same topic; a subscriber cannot tell them apart")
	}
}

// TestPublishLifecycleReachesBusAndStore checks both destinations. An event
// only on the bus is invisible to anything that was not already listening, and
// the dashboard loads history before it opens the stream.
func TestPublishLifecycleReachesBusAndStore(t *testing.T) {
	s, bus, st := newLifecycleServer(t)
	ctx := context.Background()

	sub := bus.Subscribe("core.*")
	defer bus.Unsubscribe(sub)

	s.publishLifecycle(ctx, "echo", module.StatusRunning)

	select {
	case got := <-sub.C():
		if got.Topic != "core.module.started" {
			t.Errorf("topic = %q, want core.module.started", got.Topic)
		}
		if got.Source != "core" {
			t.Errorf("source = %q, want \"core\" — the operator acted, not the module", got.Source)
		}
		var payload struct {
			Module string `json:"module"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(got.Payload, &payload); err != nil {
			t.Fatalf("payload is not JSON: %v (%s)", err, got.Payload)
		}
		if payload.Module != "echo" || payload.Status != string(module.StatusRunning) {
			t.Errorf("payload = %+v, want module echo, status running", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event reached the bus")
	}

	stored, err := st.ListEvents(ctx, 10)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("store holds %d events, want 1 — history would not show the action", len(stored))
	}
	if stored[0].Topic != "core.module.started" {
		t.Errorf("stored topic = %q, want core.module.started", stored[0].Topic)
	}
}

// TestPublishLifecycleDistinguishesStop guards against both actions collapsing
// into one topic once someone refactors this.
func TestPublishLifecycleDistinguishesStop(t *testing.T) {
	s, bus, _ := newLifecycleServer(t)
	sub := bus.Subscribe("core.*")
	defer bus.Unsubscribe(sub)

	s.publishLifecycle(context.Background(), "discord", module.StatusStopped)

	select {
	case got := <-sub.C():
		if got.Topic != "core.module.stopped" {
			t.Errorf("topic = %q, want core.module.stopped", got.Topic)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event reached the bus")
	}
}

// TestPublishLifecycleSurvivesAStoreFailure. The module really did start; the
// request must not report 500 because an audit row could not be written, and
// the bus must still see the event. A store that is down is a reason to log,
// not a reason to lie about what happened.
func TestPublishLifecycleSurvivesAStoreFailure(t *testing.T) {
	bus := eventbus.New(0)
	s := &Server{
		bus:    bus,
		st:     failingStore{memstore.New()},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	sub := bus.Subscribe("core.*")
	defer bus.Unsubscribe(sub)

	s.publishLifecycle(context.Background(), "echo", module.StatusRunning)

	select {
	case got := <-sub.C():
		if got.Topic != "core.module.started" {
			t.Errorf("topic = %q, want core.module.started", got.Topic)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a store failure swallowed the bus event too")
	}
}
