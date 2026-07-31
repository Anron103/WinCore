package rules_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/store/memstore"
)

// quiet keeps the engine's expected Warn lines out of test output — several
// cases here provoke them on purpose.
func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// waitFor polls until cond is true or the deadline passes. The engine is
// asynchronous by design (it drains its own subscription on its own
// goroutine), so every assertion about its effects is an eventual one.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type collector struct {
	mu   sync.Mutex
	seen []eventbus.Event
}

func (c *collector) collect(sub eventbus.Subscription) {
	for evt := range sub.C() {
		c.mu.Lock()
		c.seen = append(c.seen, evt)
		c.mu.Unlock()
	}
}

func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.seen)
}

func (c *collector) all() []eventbus.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]eventbus.Event, len(c.seen))
	copy(out, c.seen)
	return out
}

// newHarness stands up the real bus and the real memstore — the same types
// main.go wires — plus a collector watching the action topic.
func newHarness(t *testing.T, actionTopic string, seed ...rules.Rule) (*eventbus.Bus, *memstore.Store, *collector) {
	t.Helper()
	bus := eventbus.New(0)
	st := memstore.New()
	for _, r := range seed {
		if _, err := st.CreateRule(context.Background(), r); err != nil {
			t.Fatalf("seed rule: %v", err)
		}
	}
	c := &collector{}
	go c.collect(bus.Subscribe(actionTopic))
	return bus, st, c
}

func TestEnginePublishesOnMatch(t *testing.T) {
	rule := rules.Rule{
		Name:    "github opened -> ai",
		Topic:   "webhook.github",
		Field:   "action",
		Equals:  "opened",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "module.ai.completion_request"},
		Enabled: true,
	}
	bus, st, got := newHarness(t, "module.ai.completion_request", rule)

	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	payload := []byte(`{"action":"opened","title":"a pull request"}`)
	bus.Publish(context.Background(), eventbus.Event{
		ID: "in-1", Topic: "webhook.github", Source: "github", Payload: payload, CreatedAt: time.Now().UTC(),
	})

	waitFor(t, "the follow-on event on the bus", func() bool { return got.count() == 1 })

	out := got.all()[0]
	if out.Topic != "module.ai.completion_request" {
		t.Fatalf("topic = %q, want the action topic", out.Topic)
	}
	if out.Source != rules.SourceName {
		t.Fatalf("source = %q, want %q", out.Source, rules.SourceName)
	}
	if string(out.Payload) != string(payload) {
		t.Fatalf("payload was rewritten: %q", out.Payload)
	}
	if out.ID == "" || out.ID == "in-1" {
		t.Fatalf("expected a fresh event id, got %q", out.ID)
	}

	// Published *and* persisted, so GET /api/v1/events shows what the stream
	// announced — the invariant store.Store documents for SaveEvent.
	waitFor(t, "the follow-on event in the store", func() bool {
		evts, err := st.ListEvents(context.Background(), 0)
		if err != nil {
			t.Fatalf("ListEvents: %v", err)
		}
		for _, e := range evts {
			if e.ID == out.ID {
				return true
			}
		}
		return false
	})

	if matched, limited := engine.Stats(); matched != 1 || limited != 0 {
		t.Fatalf("Stats() = (%d, %d), want (1, 0)", matched, limited)
	}
}

func TestEngineIgnoresNonMatches(t *testing.T) {
	seed := []rules.Rule{
		{Topic: "webhook.github", Field: "action", Equals: "opened",
			Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true},
		{Name: "disabled", Topic: "*",
			Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: false},
	}
	bus, st, got := newHarness(t, "out.topic", seed...)

	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	ctx := context.Background()
	// Wrong topic; right topic but wrong field value; right topic but a
	// payload the condition cannot be evaluated against.
	bus.Publish(ctx, eventbus.Event{ID: "a", Topic: "webhook.stripe", Payload: []byte(`{"action":"opened"}`)})
	bus.Publish(ctx, eventbus.Event{ID: "b", Topic: "webhook.github", Payload: []byte(`{"action":"closed"}`)})
	bus.Publish(ctx, eventbus.Event{ID: "c", Topic: "webhook.github", Payload: []byte(`nope`)})

	// A matching one last, so that observing it proves the three before it
	// were processed and rejected rather than merely not processed yet.
	bus.Publish(ctx, eventbus.Event{ID: "d", Topic: "webhook.github", Payload: []byte(`{"action":"opened"}`)})

	waitFor(t, "the one matching event", func() bool { return got.count() == 1 })
	if n := got.count(); n != 1 {
		t.Fatalf("published %d events, want exactly 1", n)
	}
	if matched, _ := engine.Stats(); matched != 1 {
		t.Fatalf("matched = %d, want 1 (the disabled rule must not fire)", matched)
	}
}

func TestEngineReload(t *testing.T) {
	bus, st, got := newHarness(t, "out.topic")

	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	if n := len(engine.Rules()); n != 0 {
		t.Fatalf("expected an empty rule set, got %d", n)
	}

	ctx := context.Background()
	created, err := st.CreateRule(ctx, rules.Rule{
		Topic: "in.topic", Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	// Not loaded until Reload is called: that is the documented contract.
	bus.Publish(ctx, eventbus.Event{ID: "before", Topic: "in.topic"})
	time.Sleep(50 * time.Millisecond)
	if n := got.count(); n != 0 {
		t.Fatalf("rule fired before Reload (%d events)", n)
	}

	if err := engine.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	bus.Publish(ctx, eventbus.Event{ID: "after", Topic: "in.topic"})
	waitFor(t, "the rule to fire after Reload", func() bool { return got.count() == 1 })

	// Disabling through the store and reloading takes it back out.
	created.Enabled = false
	if _, err := st.UpdateRule(ctx, created); err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	if err := engine.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	bus.Publish(ctx, eventbus.Event{ID: "after-disable", Topic: "in.topic"})
	time.Sleep(50 * time.Millisecond)
	if n := got.count(); n != 1 {
		t.Fatalf("disabled rule still fired (%d events)", n)
	}
}

func TestEnginePollReload(t *testing.T) {
	bus, st, got := newHarness(t, "out.topic")

	engine, err := rules.New(rules.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(), ReloadInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	if _, err := st.CreateRule(context.Background(), rules.Rule{
		Topic: "in.topic", Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true,
	}); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	// Nobody calls Reload here — the poll has to pick the rule up on its own.
	waitFor(t, "the poll to load the new rule", func() bool { return len(engine.Rules()) == 1 })
	bus.Publish(context.Background(), eventbus.Event{ID: "polled", Topic: "in.topic"})
	waitFor(t, "the polled rule to fire", func() bool { return got.count() == 1 })
}

func TestEngineChainDepthLimit(t *testing.T) {
	// The pathological rule: its action topic matches its own pattern, so
	// every event it produces re-triggers it. Without a bound this never
	// stops.
	loop := rules.Rule{
		Name: "self-feeding", Topic: "loop.*",
		Action: rules.Action{Kind: rules.ActionPublish, Topic: "loop.again"}, Enabled: true,
	}
	bus, st, got := newHarness(t, "loop.*", loop)

	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	bus.Publish(context.Background(), eventbus.Event{ID: "seed", Topic: "loop.start"})

	// seed (depth 0, collected) then three engine hops, then the limit.
	waitFor(t, "the chain to reach its limit", func() bool {
		_, limited := engine.Stats()
		return limited > 0
	})
	time.Sleep(100 * time.Millisecond) // give a runaway chain time to be obvious

	want := 1 + rules.DefaultMaxChainDepth // the seed, plus one event per allowed hop
	if n := got.count(); n != want {
		t.Fatalf("chain produced %d events, want %d (seed + %d hops)", n, want, rules.DefaultMaxChainDepth)
	}
}

func TestEngineChainingDisabled(t *testing.T) {
	noChaining := -1
	loop := rules.Rule{
		Topic: "loop.*", Action: rules.Action{Kind: rules.ActionPublish, Topic: "loop.again"}, Enabled: true,
	}
	bus, st, got := newHarness(t, "loop.*", loop)

	engine, err := rules.New(rules.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(), MaxChainDepth: &noChaining,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	bus.Publish(context.Background(), eventbus.Event{ID: "seed", Topic: "loop.start"})
	time.Sleep(100 * time.Millisecond)

	// A negative limit means the engine evaluates nothing at all, including
	// the event from outside — the documented "chaining off" behaviour taken
	// to its literal conclusion.
	if n := got.count(); n != 1 {
		t.Fatalf("got %d events, want just the seed", n)
	}
}

func TestEngineNotifyAction(t *testing.T) {
	rule := rules.Rule{
		Topic: "webhook.*", Action: rules.Action{Kind: rules.ActionNotify, Module: "ai"}, Enabled: true,
	}
	bus, st, _ := newHarness(t, "nothing.here", rule)

	var (
		mu      sync.Mutex
		gotMod  string
		gotEvt  eventbus.Event
		calls   int
		notifer = func(_ context.Context, moduleName string, evt eventbus.Event) error {
			mu.Lock()
			defer mu.Unlock()
			calls++
			gotMod, gotEvt = moduleName, evt
			return nil
		}
	)

	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Notify: notifer, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	bus.Publish(context.Background(), eventbus.Event{ID: "n1", Topic: "webhook.github"})
	waitFor(t, "the notifier to be called", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls == 1
	})

	mu.Lock()
	defer mu.Unlock()
	if gotMod != "ai" {
		t.Fatalf("notified %q, want \"ai\"", gotMod)
	}
	if gotEvt.ID != "n1" {
		t.Fatalf("notifier got event %q, want the matched one", gotEvt.ID)
	}
}

// TestEnginePublishDoesNotBlock is the plan's hard constraint: rule evaluation
// must not block Publish. A notifier that never returns holds the engine's
// evaluation goroutine indefinitely; Publish must still return immediately.
func TestEnginePublishDoesNotBlock(t *testing.T) {
	rule := rules.Rule{
		Topic: "*", Action: rules.Action{Kind: rules.ActionNotify, Module: "slow"}, Enabled: true,
	}
	bus, st, _ := newHarness(t, "nothing.here", rule)

	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	engine, err := rules.New(rules.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(),
		Notify: func(context.Context, string, eventbus.Event) error {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { close(release); engine.Close() }()

	ctx := context.Background()
	bus.Publish(ctx, eventbus.Event{ID: "wedge", Topic: "any.topic"})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the notifier was never called")
	}

	// The engine is now wedged inside the notifier. Publish must not care.
	done := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		for i := 0; i < 500; i++ {
			bus.Publish(ctx, eventbus.Event{ID: "flood", Topic: "any.topic"})
		}
		done <- time.Since(start)
	}()

	select {
	case took := <-done:
		if took > time.Second {
			t.Fatalf("500 publishes took %s with the engine wedged — Publish is being blocked", took)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Publish blocked on the wedged engine")
	}
}

func TestEngineCloseStopsEvaluation(t *testing.T) {
	rule := rules.Rule{
		Topic: "*", Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true,
	}
	bus, st, got := newHarness(t, "out.topic", rule)

	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	bus.Publish(context.Background(), eventbus.Event{ID: "before", Topic: "in.topic"})
	waitFor(t, "the rule to fire", func() bool { return got.count() >= 1 })

	engine.Close()
	engine.Close() // idempotent

	before := got.count()
	bus.Publish(context.Background(), eventbus.Event{ID: "after", Topic: "in.topic"})
	time.Sleep(50 * time.Millisecond)
	if got.count() != before {
		t.Fatalf("the engine acted after Close")
	}
}

// failingStore is the one thing a real store cannot be made to do on demand.
type failingStore struct{ err error }

func (f failingStore) CreateRule(context.Context, rules.Rule) (rules.Rule, error) {
	return rules.Rule{}, f.err
}
func (f failingStore) ListRules(context.Context) ([]rules.Rule, error) { return nil, f.err }
func (f failingStore) UpdateRule(context.Context, rules.Rule) (rules.Rule, error) {
	return rules.Rule{}, f.err
}
func (f failingStore) DeleteRule(context.Context, string) error { return f.err }

func TestEngineNewRequirements(t *testing.T) {
	bus := eventbus.New(0)
	st := memstore.New()

	if _, err := rules.New(rules.Config{Store: st}); err == nil {
		t.Fatal("expected an error with no Bus")
	}
	if _, err := rules.New(rules.Config{Bus: bus}); err == nil {
		t.Fatal("expected an error with no Store")
	}

	// A store that cannot be read is a startup failure, not a silent
	// zero-rule engine — those two look identical from the outside.
	boom := errors.New("database is on fire")
	if _, err := rules.New(rules.Config{Bus: bus, Store: failingStore{err: boom}, Logger: quiet()}); !errors.Is(err, boom) {
		t.Fatalf("New error = %v, want it to wrap %v", err, boom)
	}
}

// TestEngineSkipsInvalidStoredRule covers the row that got into the store
// some other way — hand-written SQL, a future API with a gap — and must not
// take the valid rules down with it.
func TestEngineSkipsInvalidStoredRule(t *testing.T) {
	bus := eventbus.New(0)
	st := memstore.New()
	good := rules.Rule{Topic: "in.topic", Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true}
	if _, err := st.CreateRule(context.Background(), good); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	engine, err := rules.New(rules.Config{
		Bus: bus,
		Store: prependStore{
			Store: st,
			extra: rules.Rule{ID: "bad", Topic: "", Action: rules.Action{Kind: "nonsense"}, Enabled: true},
		},
		Events: st, Logger: quiet(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer engine.Close()

	if n := len(engine.Rules()); n != 1 {
		t.Fatalf("loaded %d rules, want only the valid one", n)
	}
}

// prependStore serves one unvalidatable rule ahead of a real store's rules.
type prependStore struct {
	rules.Store
	extra rules.Rule
}

func (p prependStore) ListRules(ctx context.Context) ([]rules.Rule, error) {
	rest, err := p.Store.ListRules(ctx)
	if err != nil {
		return nil, err
	}
	return append([]rules.Rule{p.extra}, rest...), nil
}
