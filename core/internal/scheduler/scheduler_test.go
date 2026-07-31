package scheduler_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/scheduler"
	"nexuscore/core/internal/store/memstore"
)

// quiet keeps a test's deliberate Warn/Error lines out of the test output —
// several of these provoke them on purpose.
func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// collector subscribes to "*" before anything is scheduled, so "nothing fired"
// is a claim a test can actually make. A subscription created after the fact
// would look identically empty whether the schedule fired or not.
type collector struct {
	bus  *eventbus.Bus
	sub  eventbus.Subscription
	mu   sync.Mutex
	seen []eventbus.Event
}

func newCollector(bus *eventbus.Bus) *collector {
	c := &collector{bus: bus, sub: bus.Subscribe("*")}
	go func() {
		for evt := range c.sub.C() {
			c.mu.Lock()
			c.seen = append(c.seen, evt)
			c.mu.Unlock()
		}
	}()
	return c
}

func (c *collector) close() { c.bus.Unsubscribe(c.sub) }

func (c *collector) matching(pattern string) []eventbus.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []eventbus.Event
	for _, evt := range c.seen {
		if eventbus.Matches(pattern, evt.Topic) {
			out = append(out, evt)
		}
	}
	return out
}

// await waits for at least n events on pattern. Every assertion here is an
// eventual one: a cron entry fires on its own goroutine.
func (c *collector) await(t *testing.T, pattern string, n int) []eventbus.Event {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := c.matching(pattern); len(got) >= n {
			return got
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d event(s) on %q (saw %d)", n, pattern, len(c.matching(pattern)))
	return nil
}

func newTestScheduler(t *testing.T, st scheduler.Store, bus *eventbus.Bus, reload time.Duration) *scheduler.Scheduler {
	t.Helper()
	events, _ := st.(scheduler.EventSaver)
	s, err := scheduler.New(scheduler.Config{
		Bus: bus, Store: st, Events: events, ReloadInterval: reload, Logger: quiet(),
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}
	t.Cleanup(s.Stop)
	return s
}

func TestNewRequiresBusAndStore(t *testing.T) {
	if _, err := scheduler.New(scheduler.Config{Store: memstore.New()}); err == nil {
		t.Fatal("New accepted a nil Bus")
	}
	if _, err := scheduler.New(scheduler.Config{Bus: eventbus.New(0)}); err == nil {
		t.Fatal("New accepted a nil Store")
	}
}

// TestFiresOnSchedule is the whole package in one test: a stored schedule
// becomes a timer, and the timer becomes an event on the bus and a row in the
// store.
func TestFiresOnSchedule(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	created, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "fast", Cron: "@every 1s", Enabled: true})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	s := newTestScheduler(t, st, bus, 0)

	got := c.await(t, "scheduler.fast.fired", 2)
	if got[0].Source != scheduler.SourceName {
		t.Fatalf("source = %q; want %q", got[0].Source, scheduler.SourceName)
	}
	if got[0].ID == "" || got[0].CreatedAt.IsZero() {
		t.Fatalf("fired event is missing an id or a timestamp: %+v", got[0])
	}
	if got[0].ID == got[1].ID {
		t.Fatalf("two firings shared one event id %q", got[0].ID)
	}

	var payload struct {
		Schedule   string `json:"schedule"`
		ScheduleID string `json:"schedule_id"`
		Cron       string `json:"cron"`
		FiredAt    string `json:"fired_at"`
	}
	if err := json.Unmarshal(got[0].Payload, &payload); err != nil {
		t.Fatalf("payload is not JSON: %v (%q)", err, got[0].Payload)
	}
	if payload.Schedule != "fast" || payload.ScheduleID != created.ID || payload.Cron != "@every 1s" {
		t.Fatalf("payload = %+v; want the schedule's name, id and expression", payload)
	}
	if _, err := time.Parse(time.RFC3339Nano, payload.FiredAt); err != nil {
		t.Fatalf("fired_at %q is not RFC3339: %v", payload.FiredAt, err)
	}

	// Published and persisted both, so GET /api/v1/events matches what the SSE
	// stream announced.
	saved, err := st.ListEvents(ctx, 0)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	var found int
	for _, evt := range saved {
		if evt.Topic == "scheduler.fast.fired" {
			found++
		}
	}
	if found == 0 {
		t.Fatal("a fired schedule reached the bus but not the store")
	}

	if stats := s.Stats(); stats.Fired < 2 || stats.Failed != 0 || stats.Schedules != 1 {
		t.Fatalf("Stats = %+v; want at least 2 fired, 0 failed, 1 schedule", stats)
	}
}

// TestDisabledScheduleGetsNoTimer: a disabled schedule stays in the store and
// never fires. Switching one off is not deleting it.
func TestDisabledScheduleGetsNoTimer(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	if _, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "off", Cron: "@every 1s", Enabled: false}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	s := newTestScheduler(t, st, bus, 0)

	// Longer than the interval, so "it did not fire" is a real observation
	// rather than one made before the first tick was due.
	time.Sleep(1500 * time.Millisecond)
	if n := len(c.matching("scheduler.off.fired")); n != 0 {
		t.Fatalf("a disabled schedule fired %d time(s)", n)
	}
	if got := s.Entries(); len(got) != 0 {
		t.Fatalf("a disabled schedule got a timer: %+v", got)
	}
	if stored, _ := st.ListSchedules(ctx); len(stored) != 1 {
		t.Fatal("a disabled schedule disappeared from the store")
	}
}

// TestInvalidStoredScheduleIsSkipped: one unusable row must not take the other
// schedules down with it. memstore validates on write, so this is written
// through a store that does not.
func TestInvalidStoredScheduleIsSkipped(t *testing.T) {
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	st := &laxStore{schedules: []scheduler.Schedule{
		{ID: "bad", Name: "nightly.summary", Cron: "@every 1s", Enabled: true},
		{ID: "worse", Name: "ok-name", Cron: "not a cron expression", Enabled: true},
		{ID: "good", Name: "good", Cron: "@every 1s", Enabled: true},
	}}
	s := newTestScheduler(t, st, bus, 0)

	c.await(t, "scheduler.good.fired", 2)
	if got := s.Entries(); len(got) != 1 || got[0].Name != "good" {
		t.Fatalf("Entries = %+v; want only the valid schedule", got)
	}
}

// TestReloadRestartsOnlyTheAffectedTimer is the plan's step 4. The proof is
// that an untouched schedule keeps its *next firing time* across a reload that
// adds, changes and removes other schedules — rebuilding everything would
// silently push it back by a whole interval.
func TestReloadRestartsOnlyTheAffectedTimer(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	untouched, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "untouched", Cron: "0 7 * * *", Enabled: true})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	changing, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "changing", Cron: "0 8 * * *", Enabled: true})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	doomed, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "doomed", Cron: "0 9 * * *", Enabled: true})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	s := newTestScheduler(t, st, bus, 0)

	before := entriesByName(s)
	if len(before) != 3 {
		t.Fatalf("wanted three running schedules, got %+v", before)
	}

	// Change one, delete one, add one, and touch the untouched schedule's row
	// in a way that must NOT cost it its timer: an update that only moves
	// UpdatedAt.
	changing.Cron = "0 18 * * *"
	if _, err := st.UpdateSchedule(ctx, changing); err != nil {
		t.Fatalf("UpdateSchedule: %v", err)
	}
	if err := st.DeleteSchedule(ctx, doomed.ID); err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if _, err := st.UpdateSchedule(ctx, untouched); err != nil {
		t.Fatalf("UpdateSchedule (no-op): %v", err)
	}
	if _, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "fresh", Cron: "0 10 * * *", Enabled: true}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	after := entriesByName(s)
	if len(after) != 3 {
		t.Fatalf("after reload = %+v; want untouched, changing and fresh", after)
	}
	if _, gone := after["doomed"]; gone {
		t.Fatal("a deleted schedule kept its timer")
	}
	if _, added := after["fresh"]; !added {
		t.Fatal("a schedule created after start did not get a timer")
	}

	// The one that did not change kept its exact next firing time.
	if !after["untouched"].Next.Equal(before["untouched"].Next) {
		t.Fatalf("an unchanged schedule's timer was restarted: next %v -> %v",
			before["untouched"].Next, after["untouched"].Next)
	}
	// The one that did change got a new one.
	if after["changing"].Next.Equal(before["changing"].Next) {
		t.Fatalf("a changed schedule kept its old timer: next stayed %v", before["changing"].Next)
	}
	if after["changing"].Cron != "0 18 * * *" {
		t.Fatalf("a changed schedule is still running the old expression %q", after["changing"].Cron)
	}
}

// TestReloadPicksUpEnableAndDisable: flipping Enabled is how a schedule is
// paused, so it has to reach the running set both ways.
func TestReloadPicksUpEnableAndDisable(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	sc, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "toggled", Cron: "@every 1s", Enabled: true})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	s := newTestScheduler(t, st, bus, 0)
	c.await(t, "scheduler.toggled.fired", 1)

	sc.Enabled = false
	if _, err := st.UpdateSchedule(ctx, sc); err != nil {
		t.Fatalf("UpdateSchedule: %v", err)
	}
	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := s.Entries(); len(got) != 0 {
		t.Fatalf("a disabled schedule kept its timer: %+v", got)
	}

	stopped := len(c.matching("scheduler.toggled.fired"))
	time.Sleep(1500 * time.Millisecond)
	if now := len(c.matching("scheduler.toggled.fired")); now != stopped {
		t.Fatalf("a disabled schedule fired %d more time(s) after reload", now-stopped)
	}

	sc.Enabled = true
	if _, err := st.UpdateSchedule(ctx, sc); err != nil {
		t.Fatalf("UpdateSchedule: %v", err)
	}
	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	c.await(t, "scheduler.toggled.fired", stopped+1)
}

// TestPollReload: the fallback for schedules written straight into the
// database, with nobody in-process to call Reload.
func TestPollReload(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	s := newTestScheduler(t, st, bus, 50*time.Millisecond)
	if got := s.Entries(); len(got) != 0 {
		t.Fatalf("started with %d schedules; want none", len(got))
	}

	if _, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "polled", Cron: "@every 1s", Enabled: true}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	c.await(t, "scheduler.polled.fired", 1) // nobody called Reload
}

// TestFiringSurvivesAStoreFailure is the plan's second constraint: a firing
// that cannot complete must not take the Scheduler down for the others.
func TestFiringSurvivesAStoreFailure(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	for _, name := range []string{"broken", "healthy"} {
		if _, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: name, Cron: "@every 1s", Enabled: true}); err != nil {
			t.Fatalf("CreateSchedule: %v", err)
		}
	}

	s, err := scheduler.New(scheduler.Config{
		Bus:    bus,
		Store:  st,
		Events: failingSaver{fail: "scheduler.broken.fired"},
		Logger: quiet(),
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}
	defer s.Stop()

	// The broken one still reaches the bus — Publish cannot fail — and the
	// healthy one is entirely unaffected.
	c.await(t, "scheduler.broken.fired", 2)
	c.await(t, "scheduler.healthy.fired", 2)

	if stats := s.Stats(); stats.Failed == 0 {
		t.Fatalf("Stats = %+v; want the failed persistence counted", stats)
	}
}

// TestPanicInAFiringIsContained: cron runs each job on its own goroutine, so an
// unrecovered panic would kill the process and every other schedule with it.
func TestPanicInAFiringIsContained(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	for _, name := range []string{"exploding", "healthy"} {
		if _, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: name, Cron: "@every 1s", Enabled: true}); err != nil {
			t.Fatalf("CreateSchedule: %v", err)
		}
	}
	s, err := scheduler.New(scheduler.Config{
		Bus:    bus,
		Store:  st,
		Events: panickingSaver{on: "scheduler.exploding.fired"},
		Logger: quiet(),
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}
	defer s.Stop()

	c.await(t, "scheduler.healthy.fired", 2)
	if stats := s.Stats(); stats.Failed == 0 {
		t.Fatalf("Stats = %+v; want the contained panic counted", stats)
	}
}

// TestStopIsCleanAndIdempotent: no timer survives Stop, and calling it twice is
// not a crash.
func TestStopIsCleanAndIdempotent(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	bus := eventbus.New(256)
	c := newCollector(bus)
	defer c.close()

	if _, err := st.CreateSchedule(ctx, scheduler.Schedule{Name: "stopping", Cron: "@every 1s", Enabled: true}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	s, err := scheduler.New(scheduler.Config{
		Bus: bus, Store: st, Events: st, ReloadInterval: 20 * time.Millisecond, Logger: quiet(),
	})
	if err != nil {
		t.Fatalf("scheduler.New: %v", err)
	}
	c.await(t, "scheduler.stopping.fired", 1)

	s.Stop()
	s.Stop() // idempotent

	if got := s.Entries(); len(got) != 0 {
		t.Fatalf("Entries after Stop = %+v; want none", got)
	}
	before := len(c.matching("scheduler.stopping.fired"))
	time.Sleep(1500 * time.Millisecond)
	if after := len(c.matching("scheduler.stopping.fired")); after != before {
		t.Fatalf("a schedule fired %d time(s) after Stop", after-before)
	}
}

// ------------------------------------------------------------- the scaffolding

func entriesByName(s *scheduler.Scheduler) map[string]scheduler.Entry {
	out := make(map[string]scheduler.Entry)
	for _, e := range s.Entries() {
		out[e.Name] = e
	}
	return out
}

// laxStore persists whatever it is given, so a test can put a row in front of
// the Scheduler that no real store would accept. Reload's own validation is
// what this exercises.
type laxStore struct {
	mu        sync.Mutex
	schedules []scheduler.Schedule
}

func (l *laxStore) CreateSchedule(_ context.Context, s scheduler.Schedule) (scheduler.Schedule, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.schedules = append(l.schedules, s)
	return s, nil
}

func (l *laxStore) ListSchedules(context.Context) ([]scheduler.Schedule, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]scheduler.Schedule(nil), l.schedules...), nil
}

func (l *laxStore) UpdateSchedule(_ context.Context, s scheduler.Schedule) (scheduler.Schedule, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, existing := range l.schedules {
		if existing.ID == s.ID {
			l.schedules[i] = s
			return s, nil
		}
	}
	return scheduler.Schedule{}, scheduler.ErrNotFound
}

func (l *laxStore) DeleteSchedule(_ context.Context, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, existing := range l.schedules {
		if existing.ID == id {
			l.schedules = append(l.schedules[:i], l.schedules[i+1:]...)
			return nil
		}
	}
	return nil
}

type failingSaver struct{ fail string }

func (f failingSaver) SaveEvent(_ context.Context, evt eventbus.Event) error {
	if evt.Topic == f.fail {
		return io.ErrUnexpectedEOF
	}
	return nil
}

type panickingSaver struct{ on string }

func (p panickingSaver) SaveEvent(_ context.Context, evt eventbus.Event) error {
	if evt.Topic == p.on {
		panic("scheduler test: a store that panics")
	}
	return nil
}
