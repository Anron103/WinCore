package workflows

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
)

// SourceName is the Source stamped on every request event the engine
// publishes. It is a fixed string rather than a workflow or run id so that a
// subscriber can say "this came from a workflow" with one comparison; which
// workflow and which run are in the log line and in the run record.
//
// It is also the loop guard. See Engine.dispatch.
const SourceName = "workflows"

// EventSaver is the slice of store.Store this package needs: persisting the
// request events it publishes. Stated as its own one-method interface rather
// than taking a store.Store, so this package does not depend on the
// events/records store at all — store.Store satisfies it as-is, and
// rules.EventSaver is the same shape arrived at independently.
type EventSaver interface {
	SaveEvent(ctx context.Context, evt eventbus.Event) error
}

// DefaultMaxConcurrentRuns bounds how many runs may be in flight at once.
//
// A run holds a goroutine and, for a confirmed step, a bus subscription, for as
// long as its steps take — up to MaxSteps × the step timeouts. A trigger that
// matches a chatty topic would otherwise start one of those per event, and the
// engine would answer a burst by allocating until something fell over. 16 is
// generous for the orchestration this exists for, and small enough that a
// runaway trigger is a log line rather than an outage.
//
// A refused run is dropped and counted, not queued — the rule engine's
// argument, which applies harder here: an orchestration that starts ten minutes
// after its trigger is usually acting on a world that has moved on.
const DefaultMaxConcurrentRuns = 16

// Config configures New.
type Config struct {
	// Bus is the event bus to subscribe to and publish on. Required.
	Bus *eventbus.Bus

	// Store is where workflows and runs live. Required.
	Store Store

	// Events, when non-nil, persists the request events the engine publishes,
	// exactly as the HTTP, gRPC and rule-engine publish paths do. nil means
	// publish-only.
	Events EventSaver

	// ReloadInterval, when > 0, re-reads the workflow set from the Store every
	// interval. 0 (the default) means the set only changes when someone calls
	// Reload — which a CRUD surface does after every write.
	ReloadInterval time.Duration

	// MaxConcurrentRuns overrides DefaultMaxConcurrentRuns. A negative value
	// means unlimited, which has to be asked for explicitly.
	MaxConcurrentRuns int

	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// Engine subscribes to every event on the bus, starts a run for each workflow
// whose trigger matches, and executes that run's steps.
//
// # What it does not do
//
// It has no way to reach a module except by publishing on the topic the module
// already subscribes to. There is no gRPC client here, no module handle, no
// import of core/internal/module — the plan's constraint, and the reason this
// package cannot become a second control path that has to be kept in step with
// the first. A step against a module that is stopped publishes an event nobody
// consumes, and the step's timeout is what turns that into a failure.
//
// # Not blocking anything
//
// dispatch runs on the engine's own subscription goroutine and does not execute
// steps: it starts a run on a *new* goroutine and returns. That is what keeps
// the plan's second constraint — a stuck workflow blocks neither the bus nor
// another workflow — structural rather than a promise. The engine is an
// ordinary subscriber, so Bus.Publish drops for it if it ever fell behind
// rather than waiting on it, exactly as it does for the rule engine and for a
// slow SSE client.
type Engine struct {
	bus    *eventbus.Bus
	store  Store
	events EventSaver
	logger *slog.Logger

	sub eventbus.Subscription

	mu        sync.RWMutex
	workflows []Workflow
	started   uint64
	refused   uint64
	completed uint64
	failed    uint64

	// slots bounds concurrent runs. nil means unlimited.
	slots chan struct{}

	// runCtx is cancelled by Close, so a step waiting on a result stops waiting
	// promptly instead of holding shutdown open for its whole timeout.
	runCtx    context.Context
	cancelRun context.CancelFunc
	inFlight  sync.WaitGroup

	stopOnce sync.Once
	stopPoll chan struct{}
	done     chan struct{}
}

// New builds an Engine, loads the current workflow set, closes out any run left
// in flight by a previous process, subscribes to every topic on the bus, and
// starts evaluating. Call Close to stop it.
//
// It returns an error if the initial load fails, for the rule engine's reason:
// an engine that silently came up with no workflows looks identical to one
// whose workflows all stopped matching.
func New(cfg Config) (*Engine, error) {
	if cfg.Bus == nil {
		return nil, fmt.Errorf("workflows: Config.Bus is required")
	}
	if cfg.Store == nil {
		return nil, fmt.Errorf("workflows: Config.Store is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	maxRuns := cfg.MaxConcurrentRuns
	switch {
	case maxRuns == 0:
		maxRuns = DefaultMaxConcurrentRuns
	case maxRuns < 0:
		maxRuns = 0 // explicitly unlimited
	}

	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		bus:       cfg.Bus,
		store:     cfg.Store,
		events:    cfg.Events,
		logger:    logger,
		runCtx:    ctx,
		cancelRun: cancel,
		stopPoll:  make(chan struct{}),
		done:      make(chan struct{}),
	}
	if maxRuns > 0 {
		e.slots = make(chan struct{}, maxRuns)
	}

	if err := e.Reload(context.Background()); err != nil {
		cancel()
		return nil, err
	}

	// Close out anything the last process left running, before this one
	// publishes anything. Doing it at startup rather than at shutdown is the
	// point: a clean Close already fails its own runs, so what this catches is
	// the case where there was no clean anything — kill -9, an OOM, a host that
	// went away. See AbandonedReason for why they are failed rather than
	// resumed.
	abandoned, err := e.store.AbandonRunningRuns(context.Background(), AbandonedReason)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("workflows: abandoning runs left in flight by a previous process: %w", err)
	}
	if abandoned > 0 {
		logger.Warn("workflows: runs were still in flight when this Core last stopped; they were abandoned, not resumed",
			"runs", abandoned, "reason", AbandonedReason)
	}

	// "*" — the bus's own match-everything pattern, for the rule engine's
	// reason: the workflow set changes at runtime, and a subscription per
	// trigger would multiply delivery of one event by the number of workflows
	// watching it.
	e.sub = cfg.Bus.Subscribe("*")
	go e.run()

	if cfg.ReloadInterval > 0 {
		go e.poll(cfg.ReloadInterval)
	}

	logger.Info("workflows: engine started",
		"workflows", len(e.snapshot()), "abandoned_runs", abandoned,
		"reload_interval", cfg.ReloadInterval, "max_concurrent_runs", maxRuns)
	return e, nil
}

// Reload re-reads the workflow set from the Store and swaps it in atomically. A
// workflows CRUD surface calls it after every write. Safe to call concurrently
// with evaluation; an event in flight is matched against either the old set or
// the new one, never a mixture. A run already executing keeps the definition it
// started with — editing a workflow does not rewrite a run that is half done.
func (e *Engine) Reload(ctx context.Context) error {
	loaded, err := e.store.ListWorkflows(ctx)
	if err != nil {
		return fmt.Errorf("workflows: load workflows: %w", err)
	}

	// Reject a stored workflow that could never run rather than evaluating it
	// on every event forever. Logged, not fatal: one bad row should not take
	// the others out with it, which is rules.Engine.Reload's rule.
	kept := make([]Workflow, 0, len(loaded))
	for _, w := range loaded {
		if err := w.Validate(); err != nil {
			e.logger.Warn("workflows: skipping invalid workflow", "workflow", w.ID, "name", w.Name, "error", err)
			continue
		}
		kept = append(kept, w.Normalize())
	}

	e.mu.Lock()
	e.workflows = kept
	e.mu.Unlock()
	return nil
}

// Close unsubscribes from the bus, stops accepting triggers, and waits for the
// runs already in flight to finish. Safe to call more than once.
//
// It cancels those runs rather than letting them play out: a step waiting on a
// result would otherwise hold shutdown open for its full timeout, and a Core
// that takes MaxStepTimeout to stop is a Core that gets killed instead. A
// cancelled run is written as failed with a reason that says so, which is the
// same outcome — and the same visibility — a crash produces via
// AbandonRunningRuns.
func (e *Engine) Close() {
	e.stopOnce.Do(func() {
		close(e.stopPoll)
		// Unsubscribe closes the subscription channel, which ends run's range.
		e.bus.Unsubscribe(e.sub)
	})
	<-e.done
	e.cancelRun()
	e.inFlight.Wait()
}

// Workflows returns the workflow set currently loaded.
func (e *Engine) Workflows() []Workflow { return e.snapshot() }

// Stats is what the engine has done since it started.
//
// It exists for the reason rules.Budget does: "why did my workflow not run" has
// to have an answer that is not "read the log". Refused is the interesting one —
// it is the only number that says the engine chose not to act.
type Stats struct {
	Started   uint64 `json:"started"`
	Completed uint64 `json:"completed"`
	Failed    uint64 `json:"failed"`
	Refused   uint64 `json:"refused"`
	InFlight  int    `json:"in_flight"`

	// MaxConcurrentRuns is the limit in force; 0 means unlimited.
	MaxConcurrentRuns int `json:"max_concurrent_runs"`
}

// Stats returns the current counters.
func (e *Engine) Stats() Stats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return Stats{
		Started:           e.started,
		Completed:         e.completed,
		Failed:            e.failed,
		Refused:           e.refused,
		InFlight:          len(e.slots),
		MaxConcurrentRuns: cap(e.slots),
	}
}

func (e *Engine) snapshot() []Workflow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Workflow, len(e.workflows))
	copy(out, e.workflows)
	return out
}

func (e *Engine) poll(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-e.stopPoll:
			return
		case <-t.C:
			if err := e.Reload(context.Background()); err != nil {
				e.logger.Warn("workflows: periodic reload failed; keeping the workflows already loaded", "error", err)
			}
		}
	}
}

func (e *Engine) run() {
	defer close(e.done)
	for evt := range e.sub.C() {
		e.dispatch(evt)
	}
}

// dispatch matches one event against every loaded workflow and starts a run for
// each match, on its own goroutine.
//
// The engine ignores its own events, and that one line is the whole loop guard.
// A workflow triggering on "module.*" would otherwise match the request events
// it publishes itself and start a run per step forever; the rule engine needs a
// chain-depth counter for the equivalent problem because a rule's output is
// meant to feed other rules, but a workflow step's output is meant for a
// module, so refusing the self-trigger outright costs nothing real. Chaining
// still works through anything that is not this engine: a workflow may trigger
// on a module's result, on a rule's output, or on a schedule firing, because
// none of those carry this Source.
func (e *Engine) dispatch(evt eventbus.Event) {
	if evt.Source == SourceName {
		return
	}
	for _, w := range e.snapshot() {
		if !w.Enabled {
			continue
		}
		ok, err := w.matches(evt)
		if err != nil {
			e.logger.Warn("workflows: trigger condition could not be evaluated",
				"workflow", w.ID, "name", w.Name, "event", evt.ID, "topic", evt.Topic, "error", err)
			continue
		}
		if !ok {
			continue
		}
		e.start(w, evt)
	}
}

// matches reports whether evt satisfies w's trigger.
//
// It is evaluated by rules.Rule.Match rather than by a second implementation
// here. A workflow trigger *is* a rule condition — the same topic pattern and
// the same optional dotted-path field test — and the Core has exactly one topic
// matcher (eventbus.Matches) for the reason docs/ROADMAP.md part 3 states. The
// same argument covers the payload test: two copies of "what does this field
// equal" would eventually disagree about a number, a null or an absent key, and
// an operator would have to know which component was asking.
func (w Workflow) matches(evt eventbus.Event) (bool, error) {
	return rules.Rule{
		Topic:  w.Trigger,
		Field:  w.TriggerField,
		Equals: w.TriggerEquals,
	}.Match(evt)
}

// start creates the run record and hands execution to a new goroutine.
func (e *Engine) start(w Workflow, trigger eventbus.Event) {
	// Take a slot before writing anything: a run that cannot execute should not
	// leave a row claiming it did.
	if e.slots != nil {
		select {
		case e.slots <- struct{}{}:
		default:
			e.mu.Lock()
			e.refused++
			n := e.refused
			e.mu.Unlock()
			if n == 1 || n%100 == 0 {
				e.logger.Warn("workflows: at the concurrent-run limit; this trigger was dropped, not queued",
					"workflow", w.ID, "name", w.Name, "event", trigger.ID, "topic", trigger.Topic,
					"limit", cap(e.slots), "refused_so_far", n)
			}
			return
		}
	}

	run, err := e.store.CreateRun(e.runCtx, Run{
		WorkflowID:     w.ID,
		TriggerEventID: trigger.ID,
		Status:         RunRunning,
		StepCount:      len(w.Steps),
	})
	if err != nil {
		// Fail closed. A run the store could not record is a run nobody can
		// see, and "a restart does not silently lose a partial workflow" is
		// worth nothing if the engine will happily execute one that was never
		// written down.
		e.release()
		e.logger.Error("workflows: could not record the run, so it was not started",
			"workflow", w.ID, "name", w.Name, "event", trigger.ID, "error", err)
		return
	}

	e.mu.Lock()
	e.started++
	e.mu.Unlock()

	e.inFlight.Add(1)
	go func() {
		defer e.inFlight.Done()
		defer e.release()
		e.execute(w, run, trigger)
	}()
}

func (e *Engine) release() {
	if e.slots != nil {
		<-e.slots
	}
}

// execute walks w's steps for one run.
//
// The run's payload is the triggering event's, unchanged, for every step — the
// rule engine's rule (docs/ROADMAP.md part 3: "a rule action carries the
// payload through unchanged") applied to a sequence. A step that could build
// its own payload needs a templating language, and the moment that exists every
// workflow is a program; see Step's doc comment.
func (e *Engine) execute(w Workflow, run Run, trigger eventbus.Event) {
	var (
		prevOK    = true // the first step's condition is never consulted
		anyFailed bool
		firstErr  string
		lastStep  int
	)

	for i, step := range w.Steps {
		if !shouldRun(step.Condition, prevOK) {
			e.logger.Debug("workflows: step skipped by its condition",
				"workflow", w.ID, "run", run.ID, "step", i+1, "name", step.Name,
				"condition", step.Condition, "previous_succeeded", prevOK)
			// prevOK is deliberately *not* changed by a skip. Skipping is not
			// an outcome: if step 2 was skipped because step 1 failed, step 3's
			// "on_failure" still has a failure to answer. Treating a skip as a
			// success would silently disarm every branch after the first one.
			continue
		}

		lastStep = i + 1

		// Persist which step this run is on before doing it, not after. The
		// whole value of the record is answering "where did it get to" after a
		// crash, and a row updated afterwards is a row that is always one step
		// behind the truth at exactly the moment it is read.
		if _, err := e.store.UpdateRun(e.runCtx, run.ID, RunRunning, lastStep, ""); err != nil {
			e.logger.Warn("workflows: could not record which step the run reached; continuing",
				"workflow", w.ID, "run", run.ID, "step", lastStep, "error", err)
		}

		ok, reason := e.runStep(w, run, step, i, trigger)
		prevOK = ok
		if !ok {
			if !anyFailed {
				firstErr = fmt.Sprintf("step %d (%s): %s", lastStep, stepLabel(step, i), reason)
			}
			anyFailed = true
		}
	}

	e.finish(w, run, lastStep, anyFailed, firstErr)
}

// finish writes the run's terminal status.
//
// A run is done only if every step it executed succeeded. A failure is not
// undone by a later step: an "on_failure" compensating step that works means
// the compensation happened, not that the workflow did what it was asked. So a
// run whose alert-on-failure step succeeded still reads failed, with the
// original reason — which is the whole point of storing the first error rather
// than the last.
func (e *Engine) finish(w Workflow, run Run, lastStep int, anyFailed bool, firstErr string) {
	status, errMsg := RunDone, ""
	if anyFailed {
		status, errMsg = RunFailed, firstErr
	}

	e.mu.Lock()
	if anyFailed {
		e.failed++
	} else {
		e.completed++
	}
	e.mu.Unlock()

	// Written on a context that Close has not cancelled. e.runCtx is cancelled
	// during shutdown precisely so a waiting step stops waiting — but the row
	// saying why it stopped is the thing shutdown exists to leave behind, and
	// writing it on a cancelled context would drop it.
	ctx, cancel := context.WithTimeout(context.Background(), finishWriteTimeout)
	defer cancel()
	if _, err := e.store.UpdateRun(ctx, run.ID, status, lastStep, errMsg); err != nil {
		e.logger.Error("workflows: run finished but its outcome could not be recorded",
			"workflow", w.ID, "run", run.ID, "status", status, "step", lastStep, "error", err)
	}

	if anyFailed {
		e.logger.Warn("workflows: run failed",
			"workflow", w.ID, "name", w.Name, "run", run.ID,
			"stopped_on_step", lastStep, "of", len(w.Steps), "error", firstErr)
		return
	}
	e.logger.Info("workflows: run completed",
		"workflow", w.ID, "name", w.Name, "run", run.ID, "steps", lastStep)
}

// finishWriteTimeout bounds the final status write during shutdown, so a store
// that has itself gone away cannot hold Close open indefinitely.
const finishWriteTimeout = 5 * time.Second

// shouldRun reports whether a step with this condition runs, given whether the
// previous executed step succeeded.
func shouldRun(c Condition, prevOK bool) bool {
	switch c {
	case Always:
		return true
	case OnFailure:
		return !prevOK
	default: // OnSuccess, and the empty value Normalize turns into it
		return prevOK
	}
}

// runStep publishes one step's request and, when the step names a result topic,
// waits for the answer.
//
// Subscribing before publishing is not tidiness — Bus.Publish delivers to the
// subscriptions that exist at the moment it is called, so a subscription made
// afterwards misses a module that answered quickly, and the step then times out
// having actually succeeded. This is the same race docs/ROADMAP.md part 1
// describes for SubscribeEvents, in the one place this package can simply
// avoid it.
func (e *Engine) runStep(w Workflow, run Run, step Step, idx int, trigger eventbus.Event) (ok bool, reason string) {
	req := eventbus.Event{
		ID:        newEventID(),
		Topic:     RequestTopic(step.ModuleID, step.Action),
		Source:    SourceName,
		Payload:   trigger.Payload,
		CreatedAt: time.Now().UTC(),
	}

	var sub eventbus.Subscription
	waiting := step.ResultTopic != ""
	if waiting {
		sub = e.bus.Subscribe(step.ResultTopic)
		defer e.bus.Unsubscribe(sub)
	}

	e.logger.Debug("workflows: dispatching step",
		"workflow", w.ID, "run", run.ID, "step", idx+1, "name", step.Name,
		"topic", req.Topic, "event", req.ID, "result_topic", step.ResultTopic)

	// Publish first, then save — the order every other publish path in the Core
	// uses, so a subscriber never sees an event the store is missing for longer
	// than one write.
	e.bus.Publish(e.runCtx, req)
	if e.events != nil {
		if err := e.events.SaveEvent(e.runCtx, req); err != nil {
			e.logger.Error("workflows: step request published but not persisted",
				"workflow", w.ID, "run", run.ID, "step", idx+1, "event", req.ID, "error", err)
		}
	}

	if !waiting {
		// Fire-and-forget. "Succeeded" here means the request reached the bus —
		// not that the module did anything with it, and not that the module is
		// even running. See the package comment; this is the honest limit of a
		// step against a module that publishes no result.
		return true, ""
	}

	return e.awaitResult(w, run, step, idx, req, sub)
}

// awaitResult blocks until the step's result arrives, the step's timeout
// expires, or the engine is shutting down.
func (e *Engine) awaitResult(w Workflow, run Run, step Step, idx int, req eventbus.Event, sub eventbus.Subscription) (bool, string) {
	timeout := step.Timeout
	if timeout <= 0 {
		timeout = DefaultStepTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case evt, open := <-sub.C():
			if !open {
				// The subscription was closed under us, which only happens if
				// something unsubscribed it — nothing does but this function's
				// own defer. Treated as a failure rather than as a silent
				// success, because the answer never arrived either way.
				return false, "the result subscription closed before a result arrived"
			}
			if !e.correlates(step, req.ID, evt) {
				// Another run's answer, or another caller's. Keep waiting: the
				// timer, not this event, is what ends the step.
				continue
			}
			return e.outcome(w, run, step, idx, evt)

		case <-timer.C:
			// The plan's fourth constraint: a module that is stopped or
			// unresponsive is a failed step, not a hang.
			return false, fmt.Sprintf(
				"no result on %s within %s — the module may be stopped, unresponsive, "+
					"or may not publish a result at all", step.ResultTopic, timeout)

		case <-e.runCtx.Done():
			return false, "the Core is shutting down; this step was not waited out"
		}
	}
}

// correlates reports whether evt is the answer to the request this step
// published.
func (e *Engine) correlates(step Step, requestID string, evt eventbus.Event) bool {
	field := step.CorrelationField
	if field == "" {
		field = DefaultCorrelationField
	}
	if field == CorrelateAny {
		return true
	}
	// rules.Rule.Match with a "*" topic is a payload-only test: this is the one
	// field-equality implementation in the Core, and using it here is what makes
	// "the corresponding result" mean the same thing a rule's condition means.
	ok, err := rules.Rule{Topic: "*", Field: field, Equals: requestID}.Match(evt)
	if err != nil {
		e.logger.Warn("workflows: a result payload could not be read while correlating; ignoring it",
			"result_topic", step.ResultTopic, "correlation_field", field, "event", evt.ID, "error", err)
		return false
	}
	return ok
}

// outcome reads a correlated result event and decides whether the step
// succeeded.
func (e *Engine) outcome(w Workflow, run Run, step Step, idx int, evt eventbus.Event) (bool, string) {
	if step.ResultField == "" {
		// No test: arriving is the answer.
		return true, ""
	}
	failed, err := rules.Rule{
		Topic:  "*",
		Field:  step.ResultField,
		Equals: step.ResultFailureValue,
	}.Match(evt)
	if err != nil {
		// The result arrived but cannot be read. Fail open — see Step's doc
		// comment: a payload this build does not understand is a reason to
		// carry on, not a reason to stop a workflow that was working.
		e.logger.Warn("workflows: result payload could not be evaluated; treating the step as successful",
			"workflow", w.ID, "run", run.ID, "step", idx+1,
			"result_field", step.ResultField, "event", evt.ID, "error", err)
		return true, ""
	}
	if failed {
		return false, fmt.Sprintf("the module reported failure: %s=%s on %s (event %s)",
			step.ResultField, step.ResultFailureValue, step.ResultTopic, evt.ID)
	}
	return true, ""
}

// newEventID matches the id format every other publish path in the Core
// produces (a random 16-byte hex string), because these events sit in the same
// store and the same stream as those. Source says where they came from; the id
// shape should not have to.
func newEventID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("workflows: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
