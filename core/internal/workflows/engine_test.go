package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
)

// The engine is tested against the real *eventbus.Bus and a store that is a
// hand-written stand-in rather than memstore, because memstore imports this
// package — the dependency only goes one way, and a test that inverted it would
// not compile. The stand-in is deliberately simple: what these tests are about
// is the engine's behaviour, and memstore's own conformance is tested where it
// lives.

type fakeStore struct {
	mu        sync.Mutex
	workflows []Workflow
	runs      []Run
	seq       int

	// failCreateRun makes CreateRun fail, to prove the engine refuses to
	// execute a run it could not record.
	failCreateRun bool
}

func (f *fakeStore) CreateWorkflow(_ context.Context, w Workflow) (Workflow, error) {
	if err := w.Validate(); err != nil {
		return Workflow{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	if w.ID == "" {
		w.ID = fmt.Sprintf("wf-%d", f.seq)
	}
	w.CreatedAt = time.Now().UTC()
	w.UpdatedAt = w.CreatedAt
	f.workflows = append(f.workflows, w.Normalize())
	return w, nil
}

func (f *fakeStore) ListWorkflows(context.Context) ([]Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Workflow(nil), f.workflows...), nil
}

func (f *fakeStore) GetWorkflow(_ context.Context, id string) (Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.workflows {
		if w.ID == id {
			return w, nil
		}
	}
	return Workflow{}, ErrNotFound
}

func (f *fakeStore) UpdateWorkflow(_ context.Context, w Workflow) (Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, existing := range f.workflows {
		if existing.ID == w.ID {
			f.workflows[i] = w.Normalize()
			return w, nil
		}
	}
	return Workflow{}, ErrNotFound
}

func (f *fakeStore) DeleteWorkflow(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, existing := range f.workflows {
		if existing.ID == id {
			f.workflows = append(f.workflows[:i], f.workflows[i+1:]...)
			return nil
		}
	}
	return nil
}

func (f *fakeStore) CreateRun(_ context.Context, r Run) (Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCreateRun {
		return Run{}, fmt.Errorf("the store is unavailable")
	}
	f.seq++
	r.ID = fmt.Sprintf("run-%d", f.seq)
	r.CreatedAt = time.Now().UTC()
	r.UpdatedAt = r.CreatedAt
	f.runs = append(f.runs, r.Normalize())
	return r, nil
}

func (f *fakeStore) UpdateRun(_ context.Context, id string, status RunStatus, step int, errMsg string) (Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, r := range f.runs {
		if r.ID != id {
			continue
		}
		r.Status, r.Step, r.Error = status, step, errMsg
		r = r.Normalize()
		r.UpdatedAt = time.Now().UTC()
		f.runs[i] = r
		return r, nil
	}
	return Run{}, ErrNotFound
}

func (f *fakeStore) GetRun(_ context.Context, id string) (Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.runs {
		if r.ID == id {
			return r, nil
		}
	}
	return Run{}, ErrNotFound
}

func (f *fakeStore) ListRuns(_ context.Context, filter RunFilter) ([]Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Run
	for _, r := range f.runs {
		if filter.WorkflowID != "" && r.WorkflowID != filter.WorkflowID {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeStore) AbandonRunningRuns(_ context.Context, reason string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for i, r := range f.runs {
		if r.Status != RunRunning {
			continue
		}
		r.Status, r.Error = RunFailed, reason
		f.runs[i] = r.Normalize()
		n++
	}
	return n, nil
}

// ------------------------------------------------------------------ harness

type harness struct {
	t      *testing.T
	bus    *eventbus.Bus
	store  *fakeStore
	engine *Engine

	sub  eventbus.Subscription
	mu   sync.Mutex
	seen []eventbus.Event
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	// The buffer must exceed the largest burst any test in this file publishes
	// — TestAStuckRunBlocksNothing sends 2000 noise events in a tight loop.
	// The bus drops rather than blocks (KB-8, deliberately), so a buffer
	// smaller than the burst lets a test's own noise evict the event it is
	// waiting for, and the failure reads as "the engine did not publish" when
	// the engine did. That was a 1-in-5 flake at 1024.
	h := &harness{t: t, bus: eventbus.New(8192), store: &fakeStore{}}
	h.sub = h.bus.Subscribe("*")
	go func() {
		for evt := range h.sub.C() {
			h.mu.Lock()
			h.seen = append(h.seen, evt)
			h.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		if h.engine != nil {
			h.engine.Close()
		}
		h.bus.Unsubscribe(h.sub)
	})
	return h
}

func (h *harness) start(cfg Config) {
	h.t.Helper()
	cfg.Bus = h.bus
	cfg.Store = h.store
	// The engine's Warn lines are expected — several tests provoke them — so
	// they go nowhere rather than into the test output.
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	engine, err := New(cfg)
	if err != nil {
		h.t.Fatalf("New: %v", err)
	}
	h.engine = engine
}

func (h *harness) publish(topic string, payload []byte) string {
	id := fmt.Sprintf("in-%d", time.Now().UnixNano())
	h.bus.Publish(context.Background(), eventbus.Event{
		ID: id, Topic: topic, Source: "test", Payload: payload, CreatedAt: time.Now().UTC(),
	})
	return id
}

// awaitTopic waits for at least n engine-published events on topic.
func (h *harness) awaitTopic(topic string, n int) []eventbus.Event {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := h.matching(topic); len(got) >= n {
			return got
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %d event(s) on %q; saw %d", n, topic, len(h.matching(topic)))
	return nil
}

func (h *harness) matching(topic string) []eventbus.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []eventbus.Event
	for _, evt := range h.seen {
		if evt.Source == SourceName && evt.Topic == topic {
			out = append(out, evt)
		}
	}
	return out
}

// awaitRun waits for the run to reach a terminal status and returns it.
func (h *harness) awaitRun(status RunStatus) Run {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runs, _ := h.store.ListRuns(context.Background(), RunFilter{Status: status})
		if len(runs) > 0 {
			return runs[0]
		}
		time.Sleep(2 * time.Millisecond)
	}
	all, _ := h.store.ListRuns(context.Background(), RunFilter{})
	h.t.Fatalf("timed out waiting for a %s run; runs are %+v", status, all)
	return Run{}
}

// answer replies to the first request on reqTopic with an event on resTopic
// carrying event_id set to the request's id, which is the correlation
// convention modules/ai/payload.go implements.
func (h *harness) answer(reqTopic, resTopic string, body map[string]any) {
	sub := h.bus.Subscribe(reqTopic)
	go func() {
		defer h.bus.Unsubscribe(sub)
		evt, ok := <-sub.C()
		if !ok {
			return
		}
		if body == nil {
			body = map[string]any{}
		}
		body["event_id"] = evt.ID
		payload, _ := json.Marshal(body)
		h.bus.Publish(context.Background(), eventbus.Event{
			ID: "res-" + evt.ID, Topic: resTopic, Source: "fake-module",
			Payload: payload, CreatedAt: time.Now().UTC(),
		})
	}()
	// Give the subscription a moment to exist before the caller publishes the
	// trigger. Bus.Publish delivers to the subscriptions that exist when it is
	// called, so this is the same race the engine avoids by subscribing before
	// it publishes.
	time.Sleep(10 * time.Millisecond)
}

// ------------------------------------------------------------------- tests

func TestNewRequiresBusAndStore(t *testing.T) {
	if _, err := New(Config{Store: &fakeStore{}}); err == nil {
		t.Error("New with no Bus succeeded")
	}
	if _, err := New(Config{Bus: eventbus.New(0)}); err == nil {
		t.Error("New with no Store succeeded")
	}
}

// A fire-and-forget step is the one four of this repo's five modules can
// actually be used with, so it is the first thing that has to work.
func TestFireAndForgetStepRunsAndCompletes(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Name:    "notify then note",
		Trigger: "webhook.*",
		Steps: []Step{
			{ModuleID: "discord", Action: "send"},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	payload := []byte(`{"content":"a push landed"}`)
	h.publish("webhook.github", payload)

	got := h.awaitTopic("module.discord.send_request", 1)
	if string(got[0].Payload) != string(payload) {
		t.Errorf("payload = %q, want it carried through unchanged as %q", got[0].Payload, payload)
	}
	h.awaitTopic("module.obsidian.write_request", 1)

	run := h.awaitRun(RunDone)
	if run.Step != 2 || run.StepCount != 2 {
		t.Errorf("run reached step %d of %d, want 2 of 2", run.Step, run.StepCount)
	}
	if run.TriggerEventID == "" {
		t.Error("run does not record the event that triggered it")
	}
}

// The plan's headline shape: the second step happens only if the first
// succeeded. With a confirmed first step, "succeeded" is a real answer.
func TestConfirmedStepGatesTheNext(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ok        bool
		wantWrite int
		wantRun   RunStatus
	}{
		{name: "first step succeeds", ok: true, wantWrite: 1, wantRun: RunDone},
		{name: "first step fails", ok: false, wantWrite: 0, wantRun: RunFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
				Trigger: "webhook.*",
				Steps: []Step{
					{
						ModuleID:           "ai",
						Action:             "completion",
						ResultTopic:        "module.ai.completion_result",
						ResultField:        "ok",
						ResultFailureValue: "false",
						Timeout:            2 * time.Second,
					},
					{ModuleID: "obsidian", Action: "write"},
				},
				Enabled: true,
			}); err != nil {
				t.Fatalf("create workflow: %v", err)
			}
			h.start(Config{})

			h.answer("module.ai.completion_request", "module.ai.completion_result",
				map[string]any{"ok": tc.ok})
			h.publish("webhook.github", []byte(`{"prompt":"summarise"}`))

			run := h.awaitRun(tc.wantRun)
			if got := len(h.matching("module.obsidian.write_request")); got != tc.wantWrite {
				t.Errorf("obsidian requests = %d, want %d", got, tc.wantWrite)
			}
			if tc.wantRun == RunFailed && run.Error == "" {
				t.Error("a failed run carries no reason")
			}
			if tc.wantRun == RunDone && run.Error != "" {
				t.Errorf("a done run carries an error: %q", run.Error)
			}
		})
	}
}

// The plan's fourth constraint, and the thing that makes a stopped module
// survivable: no result means a failed step, not a hang.
func TestStepTimesOutRatherThanHanging(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{
			// Nothing is listening on this module's topics: the module is
			// "stopped" as far as the bus is concerned.
			{ModuleID: "ai", Action: "completion", ResultTopic: "module.ai.completion_result", Timeout: 150 * time.Millisecond},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	start := time.Now()
	h.publish("webhook.github", []byte(`{}`))
	run := h.awaitRun(RunFailed)

	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the run took %s to fail; the step timeout is 150ms", elapsed)
	}
	if run.Step != 1 {
		t.Errorf("run stopped on step %d, want 1", run.Step)
	}
	if got := len(h.matching("module.obsidian.write_request")); got != 0 {
		t.Errorf("the second step ran %d time(s) after the first timed out", got)
	}
}

// A result that is not this step's answer must not end the wait. Without
// correlation, two runs asking the same module take each other's results.
func TestUncorrelatedResultIsIgnored(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{{
			ModuleID:    "ai",
			Action:      "completion",
			ResultTopic: "module.ai.completion_result",
			Timeout:     400 * time.Millisecond,
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	// Somebody else's answer, on the right topic, with the wrong event_id.
	go func() {
		sub := h.bus.Subscribe("module.ai.completion_request")
		defer h.bus.Unsubscribe(sub)
		if _, ok := <-sub.C(); !ok {
			return
		}
		h.bus.Publish(context.Background(), eventbus.Event{
			ID: "someone-else", Topic: "module.ai.completion_result", Source: "fake-module",
			Payload: []byte(`{"ok":true,"event_id":"a-different-request"}`), CreatedAt: time.Now().UTC(),
		})
	}()
	time.Sleep(10 * time.Millisecond)

	h.publish("webhook.github", []byte(`{}`))

	// It times out, which is the correct outcome: its answer never came.
	run := h.awaitRun(RunFailed)
	if run.Step != 1 {
		t.Errorf("run stopped on step %d, want 1", run.Step)
	}
}

// CorrelateAny is the documented opt-out for a module that publishes no
// correlation key, and it has to actually work or the escape hatch is a lie.
func TestCorrelateAnyTakesTheFirstResult(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{{
			ModuleID:         "ai",
			Action:           "completion",
			ResultTopic:      "module.ai.completion_result",
			CorrelationField: CorrelateAny,
			Timeout:          2 * time.Second,
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	go func() {
		sub := h.bus.Subscribe("module.ai.completion_request")
		defer h.bus.Unsubscribe(sub)
		if _, ok := <-sub.C(); !ok {
			return
		}
		h.bus.Publish(context.Background(), eventbus.Event{
			ID: "anything", Topic: "module.ai.completion_result", Source: "fake-module",
			Payload: []byte(`{"ok":true}`), CreatedAt: time.Now().UTC(),
		})
	}()
	time.Sleep(10 * time.Millisecond)

	h.publish("webhook.github", []byte(`{}`))
	h.awaitRun(RunDone)
}

// Branching: an on_failure step runs when the one before it failed, an
// on_success step does not, and a skip does not disarm the branch after it.
func TestBranchingOnStepOutcome(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{
			{ModuleID: "ai", Action: "completion", ResultTopic: "module.ai.completion_result", Timeout: 100 * time.Millisecond},
			{ModuleID: "obsidian", Action: "write", Condition: OnSuccess},
			{ModuleID: "discord", Action: "send", Condition: OnFailure},
			{ModuleID: "telegram", Action: "send", Condition: Always},
		},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	h.publish("webhook.github", []byte(`{}`)) // step 1 will time out

	h.awaitTopic("module.discord.send_request", 1)  // on_failure ran
	h.awaitTopic("module.telegram.send_request", 1) // always ran
	run := h.awaitRun(RunFailed)

	if got := len(h.matching("module.obsidian.write_request")); got != 0 {
		t.Errorf("the on_success step ran %d time(s) after a failure", got)
	}
	// The run is failed even though the compensating steps worked: the
	// compensation happened, the failure still did.
	if run.Step != 4 {
		t.Errorf("run's last executed step = %d, want 4", run.Step)
	}
}

// A skipped step must not report itself as an outcome, or every branch after
// the first one is silently disarmed.
func TestSkipDoesNotCountAsSuccess(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{
			{ModuleID: "ai", Action: "completion", ResultTopic: "module.ai.completion_result", Timeout: 100 * time.Millisecond},
			{ModuleID: "obsidian", Action: "write", Condition: OnSuccess}, // skipped
			{ModuleID: "discord", Action: "send", Condition: OnFailure},   // must still run
		},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	h.publish("webhook.github", []byte(`{}`))
	h.awaitTopic("module.discord.send_request", 1)
	h.awaitRun(RunFailed)
}

func TestDisabledWorkflowNeverRuns(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps:   []Step{{ModuleID: "discord", Action: "send"}},
		Enabled: false,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	h.publish("webhook.github", []byte(`{}`))
	time.Sleep(200 * time.Millisecond)

	if got := len(h.matching("module.discord.send_request")); got != 0 {
		t.Errorf("a disabled workflow published %d request(s)", got)
	}
	runs, _ := h.store.ListRuns(context.Background(), RunFilter{})
	if len(runs) != 0 {
		t.Errorf("a disabled workflow recorded %d run(s)", len(runs))
	}
}

// The loop guard. A workflow triggering on "module.*" would otherwise match the
// requests it publishes itself and run forever.
func TestEngineIgnoresItsOwnEvents(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "module.*",
		Steps:   []Step{{ModuleID: "discord", Action: "send"}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	h.publish("module.telegram.message_received", []byte(`{}`))
	time.Sleep(300 * time.Millisecond)

	// Exactly one: the trigger produced one request, and that request did not
	// trigger the workflow again.
	if got := len(h.matching("module.discord.send_request")); got != 1 {
		t.Errorf("published %d requests, want exactly 1 — the engine re-triggered on its own event", got)
	}
}

func TestReloadPicksUpChanges(t *testing.T) {
	h := newHarness(t)
	h.start(Config{})

	if len(h.engine.Workflows()) != 0 {
		t.Fatalf("engine started with %d workflows, want 0", len(h.engine.Workflows()))
	}

	created, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps:   []Step{{ModuleID: "discord", Action: "send"}},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}

	// Not live until Reload — the mechanism this engine chose, deliberately not
	// a poll that nobody can shorten.
	h.publish("webhook.github", []byte(`{}`))
	time.Sleep(100 * time.Millisecond)
	if got := len(h.matching("module.discord.send_request")); got != 0 {
		t.Errorf("a workflow acted before Reload (%d requests)", got)
	}

	if err := h.engine.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	h.publish("webhook.github", []byte(`{}`))
	h.awaitTopic("module.discord.send_request", 1)

	if err := h.store.DeleteWorkflow(context.Background(), created.ID); err != nil {
		t.Fatalf("delete workflow: %v", err)
	}
	if err := h.engine.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	before := len(h.matching("module.discord.send_request"))
	h.publish("webhook.github", []byte(`{}`))
	time.Sleep(150 * time.Millisecond)
	if got := len(h.matching("module.discord.send_request")); got != before {
		t.Errorf("a deleted workflow still acted (%d -> %d)", before, got)
	}
}

// An unusable workflow is skipped and logged, not fatal: one bad row must not
// take the others out with it.
func TestReloadSkipsInvalidWorkflows(t *testing.T) {
	h := newHarness(t)
	// Written past CreateWorkflow's validation, the way a hand-written INSERT
	// or a schema change from a newer build would arrive.
	h.store.workflows = append(h.store.workflows,
		Workflow{ID: "bad", Trigger: "", Enabled: true},
		Workflow{ID: "good", Trigger: "webhook.*", Enabled: true,
			Steps: []Step{{ModuleID: "discord", Action: "send"}}},
	)
	h.start(Config{})

	if got := len(h.engine.Workflows()); got != 1 {
		t.Fatalf("engine loaded %d workflows, want 1 (the invalid one skipped)", got)
	}
	h.publish("webhook.github", []byte(`{}`))
	h.awaitTopic("module.discord.send_request", 1)
}

// Plan N step 5: a restart must not silently lose a partially-completed
// workflow. The engine closes out what the last process left behind.
func TestNewAbandonsRunsLeftInFlight(t *testing.T) {
	h := newHarness(t)
	h.store.runs = append(h.store.runs, Run{
		ID: "run-stale", WorkflowID: "wf-1", Status: RunRunning, Step: 3, StepCount: 5,
	})
	h.start(Config{})

	got, err := h.store.GetRun(context.Background(), "run-stale")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Status != RunFailed {
		t.Errorf("run status = %q, want %q", got.Status, RunFailed)
	}
	if got.Error != AbandonedReason {
		t.Errorf("run error = %q, want the abandoned reason", got.Error)
	}
	// The step it reached survives, which is the only thing that makes the row
	// worth reading afterwards.
	if got.Step != 3 || got.StepCount != 5 {
		t.Errorf("run says step %d of %d, want 3 of 5", got.Step, got.StepCount)
	}
}

// A run the store could not record must not execute. "A restart does not
// silently lose a partial workflow" is worth nothing if the engine will happily
// run one that was never written down.
func TestRunIsNotStartedWhenItCannotBeRecorded(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps:   []Step{{ModuleID: "discord", Action: "send"}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})
	h.store.mu.Lock()
	h.store.failCreateRun = true
	h.store.mu.Unlock()

	h.publish("webhook.github", []byte(`{}`))
	time.Sleep(200 * time.Millisecond)

	if got := len(h.matching("module.discord.send_request")); got != 0 {
		t.Errorf("the engine published %d request(s) for a run it could not record", got)
	}
}

// The plan's second constraint: a stuck workflow must block neither the bus nor
// another workflow.
func TestAStuckRunBlocksNothing(t *testing.T) {
	h := newHarness(t)
	// A workflow whose first step waits for a result nothing will ever send.
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Name:    "stuck",
		Trigger: "stuck.trigger",
		Steps: []Step{{
			ModuleID: "ai", Action: "completion",
			ResultTopic: "module.ai.completion_result", Timeout: MaxStepTimeout,
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Name:    "healthy",
		Trigger: "healthy.trigger",
		Steps:   []Step{{ModuleID: "discord", Action: "send"}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	h.publish("stuck.trigger", []byte(`{}`))
	time.Sleep(50 * time.Millisecond)

	// Publish is not blocked by the wedged run.
	start := time.Now()
	for i := 0; i < 2000; i++ {
		h.publish("noise.topic", []byte(`{}`))
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("2000 publishes took %s with a run stuck on a step", took)
	}

	// And the other workflow still runs.
	h.publish("healthy.trigger", []byte(`{}`))
	h.awaitTopic("module.discord.send_request", 1)

	// Close must not wait out the stuck step's 10-minute timeout.
	done := make(chan struct{})
	go func() { h.engine.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited on the stuck run instead of cancelling it")
	}
	h.engine = nil // already closed; keep the cleanup from doing it twice

	// The cancelled run is recorded as failed, not left claiming to be running
	// — the same visibility a crash gets from AbandonRunningRuns.
	runs, _ := h.store.ListRuns(context.Background(), RunFilter{Status: RunRunning})
	if len(runs) != 0 {
		t.Errorf("%d run(s) still marked running after Close", len(runs))
	}
}

func TestConcurrencyLimitRefusesRatherThanQueues(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{{
			ModuleID: "ai", Action: "completion",
			ResultTopic: "module.ai.completion_result", Timeout: 5 * time.Second,
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{MaxConcurrentRuns: 2})

	for i := 0; i < 5; i++ {
		h.publish("webhook.github", []byte(`{}`))
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.engine.Stats().Refused > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	stats := h.engine.Stats()
	if stats.Started != 2 {
		t.Errorf("started %d runs, want 2 (the limit)", stats.Started)
	}
	if stats.Refused != 3 {
		t.Errorf("refused %d runs, want 3", stats.Refused)
	}
	if stats.MaxConcurrentRuns != 2 {
		t.Errorf("Stats reports a limit of %d, want 2", stats.MaxConcurrentRuns)
	}
	// Refused, not queued: the requests for the three dropped triggers never
	// appear, even after the first two are done.
	if got := len(h.matching("module.ai.completion_request")); got != 2 {
		t.Errorf("published %d requests, want 2 — refused runs must not be queued", got)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	h := newHarness(t)
	h.start(Config{})
	h.engine.Close()
	h.engine.Close()
	h.engine = nil
}

// A result the engine cannot read must not stop a workflow that was working:
// the unknown case fails open here, deliberately and unlike sync.Scope.
func TestUnreadableResultPayloadIsTreatedAsSuccess(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{{
			ModuleID: "ai", Action: "completion",
			ResultTopic:        "module.ai.completion_result",
			ResultField:        "ok",
			ResultFailureValue: "false",
			// CorrelateAny, because with the default correlation field an
			// unreadable payload cannot be correlated either and the step would
			// time out instead — a different behaviour, tested elsewhere. This
			// isolates the outcome decision.
			CorrelationField: CorrelateAny,
			Timeout:          2 * time.Second,
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})

	go func() {
		sub := h.bus.Subscribe("module.ai.completion_request")
		defer h.bus.Unsubscribe(sub)
		if _, ok := <-sub.C(); !ok {
			return
		}
		h.bus.Publish(context.Background(), eventbus.Event{
			ID: "res", Topic: "module.ai.completion_result", Source: "fake-module",
			Payload: []byte(`this is not JSON`), CreatedAt: time.Now().UTC(),
		})
	}()
	time.Sleep(10 * time.Millisecond)

	h.publish("webhook.github", []byte(`{}`))
	h.awaitRun(RunDone)
}

// Close cancels a step's wait but it did not stop the step loop. runStep's
// select on runCtx ends a waiting step and reports it as a failure — the right
// answer for that step — and shouldRun then ran every remaining OnFailure and
// Always step, publishing a request event for each, up to MaxSteps. For the
// canonical "tell someone what happened" final step that is a Discord or
// Telegram send fired on every Core shutdown, unconfirmable, while the run is
// recorded failed.
func TestShutdownStopsDispatchingRatherThanOnlyEndingWaits(t *testing.T) {
	h := newHarness(t)
	if _, err := h.store.CreateWorkflow(context.Background(), Workflow{
		Trigger: "webhook.*",
		Steps: []Step{
			// Nothing answers this one, so the run is parked in its wait when
			// Close arrives.
			{
				ModuleID: "ai", Action: "completion",
				ResultTopic: "module.ai.completion_result", Timeout: 30 * time.Second,
			},
			{ModuleID: "telegram", Action: "send", Condition: Always},
			{ModuleID: "discord", Action: "send", Condition: OnFailure},
		},
		Enabled: true,
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	h.start(Config{})
	h.publish("webhook.github", []byte(`{}`))
	h.awaitTopic("module.ai.completion_request", 1) // the run is now waiting

	h.engine.Close() // waits for in-flight runs, so nothing is still deciding

	// The recorder goroutine lags the bus, so settle against a sentinel
	// published after Close. A subscription channel is ordered, so once the
	// sentinel is recorded, everything the engine published before Close
	// returned is recorded too — which is what makes asserting an *absence*
	// here mean something.
	h.publish("test.settled", nil)
	settled := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		h.mu.Lock()
		for _, evt := range h.seen {
			if evt.Topic == "test.settled" {
				settled = true
			}
		}
		h.mu.Unlock()
		if settled {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !settled {
		t.Fatal("the sentinel never arrived; the recorder is not keeping up and this proves nothing")
	}

	for _, topic := range []string{"module.telegram.send_request", "module.discord.send_request"} {
		if got := h.matching(topic); len(got) != 0 {
			t.Errorf("shutdown dispatched %d event(s) on %q — a message sent on every Core shutdown",
				len(got), topic)
		}
	}
}
