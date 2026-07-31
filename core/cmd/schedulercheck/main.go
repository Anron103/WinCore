// Command schedulercheck is the end-to-end verification for the scheduler
// (core/internal/scheduler, Plan J). Like rulescheck it stands up Core's real
// infrastructure — the event bus and an in-memory store — in one process, with
// no module and no process boundary, because the scheduler is Core code.
//
// It self-skips nothing and needs nothing installed. What it proves:
//
//   - a stored schedule becomes a timer, and the timer becomes an event on the
//     bus on exactly the topic the convention promises, "scheduler.<name>.fired";
//   - that event is persisted as well as published, so what GET /api/v1/events
//     returns matches what the SSE stream announced — a schedule is precisely
//     the event nobody was watching for when it happened;
//   - the payload names the schedule, its id, its expression and the firing
//     time, and every firing gets a distinct event id;
//   - the topic a schedule fires on is reachable by a rule: the rule engine,
//     given "scheduler.*", turns a fired schedule into a module request, which
//     is the whole composition Plan J exists to enable and the one thing
//     neither package can demonstrate alone;
//   - a disabled schedule is stored, listed and never fires;
//   - Reload restarts **only** the affected timer — a schedule whose row was
//     not meaningfully changed keeps its exact next firing time across a reload
//     that adds, changes and deletes others;
//   - the optional poll picks up a schedule with nobody calling Reload;
//   - one schedule that cannot complete its firing — a store that fails, and a
//     store that panics — does not stop the others, which is the plan's one
//     hard constraint;
//   - a schedule name that would redraw the topic namespace is refused, and an
//     "@every" below the interval floor is refused rather than silently rounded;
//   - and Stop cancels every timer, leaving nothing firing behind it.
//
// It is a proof harness, not part of Core.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/scheduler"
	"nexuscore/core/internal/store/memstore"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: the scheduler fires on time, reaches the bus and the store, reloads one timer at a time, survives a failing firing and stops clean")
}

func run() error {
	for _, step := range []func() error{
		checkFires,
		checkPersisted,
		checkRuleCanAnswerASchedule,
		checkDisabled,
		checkTargetedReload,
		checkPollReload,
		checkFailingFiringIsContained,
		checkValidation,
		checkCleanStop,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// interval is the expression every timing check uses. One second is the
// shortest this package accepts (scheduler.MinInterval) — the cron library
// rounds anything below it up, so asking for less would make the harness slower
// than it looks, not faster.
const interval = "@every 1s"

// ---------------------------------------------------------------- the checks

func checkFires() error {
	h := newHarness()
	defer h.close()

	created, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
		Name: "morning-summary", Cron: interval, Enabled: true,
	})
	if err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	got, err := h.await("scheduler.morning-summary.fired", 2)
	if err != nil {
		return fmt.Errorf("fires: %w", err)
	}
	if got[0].Source != scheduler.SourceName {
		return fmt.Errorf("fires: source = %q, want %q", got[0].Source, scheduler.SourceName)
	}
	if got[0].ID == "" || got[0].ID == got[1].ID {
		return fmt.Errorf("fires: two firings shared an event id (%q, %q)", got[0].ID, got[1].ID)
	}
	if got[0].CreatedAt.IsZero() {
		return fmt.Errorf("fires: fired event has no timestamp")
	}

	var payload struct {
		Schedule   string `json:"schedule"`
		ScheduleID string `json:"schedule_id"`
		Cron       string `json:"cron"`
		FiredAt    string `json:"fired_at"`
	}
	if err := json.Unmarshal(got[0].Payload, &payload); err != nil {
		return fmt.Errorf("fires: payload is not JSON: %w (%q)", err, got[0].Payload)
	}
	if payload.Schedule != "morning-summary" || payload.ScheduleID != created.ID || payload.Cron != interval {
		return fmt.Errorf("fires: payload = %+v, want the schedule's name, id and expression", payload)
	}
	if _, err := time.Parse(time.RFC3339Nano, payload.FiredAt); err != nil {
		return fmt.Errorf("fires: fired_at %q is not RFC3339: %w", payload.FiredAt, err)
	}

	// The topic convention is what makes a schedule addressable. Both the
	// catch-all and the exact topic must match it the way the bus matches.
	for _, pattern := range []string{"*", "scheduler.*", "scheduler.morning-summary.fired"} {
		if !eventbus.Matches(pattern, got[0].Topic) {
			return fmt.Errorf("fires: pattern %q does not match the fired topic %q", pattern, got[0].Topic)
		}
	}

	fmt.Printf("fires:        a stored schedule fired %d× on %q with the name, id and expression in the payload\n",
		len(got), got[0].Topic)
	return nil
}

func checkPersisted() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
		Name: "persisted", Cron: interval, Enabled: true,
	}); err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	got, err := h.await("scheduler.persisted.fired", 1)
	if err != nil {
		return fmt.Errorf("persisted: %w", err)
	}

	saved, err := h.store.ListEvents(ctx(), 0)
	if err != nil {
		return fmt.Errorf("persisted: list events: %w", err)
	}
	var found bool
	for _, evt := range saved {
		if evt.ID == got[0].ID {
			found = true
			if evt.Topic != got[0].Topic || string(evt.Payload) != string(got[0].Payload) {
				return fmt.Errorf("persisted: the stored event differs from the published one: %+v", evt)
			}
		}
	}
	if !found {
		return fmt.Errorf("persisted: event %s reached the bus but not the store", got[0].ID)
	}

	fmt.Println("persisted:    the fired event is in the store as well as on the bus, byte-for-byte")
	return nil
}

// checkRuleCanAnswerASchedule is the composition the plan's Constraints
// describe: the Scheduler publishes and does not call a module, and the rule
// engine is what turns that into an action. Neither package can prove this
// alone, which is why it is here rather than in either one's unit tests.
func checkRuleCanAnswerASchedule() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
		Name: "nightly-digest", Cron: interval, Enabled: true,
	}); err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if _, err := h.store.CreateRule(ctx(), rules.Rule{
		Name:    "nightly digest -> ai",
		Topic:   "scheduler.nightly-digest.fired",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "module.ai.completion_request"},
		Enabled: true,
	}); err != nil {
		return fmt.Errorf("create rule: %w", err)
	}

	engine, err := rules.New(rules.Config{
		Bus: h.bus, Store: h.store, Events: h.store, Logger: quiet(),
	})
	if err != nil {
		return fmt.Errorf("start rule engine: %w", err)
	}
	defer engine.Close()

	if err := h.start(); err != nil {
		return err
	}

	out, err := h.awaitAny("module.ai.completion_request", 1)
	if err != nil {
		return fmt.Errorf("rule-answers-schedule: %w", err)
	}
	if out[0].Source != rules.SourceName {
		return fmt.Errorf("rule-answers-schedule: source = %q, want %q", out[0].Source, rules.SourceName)
	}
	// The rule carries the payload through unchanged, so the module request
	// still says which schedule caused it.
	if !strings.Contains(string(out[0].Payload), `"schedule":"nightly-digest"`) {
		return fmt.Errorf("rule-answers-schedule: the schedule's payload did not reach the module topic: %q", out[0].Payload)
	}

	fmt.Println("rule-answers: a rule on \"scheduler.<name>.fired\" turned a firing into module.ai.completion_request")
	return nil
}

func checkDisabled() error {
	h := newHarness()
	defer h.close()

	if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
		Name: "switched-off", Cron: interval, Enabled: false,
	}); err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	// Longer than the interval, so "it did not fire" is an observation rather
	// than a measurement taken before the first tick was due.
	time.Sleep(1500 * time.Millisecond)
	if n := h.count("scheduler.switched-off.fired"); n != 0 {
		return fmt.Errorf("disabled: a disabled schedule fired %d time(s)", n)
	}
	if got := h.sched.Entries(); len(got) != 0 {
		return fmt.Errorf("disabled: a disabled schedule got a timer: %+v", got)
	}
	stored, err := h.store.ListSchedules(ctx())
	if err != nil || len(stored) != 1 {
		return fmt.Errorf("disabled: a disabled schedule left the store (%d, %v)", len(stored), err)
	}

	fmt.Println("disabled:     a disabled schedule is stored, listed, given no timer and never fires")
	return nil
}

// checkTargetedReload is the plan's step 4. Rebuilding every entry on reload
// would be correct and would also reset every schedule's phase — a daily
// schedule reloaded at 06:59 would wait another day. The proof is that an
// unchanged schedule keeps its exact next firing time.
func checkTargetedReload() error {
	h := newHarness()
	defer h.close()

	untouched, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{Name: "untouched", Cron: "0 7 * * *", Enabled: true})
	if err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	changing, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{Name: "changing", Cron: "0 8 * * *", Enabled: true})
	if err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	doomed, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{Name: "doomed", Cron: "0 9 * * *", Enabled: true})
	if err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}

	before := entriesByName(h.sched)
	if len(before) != 3 {
		return fmt.Errorf("targeted-reload: wanted three running schedules, got %d", len(before))
	}

	changing.Cron = "0 18 * * *"
	if _, err := h.store.UpdateSchedule(ctx(), changing); err != nil {
		return fmt.Errorf("update schedule: %w", err)
	}
	if err := h.store.DeleteSchedule(ctx(), doomed.ID); err != nil {
		return fmt.Errorf("delete schedule: %w", err)
	}
	// An update that changes nothing but UpdatedAt must not cost this schedule
	// its timer.
	if _, err := h.store.UpdateSchedule(ctx(), untouched); err != nil {
		return fmt.Errorf("update schedule (no-op): %w", err)
	}
	if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{Name: "fresh", Cron: "0 10 * * *", Enabled: true}); err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}

	if err := h.sched.Reload(ctx()); err != nil {
		return fmt.Errorf("targeted-reload: reload: %w", err)
	}

	after := entriesByName(h.sched)
	if len(after) != 3 {
		return fmt.Errorf("targeted-reload: after reload %d schedules run, want 3", len(after))
	}
	if _, gone := after["doomed"]; gone {
		return fmt.Errorf("targeted-reload: a deleted schedule kept its timer")
	}
	if _, added := after["fresh"]; !added {
		return fmt.Errorf("targeted-reload: a schedule created after start did not get a timer")
	}
	if !after["untouched"].Next.Equal(before["untouched"].Next) {
		return fmt.Errorf("targeted-reload: an unchanged schedule's timer was restarted: next %v -> %v",
			before["untouched"].Next, after["untouched"].Next)
	}
	if after["changing"].Next.Equal(before["changing"].Next) {
		return fmt.Errorf("targeted-reload: a changed schedule kept its old timer (next stayed %v)", before["changing"].Next)
	}
	if after["changing"].Cron != "0 18 * * *" {
		return fmt.Errorf("targeted-reload: a changed schedule still runs %q", after["changing"].Cron)
	}

	fmt.Printf("reload:       one timer restarted, one removed, one added; the unchanged one kept its next firing (%s)\n",
		after["untouched"].Next.Format(time.RFC3339))
	return nil
}

func checkPollReload() error {
	h := newHarness()
	h.reloadEvery = 100 * time.Millisecond
	defer h.close()

	if err := h.start(); err != nil {
		return err
	}
	if got := h.sched.Entries(); len(got) != 0 {
		return fmt.Errorf("poll: started with %d schedules, want none", len(got))
	}

	if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
		Name: "polled", Cron: interval, Enabled: true,
	}); err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if _, err := h.await("scheduler.polled.fired", 1); err != nil { // nobody called Reload
		return fmt.Errorf("poll: %w", err)
	}

	fmt.Println("poll:         a schedule written straight into the store started firing with nobody calling Reload")
	return nil
}

// checkFailingFiringIsContained is the plan's other constraint. Two ways a
// firing can go wrong short of the process dying — a store that returns an
// error and a store that panics — and in both the other schedules must carry
// on. cron runs each job on its own goroutine, so an unrecovered panic here
// would take the whole Core with it.
func checkFailingFiringIsContained() error {
	for _, tc := range []struct {
		label  string
		events scheduler.EventSaver
	}{
		{"a store write that fails", failingSaver{on: "scheduler.broken.fired"}},
		{"a store write that panics", panickingSaver{on: "scheduler.broken.fired"}},
	} {
		h := newHarness()
		h.events = tc.events

		for _, name := range []string{"broken", "healthy"} {
			if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
				Name: name, Cron: interval, Enabled: true,
			}); err != nil {
				h.close()
				return fmt.Errorf("create schedule: %w", err)
			}
		}
		if err := h.start(); err != nil {
			h.close()
			return err
		}

		// The failing schedule still reaches the bus — Publish cannot fail —
		// and the healthy one is entirely unaffected.
		if _, err := h.await("scheduler.broken.fired", 2); err != nil {
			h.close()
			return fmt.Errorf("contained (%s): the failing schedule stopped firing: %w", tc.label, err)
		}
		if _, err := h.await("scheduler.healthy.fired", 2); err != nil {
			h.close()
			return fmt.Errorf("contained (%s): the other schedule stopped firing: %w", tc.label, err)
		}
		if stats := h.sched.Stats(); stats.Failed == 0 {
			h.close()
			return fmt.Errorf("contained (%s): the failure was not counted: %+v", tc.label, stats)
		}
		h.close()
	}

	fmt.Println("contained:    a firing that fails and a firing that panics each leave the other schedules running")
	return nil
}

// checkValidation covers the two refusals that are not obvious: a name that
// would redraw the topic namespace, and an interval the cron library would
// silently round up.
func checkValidation() error {
	h := newHarness()
	defer h.close()

	for _, bad := range []scheduler.Schedule{
		{Name: "", Cron: "@daily", Enabled: true},
		{Name: "nightly.summary", Cron: "@daily", Enabled: true}, // a dot redraws the topic
		{Name: "night*", Cron: "@daily", Enabled: true},          // a wildcard makes it a pattern
		{Name: "nightly", Cron: "", Enabled: true},               //
		{Name: "nightly", Cron: "every morning", Enabled: true},  // not a cron expression
		{Name: "nightly", Cron: "61 * * * *", Enabled: true},     // out of range
		{Name: "nightly", Cron: "@every 100ms", Enabled: true},   // below the interval floor
		{Name: "nightly", Cron: "0 0 7 * * *", Enabled: true},    // six fields is not seconds
	} {
		if _, err := h.store.CreateSchedule(ctx(), bad); err == nil {
			return fmt.Errorf("validation: the store accepted %+v", bad)
		}
	}

	good := scheduler.Schedule{Name: "nightly-summary", Cron: "0 7 * * *", Enabled: true}
	if _, err := h.store.CreateSchedule(ctx(), good); err != nil {
		return fmt.Errorf("validation: the store refused a valid schedule: %w", err)
	}

	fmt.Println("validation:   a name that would redraw the topic namespace, and an interval below the floor, are both refused on write")
	return nil
}

func checkCleanStop() error {
	h := newHarness()
	h.reloadEvery = 100 * time.Millisecond // so Stop has a poll goroutine to end too
	defer h.close()

	if _, err := h.store.CreateSchedule(ctx(), scheduler.Schedule{
		Name: "stopping", Cron: interval, Enabled: true,
	}); err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	if err := h.start(); err != nil {
		return err
	}
	if _, err := h.await("scheduler.stopping.fired", 1); err != nil {
		return fmt.Errorf("clean-stop: %w", err)
	}

	h.sched.Stop()
	h.sched.Stop() // idempotent

	if got := h.sched.Entries(); len(got) != 0 {
		return fmt.Errorf("clean-stop: %d timer(s) survived Stop", len(got))
	}
	before := h.count("scheduler.stopping.fired")
	time.Sleep(1500 * time.Millisecond)
	if after := h.count("scheduler.stopping.fired"); after != before {
		return fmt.Errorf("clean-stop: a schedule fired %d time(s) after Stop", after-before)
	}

	fmt.Println("clean-stop:   Stop cancelled every timer and the poll; nothing fired after it")
	return nil
}

// ------------------------------------------------------------- the scaffolding

// harness is Core's real infrastructure — the same bus and store types main.go
// wires — plus one collector.
//
// The collector subscribes to "*" at construction, before the Scheduler exists
// and before anything can have fired, and every check filters the recorded
// events by pattern afterwards. Subscribing once up front rather than per
// assertion is what makes "nothing fired" a real claim: a subscription created
// after the fact would report the same emptiness either way.
type harness struct {
	bus   *eventbus.Bus
	store *memstore.Store
	sched *scheduler.Scheduler

	events      scheduler.EventSaver
	reloadEvery time.Duration

	sub  eventbus.Subscription
	mu   sync.Mutex
	seen []eventbus.Event
}

// collectorBuffer is the per-subscriber buffer the harness's bus hands out.
// Generous, because the bus's documented drop-past-the-buffer behaviour is not
// what this harness is testing and the collector should never be the thing
// that loses an event.
const collectorBuffer = 4096

func newHarness() *harness {
	h := &harness{bus: eventbus.New(collectorBuffer), store: memstore.New()}
	h.events = h.store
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

func (h *harness) start() error {
	sched, err := scheduler.New(scheduler.Config{
		Bus:            h.bus,
		Store:          h.store,
		Events:         h.events,
		ReloadInterval: h.reloadEvery,
		// The Scheduler's own Warn/Error lines are expected here — several
		// checks provoke them deliberately — so they go nowhere rather than
		// into output autotest.sh greps.
		Logger: quiet(),
	})
	if err != nil {
		return fmt.Errorf("start scheduler: %w", err)
	}
	h.sched = sched
	return nil
}

func (h *harness) close() {
	if h.sched != nil {
		h.sched.Stop()
	}
	h.bus.Unsubscribe(h.sub)
}

// matching returns the recorded events the Scheduler published whose topic
// matches pattern, using the bus's own matcher so "scheduler.*" here means what
// it means everywhere else.
func (h *harness) matching(pattern string) []eventbus.Event {
	return h.filter(pattern, scheduler.SourceName)
}

// awaitAny is matching without the source filter, for the one check that asks
// what a *rule* produced from a schedule.
func (h *harness) filter(pattern, source string) []eventbus.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []eventbus.Event
	for _, evt := range h.seen {
		if source != "" && evt.Source != source {
			continue
		}
		if eventbus.Matches(pattern, evt.Topic) {
			out = append(out, evt)
		}
	}
	return out
}

func (h *harness) count(pattern string) int { return len(h.matching(pattern)) }

// await waits for at least n scheduler-published events on pattern. Every
// assertion here is an eventual one: a cron entry fires on its own goroutine.
func (h *harness) await(pattern string, n int) ([]eventbus.Event, error) {
	return h.awaitFiltered(pattern, scheduler.SourceName, n)
}

func (h *harness) awaitAny(pattern string, n int) ([]eventbus.Event, error) {
	return h.awaitFiltered(pattern, "", n)
}

func (h *harness) awaitFiltered(pattern, source string, n int) ([]eventbus.Event, error) {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := h.filter(pattern, source); len(got) >= n {
			return got, nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for %d event(s) on %q (saw %d)",
		n, pattern, len(h.filter(pattern, source)))
}

func entriesByName(s *scheduler.Scheduler) map[string]scheduler.Entry {
	out := make(map[string]scheduler.Entry)
	for _, e := range s.Entries() {
		out[e.Name] = e
	}
	return out
}

type failingSaver struct{ on string }

func (f failingSaver) SaveEvent(_ context.Context, evt eventbus.Event) error {
	if evt.Topic == f.on {
		return io.ErrUnexpectedEOF
	}
	return nil
}

type panickingSaver struct{ on string }

func (p panickingSaver) SaveEvent(_ context.Context, evt eventbus.Event) error {
	if evt.Topic == p.on {
		panic("schedulercheck: a store that panics")
	}
	return nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func ctx() context.Context { return context.Background() }
