// Command rulescheck is the end-to-end verification for the rule engine
// (core/internal/rules, Plan I). Like pingcheck and the five module harnesses
// it stands up Core's real infrastructure — the event bus and an in-memory
// store — but unlike all of them there is no module and no process boundary:
// the rule engine is Core code, so the whole thing runs in one process and
// takes no binary to point at.
//
// It self-skips nothing and needs nothing installed. What it proves:
//
//   - a rule matching only on its topic pattern republishes the event on its
//     action topic, and the pattern means exactly what a bus subscription's
//     does, because it is the same matcher;
//   - the payload is carried through byte-for-byte — the whole point of the
//     publish action is putting an existing payload in front of a different
//     consumer, so rewriting it would break the consumer's contract;
//   - the follow-on event is persisted as well as published, so what
//     GET /api/v1/events returns matches what the SSE stream announced;
//   - a payload field condition narrows a matching topic further: the same
//     topic with a different field value produces nothing;
//   - a disabled rule is stored, listed and never fires;
//   - Reload picks up a rule created after the engine started, and drops one
//     that was deleted — the reload mechanism this engine chose;
//   - the optional poll does the same with nobody calling Reload;
//   - a self-feeding rule (its action topic matches its own pattern) stops at
//     the chain-depth limit instead of running forever;
//   - Publish never blocks on the engine, even with the engine wedged inside
//     a slow action — the plan's one hard constraint, and the same
//     non-blocking bargain eventbus.Publish documents for every subscriber;
//   - the notify action reaches the configured callback with the module name;
//   - and Close stops evaluation, leaving nothing acting behind it.
//
// It is a proof harness, not part of Core.
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/store/memstore"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: the rule engine matches, acts, reloads, bounds its chains and never blocks Publish")
}

func run() error {
	for _, step := range []func() error{
		checkTopicOnlyRule,
		checkFieldCondition,
		checkDisabledRule,
		checkReload,
		checkPollReload,
		checkChainDepth,
		checkNonBlocking,
		checkNotify,
		checkCleanStop,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- the checks

func checkTopicOnlyRule() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Name:    "everything under webhook -> ai",
		Topic:   "webhook.*",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "module.ai.completion_request"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	payload := []byte(`{"prompt":"summarise this pull request","request_id":"pr-42"}`)
	h.publish("webhook.github.pull_request", payload)

	out, err := h.await("module.ai.completion_request", 1)
	if err != nil {
		return fmt.Errorf("topic-only rule: %w", err)
	}
	if !bytes.Equal(out[0].Payload, payload) {
		return fmt.Errorf("topic-only rule: payload was rewritten: %q", out[0].Payload)
	}
	if out[0].Source != rules.SourceName {
		return fmt.Errorf("topic-only rule: source = %q, want %q", out[0].Source, rules.SourceName)
	}
	if out[0].ID == "" {
		return fmt.Errorf("topic-only rule: follow-on event has no id")
	}

	// An event outside the pattern must produce nothing. Published before the
	// assertion below so that seeing no second event is meaningful.
	h.publish("module.ping.pong", []byte(`{}`))
	time.Sleep(100 * time.Millisecond)
	if n := h.count("module.ai.completion_request"); n != 1 {
		return fmt.Errorf("topic-only rule: an unrelated topic fired the rule (%d events)", n)
	}

	// Published and persisted both.
	evts, err := h.store.ListEvents(ctx(), 0)
	if err != nil {
		return fmt.Errorf("topic-only rule: list events: %w", err)
	}
	var stored bool
	for _, e := range evts {
		if e.ID == out[0].ID && e.Topic == "module.ai.completion_request" {
			stored = true
		}
	}
	if !stored {
		return fmt.Errorf("topic-only rule: the follow-on event reached the bus but not the store")
	}

	fmt.Println("topic-match:  a topic-pattern rule republished the payload unchanged, on the bus and in the store")
	return nil
}

func checkFieldCondition() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Name:    "only opened pull requests",
		Topic:   "webhook.github",
		Field:   "action",
		Equals:  "opened",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "module.notepadpp.write_request"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	// Same topic, three payloads: one matches, one has the wrong value, one
	// does not carry the field at all.
	h.publish("webhook.github", []byte(`{"action":"closed"}`))
	h.publish("webhook.github", []byte(`{"number":42}`))
	h.publish("webhook.github", []byte(`{"action":"opened","path":"notes/pr-42.txt"}`))

	out, err := h.await("module.notepadpp.write_request", 1)
	if err != nil {
		return fmt.Errorf("field condition: %w", err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := h.count("module.notepadpp.write_request"); n != 1 {
		return fmt.Errorf("field condition: %d events fired, want exactly the matching one", n)
	}
	if !bytes.Contains(out[0].Payload, []byte(`"opened"`)) {
		return fmt.Errorf("field condition: the wrong event fired: %q", out[0].Payload)
	}

	fmt.Println("field-match:  a payload field condition narrowed one topic to one of three payloads")
	return nil
}

func checkDisabledRule() error {
	h := newHarness()
	defer h.close()

	created, err := h.store.CreateRule(ctx(), rules.Rule{
		Name:    "paused",
		Topic:   "in.topic",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"},
		Enabled: false,
	})
	if err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	h.publish("in.topic", []byte(`{}`))
	time.Sleep(150 * time.Millisecond)
	if n := h.count("out.topic"); n != 0 {
		return fmt.Errorf("disabled rule: it fired anyway (%d events)", n)
	}

	// Still stored and still listed — disabling is not deleting.
	all, err := h.store.ListRules(ctx())
	if err != nil {
		return fmt.Errorf("disabled rule: list: %w", err)
	}
	if len(all) != 1 || all[0].ID != created.ID || all[0].Enabled {
		return fmt.Errorf("disabled rule: expected it listed and disabled, got %+v", all)
	}

	fmt.Println("disabled:     a disabled rule stayed in the store, was listed, and never fired")
	return nil
}

func checkReload() error {
	h := newHarness()
	defer h.close()
	if err := h.start(); err != nil {
		return err
	}

	created, err := h.store.CreateRule(ctx(), rules.Rule{
		Topic:   "in.topic",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"},
		Enabled: true,
	})
	if err != nil {
		return fmt.Errorf("create rule: %w", err)
	}

	// Explicit-Reload is the contract: a rule written to the store is not
	// live until someone says so.
	h.publish("in.topic", []byte(`{}`))
	time.Sleep(100 * time.Millisecond)
	if n := h.count("out.topic"); n != 0 {
		return fmt.Errorf("reload: the rule fired before Reload (%d events)", n)
	}

	if err := h.engine.Reload(ctx()); err != nil {
		return fmt.Errorf("reload: %w", err)
	}
	h.publish("in.topic", []byte(`{}`))
	if _, err := h.await("out.topic", 1); err != nil {
		return fmt.Errorf("reload: after Reload: %w", err)
	}

	// And back out again.
	if err := h.store.DeleteRule(ctx(), created.ID); err != nil {
		return fmt.Errorf("reload: delete: %w", err)
	}
	if err := h.engine.Reload(ctx()); err != nil {
		return fmt.Errorf("reload: %w", err)
	}
	h.publish("in.topic", []byte(`{}`))
	time.Sleep(100 * time.Millisecond)
	if n := h.count("out.topic"); n != 1 {
		return fmt.Errorf("reload: a deleted rule still fired (%d events)", n)
	}

	fmt.Println("reload:       Reload() picked up a rule created after start, and dropped one deleted")
	return nil
}

func checkPollReload() error {
	h := newHarness()
	h.reloadEvery = 25 * time.Millisecond
	defer h.close()
	if err := h.start(); err != nil {
		return err
	}

	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Topic:   "in.topic",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}

	// Nobody calls Reload here.
	deadline := time.Now().Add(2 * time.Second)
	for len(h.engine.Rules()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.engine.Rules()) == 0 {
		return fmt.Errorf("poll: the engine never picked the rule up")
	}
	h.publish("in.topic", []byte(`{}`))
	if _, err := h.await("out.topic", 1); err != nil {
		return fmt.Errorf("poll: %w", err)
	}

	fmt.Println("poll:         the optional reload interval loaded a new rule with nobody calling Reload")
	return nil
}

func checkChainDepth() error {
	h := newHarness()
	defer h.close()

	// The rule that would never stop: its action topic matches its own
	// pattern, so every event it produces re-triggers it.
	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Name:    "self-feeding",
		Topic:   "loop.*",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "loop.again"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	h.publish("loop.start", []byte(`{}`))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, limited := h.engine.Stats(); limited > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, limited := h.engine.Stats(); limited == 0 {
		return fmt.Errorf("chain-depth: the chain never hit the limit — is it still running?")
	}
	time.Sleep(200 * time.Millisecond) // a runaway chain would be obvious by now

	// One engine-published event per allowed hop, and then it stops. (The
	// seed is the harness's, and matching() counts only the engine's.)
	if n := h.count("loop.*"); n != rules.DefaultMaxChainDepth {
		return fmt.Errorf("chain-depth: the chain produced %d events, want %d",
			n, rules.DefaultMaxChainDepth)
	}

	fmt.Printf("chain-depth:  a self-feeding rule stopped after %d hops instead of running forever\n",
		rules.DefaultMaxChainDepth)
	return nil
}

func checkNonBlocking() error {
	h := newHarness()
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	h.notify = func(context.Context, string, eventbus.Event) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	defer func() { close(release); h.close() }()

	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Topic:   "*",
		Action:  rules.Action{Kind: rules.ActionNotify, Module: "slow"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	h.publish("any.topic", []byte(`{}`))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		return fmt.Errorf("non-blocking: the action was never invoked")
	}

	// The engine is now stuck inside the action. Publish must not care: it is
	// an ordinary subscriber and the bus drops for a slow one rather than
	// waiting.
	// More than a subscriber's buffer, so this also crosses the bus's
	// drop-rather-than-block path with the engine as the slow subscriber.
	const floodSize = collectorBuffer + 2000

	done := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		for i := 0; i < floodSize; i++ {
			h.publish("any.topic", []byte(`{}`))
		}
		done <- time.Since(start)
	}()

	select {
	case took := <-done:
		if took > 2*time.Second {
			return fmt.Errorf("non-blocking: %d publishes took %s against a wedged engine", floodSize, took)
		}
		fmt.Printf("non-blocking: %d publishes took %s with the engine wedged inside an action\n",
			floodSize, took.Round(time.Microsecond))
	case <-time.After(5 * time.Second):
		return fmt.Errorf("non-blocking: Publish blocked on the wedged engine")
	}
	return nil
}

func checkNotify() error {
	h := newHarness()
	var (
		mu     sync.Mutex
		gotMod string
		gotID  string
	)
	h.notify = func(_ context.Context, moduleName string, evt eventbus.Event) error {
		mu.Lock()
		defer mu.Unlock()
		gotMod, gotID = moduleName, evt.ID
		return nil
	}
	defer h.close()

	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Topic:   "webhook.*",
		Action:  rules.Action{Kind: rules.ActionNotify, Module: "ai"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	h.publishID("notify-1", "webhook.github", []byte(`{}`))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := gotID != ""
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMod != "ai" || gotID != "notify-1" {
		return fmt.Errorf("notify: callback got (%q, %q), want (\"ai\", \"notify-1\")", gotMod, gotID)
	}

	fmt.Println("notify:       a notify action reached the callback with the module name and the event")
	return nil
}

func checkCleanStop() error {
	h := newHarness()
	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Topic:   "in.topic",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	h.publish("in.topic", []byte(`{}`))
	if _, err := h.await("out.topic", 1); err != nil {
		return fmt.Errorf("clean-stop: %w", err)
	}

	h.engine.Close()
	h.engine.Close() // idempotent

	before := h.count("out.topic")
	h.publish("in.topic", []byte(`{}`))
	time.Sleep(150 * time.Millisecond)
	if h.count("out.topic") != before {
		return fmt.Errorf("clean-stop: the engine acted after Close")
	}

	fmt.Println("clean-stop:   Close stopped evaluation; nothing acted after it")
	return nil
}

// ------------------------------------------------------------- the scaffolding

// harness is Core's real infrastructure — the same bus and store types
// main.go wires — plus one collector.
//
// The collector subscribes to "*" at construction, before anything is
// published and before the engine exists, and every check filters the
// recorded events by pattern afterwards. Subscribing once up front rather
// than per assertion is what makes "no event was produced" a real claim: a
// subscription created after the publish would report the same emptiness
// whether the rule fired or not.
type harness struct {
	bus    *eventbus.Bus
	store  *memstore.Store
	engine *rules.Engine

	notify      rules.NotifyFunc
	reloadEvery time.Duration

	sub  eventbus.Subscription
	mu   sync.Mutex
	seen []eventbus.Event
	seq  int
}

// collectorBuffer is the per-subscriber buffer the harness's bus hands out.
// It is larger than the bus's own default because one check floods the bus on
// purpose and the collector should not be the thing that loses events; the
// bus's documented drop-past-the-buffer behaviour is not what this harness is
// testing.
const collectorBuffer = 4096

func newHarness() *harness {
	h := &harness{bus: eventbus.New(collectorBuffer), store: memstore.New()}
	h.sub = h.bus.Subscribe("*")
	go func() {
		for evt := range h.sub.C() {
			h.mu.Lock()
			h.seen = append(h.seen, evt)
			h.mu.Unlock()
		}
	}()
	return h
}

// start builds the engine.
func (h *harness) start() error {
	engine, err := rules.New(rules.Config{
		Bus:            h.bus,
		Store:          h.store,
		Events:         h.store,
		Notify:         h.notify,
		ReloadInterval: h.reloadEvery,
		// The engine's own Warn lines are expected here — several checks
		// provoke them deliberately — so they go nowhere rather than into a
		// harness whose output autotest.sh greps.
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		return fmt.Errorf("start engine: %w", err)
	}
	h.engine = engine
	return nil
}

func (h *harness) close() {
	if h.engine != nil {
		h.engine.Close()
	}
	h.bus.Unsubscribe(h.sub)
}

func (h *harness) publish(topic string, payload []byte) {
	h.mu.Lock()
	h.seq++
	id := fmt.Sprintf("in-%d", h.seq)
	h.mu.Unlock()
	h.publishID(id, topic, payload)
}

func (h *harness) publishID(id, topic string, payload []byte) {
	h.bus.Publish(ctx(), eventbus.Event{
		ID: id, Topic: topic, Source: "rulescheck", Payload: payload, CreatedAt: time.Now().UTC(),
	})
}

// matching returns the recorded events whose topic matches pattern, using the
// bus's own matcher so "loop.*" here means what it means everywhere else.
// Events the harness itself published are excluded: every check asks what the
// *engine* produced.
func (h *harness) matching(pattern string) []eventbus.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []eventbus.Event
	for _, evt := range h.seen {
		if evt.Source != rules.SourceName {
			continue
		}
		if eventbus.Matches(pattern, evt.Topic) {
			out = append(out, evt)
		}
	}
	return out
}

func (h *harness) count(pattern string) int { return len(h.matching(pattern)) }

// await waits for at least n engine-published events on pattern and returns
// them. Every assertion about the engine is an eventual one — it drains its
// own subscription on its own goroutine, which is exactly why it cannot block
// Publish.
func (h *harness) await(pattern string, n int) ([]eventbus.Event, error) {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := h.matching(pattern); len(got) >= n {
			return got, nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for %d event(s) on %q", n, pattern)
}

func ctx() context.Context { return context.Background() }
