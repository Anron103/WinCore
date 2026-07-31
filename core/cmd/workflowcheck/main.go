// Command workflowcheck is the end-to-end verification for the workflow engine
// (core/internal/workflows, Plan N). Like rulescheck and schedulercheck it
// stands up Core's real infrastructure — the event bus and an in-memory store —
// with no module and no process boundary: the engine is Core code, so the whole
// thing runs in one process and takes no binary to point at.
//
// Where it differs from those two is that a workflow step is a *conversation*,
// so this harness plays the other side of it. `fakeModule` subscribes to a
// module's request topic and answers on its result topic with the correlation
// convention the AI module actually implements (event_id echoes the request
// event's id — see modules/ai/payload.go). That is the only way to prove the
// thing the plan is really about: that a step waits for the right answer and
// that the next step depends on it.
//
// It self-skips nothing and needs nothing installed. What it proves:
//
//   - a trigger match starts a run and the steps go out on
//     "module.<id>.<action>_request", the convention every module already
//     implements — no new protocol, which is the plan's first constraint;
//   - the triggering payload is carried through byte-for-byte to every step,
//     the same bargain a rule action makes;
//   - a confirmed step waits for its result and the next step depends on it:
//     ok:false stops the chain, ok:true continues it — the plan's headline
//     example, with a real answer rather than a hopeful one;
//   - a result belonging to another request does not end the wait, so two runs
//     asking the same module cannot take each other's answers;
//   - a stopped module is a failed step, not a hang: the step times out and the
//     run is recorded as failed on the step it reached — the plan's fourth
//     constraint;
//   - a branch runs on failure and an "always" step runs either way, while the
//     failure still stands: compensation happened, the failure still did;
//   - a fire-and-forget step (no result topic) succeeds on publish, which is
//     what the four modules in this repo that publish no result require;
//   - the run record says which step it is on *while* it is on it, which is
//     what makes plan N step 5 mean anything;
//   - a run left in flight by a previous process is abandoned at startup, not
//     resumed and not silently forgotten;
//   - a stuck run blocks neither Publish nor another workflow, and Close does
//     not wait it out — the plan's second constraint;
//   - and the engine ignores its own events, so a workflow triggering on
//     "module.*" does not feed itself forever.
//
// It is a proof harness, not part of Core.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/workflows"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: the workflow engine dispatches steps, waits for the right results, branches, times out and survives a restart")
}

func run() error {
	for _, step := range []func() error{
		checkFireAndForget,
		checkConfirmedStepGates,
		checkCorrelation,
		checkTimeout,
		checkBranching,
		checkRunProgress,
		checkRestartAbandons,
		checkNonBlocking,
		checkNoSelfTrigger,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- the checks

// checkFireAndForget is the shape four of this repo's five modules can actually
// be used with today. Discord, Telegram, Obsidian and Notepad++ publish nothing
// back, so a step against one of them succeeds when its request reaches the bus
// — which is a weaker claim than "the module did it", and is exactly why the
// result topic is optional rather than required.
func checkFireAndForget() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Name:    "notify discord, then write the note",
		Trigger: "webhook.*",
		Steps: []workflows.Step{
			{ModuleID: "discord", Action: "send"},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	payload := []byte(`{"content":"a push landed on main","title":"push"}`)
	h.publish("webhook.github", payload)

	got, err := h.await("module.discord.send_request", 1)
	if err != nil {
		return fmt.Errorf("fire-and-forget: %w", err)
	}
	if !bytes.Equal(got[0].Payload, payload) {
		return fmt.Errorf("fire-and-forget: payload was rewritten: got %q, want %q", got[0].Payload, payload)
	}
	if _, err := h.await("module.obsidian.write_request", 1); err != nil {
		return fmt.Errorf("fire-and-forget: second step: %w", err)
	}

	runRec, err := h.awaitRun(workflows.RunDone)
	if err != nil {
		return fmt.Errorf("fire-and-forget: %w", err)
	}
	if runRec.Step != 2 || runRec.StepCount != 2 {
		return fmt.Errorf("fire-and-forget: run reached step %d of %d, want 2 of 2", runRec.Step, runRec.StepCount)
	}

	fmt.Println("fire-forget:  both steps went out on the module request topics; the payload was carried through unchanged")
	return nil
}

// checkConfirmedStepGates is the plan's headline example with a real answer:
// the second step happens only if the first one actually succeeded.
func checkConfirmedStepGates() error {
	for _, tc := range []struct {
		ok        bool
		wantWrite int
		wantRun   workflows.RunStatus
	}{
		{ok: true, wantWrite: 1, wantRun: workflows.RunDone},
		{ok: false, wantWrite: 0, wantRun: workflows.RunFailed},
	} {
		h := newHarness()
		if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
			Name:    "ask the model, then write the answer",
			Trigger: "webhook.*",
			Steps: []workflows.Step{
				{
					ModuleID:           "ai",
					Action:             "completion",
					ResultTopic:        "module.ai.completion_result",
					ResultField:        "ok",
					ResultFailureValue: "false",
					Timeout:            3 * time.Second,
				},
				{ModuleID: "obsidian", Action: "write"},
			},
			Enabled: true,
		}); err != nil {
			h.close()
			return fmt.Errorf("create workflow: %w", err)
		}
		h.fakeModule("module.ai.completion_request", "module.ai.completion_result",
			map[string]any{"ok": tc.ok, "completion": "the answer"})
		if err := h.start(workflows.Config{}); err != nil {
			h.close()
			return err
		}

		h.publish("webhook.github", []byte(`{"prompt":"summarise this"}`))

		runRec, err := h.awaitRun(tc.wantRun)
		if err != nil {
			h.close()
			return fmt.Errorf("confirmed-step (ok=%v): %w", tc.ok, err)
		}
		if got := h.count("module.obsidian.write_request"); got != tc.wantWrite {
			h.close()
			return fmt.Errorf("confirmed-step (ok=%v): %d obsidian requests, want %d", tc.ok, got, tc.wantWrite)
		}
		if tc.wantRun == workflows.RunFailed && runRec.Error == "" {
			h.close()
			return fmt.Errorf("confirmed-step (ok=false): the failed run carries no reason")
		}
		h.close()
	}

	fmt.Println("confirmed:    a step waited for its result; ok:false stopped the chain and ok:true continued it")
	return nil
}

// checkCorrelation is the difference between "a result arrived" and "*the*
// result arrived". Without it, two runs waiting on one module's result topic
// take whichever answer lands first, and a workflow can branch on another
// workflow's outcome.
func checkCorrelation() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Trigger: "webhook.*",
		Steps: []workflows.Step{{
			ModuleID:    "ai",
			Action:      "completion",
			ResultTopic: "module.ai.completion_result",
			Timeout:     600 * time.Millisecond,
		}},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}

	// A module that answers on the right topic with somebody else's event_id.
	h.onRequest("module.ai.completion_request", func(eventbus.Event) {
		h.bus.Publish(ctx(), eventbus.Event{
			ID:        "wrong-answer",
			Topic:     "module.ai.completion_result",
			Source:    "workflowcheck-module",
			Payload:   []byte(`{"ok":true,"event_id":"a-request-that-was-never-made"}`),
			CreatedAt: time.Now().UTC(),
		})
	})
	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	h.publish("webhook.github", []byte(`{}`))

	// The uncorrelated result did not end the wait, so the step times out —
	// which is right: its own answer never came.
	runRec, err := h.awaitRun(workflows.RunFailed)
	if err != nil {
		return fmt.Errorf("correlation: %w", err)
	}
	if runRec.Step != 1 {
		return fmt.Errorf("correlation: run stopped on step %d, want 1", runRec.Step)
	}

	fmt.Println("correlation:  a result for a different request did not end the wait")
	return nil
}

// checkTimeout is the plan's fourth constraint: a module that is stopped or
// unresponsive is a failed step, not a hang.
func checkTimeout() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Trigger: "webhook.*",
		Steps: []workflows.Step{
			// Nothing is subscribed to this module's request topic: as far as
			// the bus is concerned, the module is stopped.
			{ModuleID: "ai", Action: "completion", ResultTopic: "module.ai.completion_result", Timeout: 250 * time.Millisecond},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	start := time.Now()
	h.publish("webhook.github", []byte(`{}`))
	runRec, err := h.awaitRun(workflows.RunFailed)
	if err != nil {
		return fmt.Errorf("timeout: %w", err)
	}
	elapsed := time.Since(start)

	if elapsed > 3*time.Second {
		return fmt.Errorf("timeout: the run took %s to fail against a 250ms step timeout", elapsed)
	}
	if runRec.Step != 1 {
		return fmt.Errorf("timeout: run stopped on step %d, want 1", runRec.Step)
	}
	if got := h.count("module.obsidian.write_request"); got != 0 {
		return fmt.Errorf("timeout: the second step ran %d time(s) after the first timed out", got)
	}

	fmt.Printf("timeout:      a stopped module failed its step in %s and did not hang the run\n",
		elapsed.Round(time.Millisecond))
	return nil
}

func checkBranching() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Trigger: "webhook.*",
		Steps: []workflows.Step{
			{ModuleID: "ai", Action: "completion", ResultTopic: "module.ai.completion_result", Timeout: 200 * time.Millisecond},
			{ModuleID: "obsidian", Action: "write", Condition: workflows.OnSuccess},
			{ModuleID: "discord", Action: "send", Condition: workflows.OnFailure},
			{ModuleID: "telegram", Action: "send", Condition: workflows.Always},
		},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	h.publish("webhook.github", []byte(`{}`)) // step 1 times out

	if _, err := h.await("module.discord.send_request", 1); err != nil {
		return fmt.Errorf("branching: the on_failure step did not run: %w", err)
	}
	if _, err := h.await("module.telegram.send_request", 1); err != nil {
		return fmt.Errorf("branching: the always step did not run: %w", err)
	}
	if got := h.count("module.obsidian.write_request"); got != 0 {
		return fmt.Errorf("branching: the on_success step ran %d time(s) after a failure", got)
	}

	// The run is still failed. An on_failure step that worked means the
	// compensation happened, not that the workflow did what it was asked.
	runRec, err := h.awaitRun(workflows.RunFailed)
	if err != nil {
		return fmt.Errorf("branching: %w", err)
	}
	if runRec.Step != 4 {
		return fmt.Errorf("branching: run's last executed step = %d, want 4", runRec.Step)
	}

	fmt.Println("branching:    on_failure and always ran, on_success was skipped, and the run still reads failed")
	return nil
}

// checkRunProgress is plan N step 5's real requirement: the record says which
// step the run is on *while* it is on it, not after it finishes. A row written
// afterwards is always one step behind the truth at exactly the moment somebody
// reads it after a crash.
func checkRunProgress() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Trigger: "webhook.*",
		Steps: []workflows.Step{
			{ModuleID: "discord", Action: "send"},
			// Wedges here, on step 2 of 3, for long enough to be observed.
			{ModuleID: "ai", Action: "completion", ResultTopic: "module.ai.completion_result", Timeout: 5 * time.Second},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	h.publish("webhook.github", []byte(`{}`))

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := h.store.ListRuns(ctx(), workflows.RunFilter{Status: workflows.RunRunning})
		if err != nil {
			return fmt.Errorf("in-progress: list runs: %w", err)
		}
		if len(runs) == 1 && runs[0].Step == 2 {
			fmt.Println("in-progress:  the run record said \"step 2 of 3\" while it was still on step 2")
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("in-progress: no run reported being on step 2 while it was")
}

// checkRestartAbandons is the other half of step 5, and the documented policy:
// a run interrupted by a restart is closed as failed rather than resumed,
// because the engine cannot know whether the step it was waiting on happened.
func checkRestartAbandons() error {
	h := newHarness()
	defer h.close()

	// A run written straight into the store, exactly as a killed process would
	// have left it.
	stale, err := h.store.CreateRun(ctx(), workflows.Run{
		WorkflowID: "wf-from-a-previous-life",
		Status:     workflows.RunRunning,
		Step:       3,
		StepCount:  5,
	})
	if err != nil {
		return fmt.Errorf("create run: %w", err)
	}

	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	got, err := h.store.GetRun(ctx(), stale.ID)
	if err != nil {
		return fmt.Errorf("restart: get run: %w", err)
	}
	if got.Status != workflows.RunFailed {
		return fmt.Errorf("restart: the interrupted run is %q, want %q", got.Status, workflows.RunFailed)
	}
	if got.Error != workflows.AbandonedReason {
		return fmt.Errorf("restart: the interrupted run says %q, want the abandoned reason", got.Error)
	}
	if got.Step != 3 || got.StepCount != 5 {
		return fmt.Errorf("restart: the run says step %d of %d, want 3 of 5 preserved", got.Step, got.StepCount)
	}

	fmt.Println("restart:      a run left in flight was abandoned as failed on step 3 of 5, not resumed and not forgotten")
	return nil
}

// checkNonBlocking is the plan's second constraint: a stuck or failing workflow
// must not block the event bus or other workflows.
func checkNonBlocking() error {
	h := newHarness()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Name:    "stuck",
		Trigger: "stuck.trigger",
		Steps: []workflows.Step{{
			ModuleID: "ai", Action: "completion",
			ResultTopic: "module.ai.completion_result",
			Timeout:     workflows.MaxStepTimeout, // ten minutes; nothing will answer
		}},
		Enabled: true,
	}); err != nil {
		h.close()
		return fmt.Errorf("create workflow: %w", err)
	}
	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Name:    "healthy",
		Trigger: "healthy.trigger",
		Steps:   []workflows.Step{{ModuleID: "discord", Action: "send"}},
		Enabled: true,
	}); err != nil {
		h.close()
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := h.start(workflows.Config{}); err != nil {
		h.close()
		return err
	}

	h.publish("stuck.trigger", []byte(`{}`))
	time.Sleep(50 * time.Millisecond)

	const floodSize = 5000
	done := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		for i := 0; i < floodSize; i++ {
			h.publish("noise.topic", []byte(`{}`))
		}
		done <- time.Since(start)
	}()

	select {
	case took := <-done:
		if took > 2*time.Second {
			h.close()
			return fmt.Errorf("non-blocking: %d publishes took %s with a run stuck on a step", floodSize, took)
		}
		fmt.Printf("non-blocking: %d publishes took %s with a run wedged inside a step\n",
			floodSize, took.Round(time.Microsecond))
	case <-time.After(5 * time.Second):
		h.close()
		return fmt.Errorf("non-blocking: Publish blocked on the stuck run")
	}

	// And another workflow still runs while the first is wedged.
	h.publish("healthy.trigger", []byte(`{}`))
	if _, err := h.await("module.discord.send_request", 1); err != nil {
		h.close()
		return fmt.Errorf("non-blocking: a second workflow was blocked by the first: %w", err)
	}

	// Close must cancel the stuck run rather than wait out its ten minutes.
	closed := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		h.engine.Close()
		closed <- time.Since(start)
	}()
	select {
	case took := <-closed:
		fmt.Printf("clean-stop:   Close cancelled the stuck run in %s instead of waiting out its %s timeout\n",
			took.Round(time.Millisecond), workflows.MaxStepTimeout)
	case <-time.After(10 * time.Second):
		return fmt.Errorf("clean-stop: Close waited on the stuck run")
	}

	// The cancelled run is recorded as failed, not left claiming to run.
	left, err := h.store.ListRuns(ctx(), workflows.RunFilter{Status: workflows.RunRunning})
	if err != nil {
		return fmt.Errorf("clean-stop: list runs: %w", err)
	}
	if len(left) != 0 {
		return fmt.Errorf("clean-stop: %d run(s) still marked running after Close", len(left))
	}

	h.engine = nil
	h.close()
	return nil
}

// checkNoSelfTrigger is the loop guard. A workflow triggering on "module.*"
// would otherwise match the request events it publishes itself.
func checkNoSelfTrigger() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateWorkflow(ctx(), workflows.Workflow{
		Trigger: "module.*",
		Steps:   []workflows.Step{{ModuleID: "discord", Action: "send"}},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := h.start(workflows.Config{}); err != nil {
		return err
	}

	h.publish("module.telegram.message_received", []byte(`{}`))
	time.Sleep(400 * time.Millisecond)

	if got := h.count("module.discord.send_request"); got != 1 {
		return fmt.Errorf("self-trigger: %d requests published, want exactly 1", got)
	}

	fmt.Println("self-trigger: a \"module.*\" workflow did not re-trigger on the request it published")
	return nil
}

// ------------------------------------------------------------- the scaffolding

// harness is Core's real infrastructure — the same bus and store types main.go
// wires — plus a collector and a stand-in for a module.
//
// The collector subscribes to "*" at construction, before anything is published
// and before the engine exists, and every check filters the recorded events
// afterwards. Subscribing once up front rather than per assertion is what makes
// "no event was produced" a real claim, which is rulescheck's argument and
// matters more here: half these checks assert that a step did *not* run.
type harness struct {
	bus    *eventbus.Bus
	store  *memstore.Store
	engine *workflows.Engine

	sub  eventbus.Subscription
	mu   sync.Mutex
	seen []eventbus.Event
	seq  int

	stubs []eventbus.Subscription
}

// collectorBuffer is larger than the bus's default because one check floods the
// bus on purpose and the collector must not be the thing that loses events; the
// bus's documented drop-past-the-buffer behaviour is not what is under test.
const collectorBuffer = 8192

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

func (h *harness) start(cfg workflows.Config) error {
	cfg.Bus = h.bus
	cfg.Store = h.store
	cfg.Events = h.store
	// The engine's own Warn lines are expected here — most of these checks
	// provoke one deliberately — so they go nowhere rather than into output
	// autotest.sh greps.
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))

	engine, err := workflows.New(cfg)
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
	for _, s := range h.stubs {
		h.bus.Unsubscribe(s)
	}
	h.bus.Unsubscribe(h.sub)
}

// onRequest runs fn for every event on topic, on its own goroutine. It is how
// this harness plays a module.
//
// The subscription is made *before* the engine starts, which is the same
// ordering the engine itself uses when it subscribes to a result topic before
// publishing a request — Bus.Publish delivers to the subscriptions that exist
// when it is called, so anything set up afterwards misses the event.
func (h *harness) onRequest(topic string, fn func(eventbus.Event)) {
	sub := h.bus.Subscribe(topic)
	h.stubs = append(h.stubs, sub)
	go func() {
		for evt := range sub.C() {
			fn(evt)
		}
	}()
}

// fakeModule answers requests on reqTopic with an event on resTopic carrying
// body plus "event_id" set to the request event's id — the correlation
// convention modules/ai/payload.go implements and proto/README.md states.
func (h *harness) fakeModule(reqTopic, resTopic string, body map[string]any) {
	h.onRequest(reqTopic, func(evt eventbus.Event) {
		out := map[string]any{"event_id": evt.ID}
		for k, v := range body {
			out[k] = v
		}
		payload, err := json.Marshal(out)
		if err != nil {
			return
		}
		h.bus.Publish(ctx(), eventbus.Event{
			ID:        "res-" + evt.ID,
			Topic:     resTopic,
			Source:    "workflowcheck-module",
			Payload:   payload,
			CreatedAt: time.Now().UTC(),
		})
	})
}

func (h *harness) publish(topic string, payload []byte) {
	h.mu.Lock()
	h.seq++
	id := fmt.Sprintf("in-%d", h.seq)
	h.mu.Unlock()
	h.bus.Publish(ctx(), eventbus.Event{
		ID: id, Topic: topic, Source: "workflowcheck", Payload: payload, CreatedAt: time.Now().UTC(),
	})
}

// matching returns the recorded events on topic that the *engine* published.
// Events from the harness and from its fake modules are excluded, so every
// count is a count of what the engine did.
func (h *harness) matching(topic string) []eventbus.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []eventbus.Event
	for _, evt := range h.seen {
		if evt.Source == workflows.SourceName && evt.Topic == topic {
			out = append(out, evt)
		}
	}
	return out
}

func (h *harness) count(topic string) int { return len(h.matching(topic)) }

// await waits for at least n engine-published events on topic. Every assertion
// about the engine is an eventual one: it drains its own subscription on its
// own goroutine and executes each run on another, which is precisely why it
// cannot block Publish.
func (h *harness) await(topic string, n int) ([]eventbus.Event, error) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := h.matching(topic); len(got) >= n {
			return got, nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for %d event(s) on %q (saw %d)", n, topic, h.count(topic))
}

func (h *harness) awaitRun(status workflows.RunStatus) (workflows.Run, error) {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := h.store.ListRuns(ctx(), workflows.RunFilter{Status: status})
		if err != nil {
			return workflows.Run{}, fmt.Errorf("list runs: %w", err)
		}
		if len(runs) > 0 {
			return runs[0], nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	all, _ := h.store.ListRuns(ctx(), workflows.RunFilter{})
	return workflows.Run{}, fmt.Errorf("timed out waiting for a %s run; %d run(s) exist: %+v", status, len(all), all)
}

func ctx() context.Context { return context.Background() }
