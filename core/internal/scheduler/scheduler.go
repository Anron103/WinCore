// Package scheduler is NexusCore's time-based trigger: the piece that puts an
// event on the bus because a clock said so, with no inbound event to react to.
//
// Everything else in the Core is downstream of something arriving — a webhook,
// a module's observation, a rule matching one of those. A schedule is the one
// source that starts on its own, which is what makes "publish a summary every
// morning at seven" expressible at all.
//
// It is Core code rather than a module for the same reason the rule engine is:
// a module may publish only into its own "module.<its id>." namespace (see
// grpcmodule's coreservice), so no module could own a topic other components
// are meant to react to. It is deliberately *less* capable than the rule
// engine, though — a schedule has no action. Its entire effect is one event on
// one topic, and what happens next is a rule's business (core/internal/rules)
// or a module's own subscription. The Scheduler never calls into a module, and
// nothing in this package imports one.
//
// Cron, not a fixed-interval ticker: see this package's README.md for that
// decision and what it costs.
package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"nexuscore/core/internal/eventbus"
)

// SourceName is the Source stamped on every event the Scheduler publishes, so
// a subscriber can say "a clock caused this" with one comparison. Which
// schedule is in the payload and in the topic.
const SourceName = "scheduler"

// EventSaver is the slice of store.Store this package needs: persisting the
// events it publishes. It is stated as its own one-method interface rather
// than taking a store.Store so that the Scheduler does not depend on the
// events/records store at all — store.Store satisfies it as-is, and
// rules.EventSaver is the same shape arrived at independently.
//
// It matters that the Scheduler saves: store.Store documents that SaveEvent is
// called right after Publish "so what GET /api/v1/events returns matches what
// the SSE stream announced". A fired schedule that reached the stream but not
// the history would quietly break that, and a schedule is precisely the event
// nobody was watching for when it happened.
type EventSaver interface {
	SaveEvent(ctx context.Context, evt eventbus.Event) error
}

// Config configures New.
type Config struct {
	// Bus is the event bus to publish on. Required.
	Bus *eventbus.Bus

	// Store is where schedules are loaded from. Required.
	Store Store

	// Events, when non-nil, persists the events the Scheduler publishes,
	// exactly as the HTTP, gRPC and rule-engine publish paths do. nil means
	// publish-only.
	Events EventSaver

	// Location is the time zone every cron expression is evaluated in. nil
	// means time.Local, because an operator who writes "0 7 * * *" means their
	// own seven o'clock; a deployment that wants otherwise says so, and a
	// single schedule that wants otherwise can carry "CRON_TZ=…" inline.
	Location *time.Location

	// ReloadInterval, when > 0, re-reads the schedule set from the Store every
	// interval. 0 (the default) means the set only changes when someone calls
	// Reload.
	ReloadInterval time.Duration

	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// Scheduler runs one cron entry per enabled schedule and publishes a synthetic
// event when one fires.
//
// Reload policy is the rule engine's, deliberately: an explicit Reload plus an
// optional poll. What differs is what Reload *does*. Rebuilding every entry
// would be correct and would also reset every schedule's phase — a daily
// schedule reloaded at 06:59 would wait another 24 hours — so Reload diffs the
// stored set against the running one and touches only the entries that
// actually changed. An untouched schedule keeps its timer, and with it its next
// firing time.
type Scheduler struct {
	bus    *eventbus.Bus
	store  Store
	events EventSaver
	logger *slog.Logger
	loc    *time.Location

	cron *cron.Cron

	mu      sync.Mutex
	entries map[string]*entry // schedule id -> the cron entry running it
	fired   uint64
	failed  uint64

	stopPoll chan struct{}
	pollDone chan struct{}
	stopOnce sync.Once
	stopped  chan struct{}
}

// entry is one running schedule: the cron entry id needed to remove it, the
// schedule it came from, and the fingerprint Reload compares to decide whether
// this timer may be left alone.
type entry struct {
	cronID      cron.EntryID
	schedule    Schedule
	fingerprint string
}

// fingerprint is everything about a schedule that changes what its timer does.
// The timestamps and the id are deliberately not in it: an UpdateSchedule that
// only bumps updated_at must not cost the schedule its phase.
func fingerprint(s Schedule) string {
	return s.Name + "\x00" + s.Cron
}

// New builds a Scheduler, loads the current schedule set, starts one cron
// entry per enabled schedule, and begins firing. Call Stop to shut it down.
//
// It returns an error if the initial load fails: a Scheduler that silently came
// up with nothing scheduled looks identical to one whose schedules are all
// disabled, and the difference matters at three in the morning.
func New(cfg Config) (*Scheduler, error) {
	if cfg.Bus == nil {
		return nil, fmt.Errorf("scheduler: Config.Bus is required")
	}
	if cfg.Store == nil {
		return nil, fmt.Errorf("scheduler: Config.Store is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	loc := cfg.Location
	if loc == nil {
		loc = time.Local
	}

	s := &Scheduler{
		bus:      cfg.Bus,
		store:    cfg.Store,
		events:   cfg.Events,
		logger:   logger,
		loc:      loc,
		cron:     cron.New(cron.WithLocation(loc), cron.WithParser(specParser)),
		entries:  make(map[string]*entry),
		stopPoll: make(chan struct{}),
		stopped:  make(chan struct{}),
	}

	if err := s.Reload(context.Background()); err != nil {
		return nil, err
	}
	s.cron.Start()

	if cfg.ReloadInterval > 0 {
		s.pollDone = make(chan struct{})
		go s.poll(cfg.ReloadInterval)
	}

	s.logger.Info("scheduler: started",
		"schedules", len(s.Entries()), "location", loc.String(),
		"reload_interval", cfg.ReloadInterval)
	return s, nil
}

// Reload re-reads the schedule set from the Store and applies the difference.
// A schedules CRUD surface should call it after every write. It is safe to call
// while schedules are firing.
//
// Only the entries that changed are restarted — added, removed, or rebuilt
// because their name or expression moved. Everything else keeps the timer it
// already had, which is the difference between "reload picked up your new
// schedule" and "reload silently postponed every other schedule by up to a
// day".
func (s *Scheduler) Reload(ctx context.Context) error {
	loaded, err := s.store.ListSchedules(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: load schedules: %w", err)
	}

	// A stored schedule that cannot fire is logged and skipped rather than
	// being fatal: one bad row should not take the other schedules out with it.
	want := make(map[string]Schedule, len(loaded))
	for _, sc := range loaded {
		if err := sc.Validate(); err != nil {
			s.logger.Warn("scheduler: skipping invalid schedule",
				"schedule", sc.ID, "name", sc.Name, "error", err)
			continue
		}
		if !sc.Enabled {
			continue
		}
		want[sc.ID] = sc
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var added, removed, restarted int
	rebuilt := make(map[string]bool)

	// Pass one: drop what is gone, and drop what changed so pass two can
	// rebuild it. A schedule present and unchanged is deleted from want here,
	// which is what leaves its timer untouched.
	for id, running := range s.entries {
		sc, still := want[id]
		if still && running.fingerprint == fingerprint(sc) {
			delete(want, id)
			continue
		}
		s.cron.Remove(running.cronID)
		delete(s.entries, id)
		if still {
			rebuilt[id] = true
			restarted++
		} else {
			removed++
			s.logger.Info("scheduler: schedule stopped",
				"schedule", id, "name", running.schedule.Name)
		}
	}

	// Pass two: everything left in want is new, or was just dropped because it
	// changed.
	for id, sc := range want {
		cronID, err := s.cron.AddFunc(sc.Cron, s.jobFor(sc))
		if err != nil {
			// Validate already parsed this expression with the same parser, so
			// reaching here means the two disagreed. Log it and carry on with
			// the rest rather than failing the whole reload.
			s.logger.Error("scheduler: could not schedule a validated expression; skipping it",
				"schedule", id, "name", sc.Name, "cron", sc.Cron, "error", err)
			if rebuilt[id] {
				restarted--
			}
			continue
		}
		s.entries[id] = &entry{cronID: cronID, schedule: sc, fingerprint: fingerprint(sc)}
		if !rebuilt[id] {
			added++
			s.logger.Info("scheduler: schedule started",
				"schedule", id, "name", sc.Name, "cron", sc.Cron, "topic", sc.Topic())
		}
	}

	s.logger.Debug("scheduler: reloaded",
		"running", len(s.entries), "added", added, "removed", removed, "restarted", restarted)
	return nil
}

// jobFor returns the function cron runs when sc fires. It closes over the
// schedule as it was at load time, which is exactly right: a schedule whose
// name changed had its entry rebuilt, so a running entry always carries the
// version that produced it.
func (s *Scheduler) jobFor(sc Schedule) func() { return func() { s.fire(sc) } }

// fire publishes one schedule's event.
//
// Nothing that happens in here may take the Scheduler down. cron runs each job
// on its own goroutine, so a panic here would otherwise kill the process and
// with it every other schedule — which is the plan's constraint stated as a
// crash rather than as an error return. The recover is the containment; the
// counters and the log line are how it stops being invisible.
func (s *Scheduler) fire(sc Schedule) {
	defer func() {
		if r := recover(); r != nil {
			s.count(false)
			s.logger.Error("scheduler: a schedule panicked while firing; the other schedules are unaffected",
				"schedule", sc.ID, "name", sc.Name, "topic", sc.Topic(), "panic", r)
		}
	}()

	now := time.Now().UTC()
	evt := eventbus.Event{
		ID:        newEventID(),
		Topic:     sc.Topic(),
		Source:    SourceName,
		Payload:   firedPayload(sc, now),
		CreatedAt: now,
	}

	// Publish first, then save — the same order the HTTP API, the rule engine
	// and CoreService.PublishEvent use, so a subscriber never sees an event the
	// store is missing for longer than one write.
	//
	// Bus.Publish neither blocks nor returns an error: a subscriber that has
	// fallen behind loses this event and nobody else does (see eventbus). So
	// "failed to publish" is not a case that exists here, and the failure this
	// has to survive is the one below it — a store that is unreachable.
	s.bus.Publish(context.Background(), evt)
	s.count(true)

	if s.events != nil {
		if err := s.events.SaveEvent(context.Background(), evt); err != nil {
			s.count(false)
			s.logger.Error("scheduler: fired and published but failed to persist; the event still reached the bus",
				"schedule", sc.ID, "name", sc.Name, "event", evt.ID, "topic", evt.Topic, "error", err)
			return
		}
	}

	s.logger.Debug("scheduler: schedule fired",
		"schedule", sc.ID, "name", sc.Name, "topic", evt.Topic, "event", evt.ID)
}

// firedPayload is the body of a fired event: which schedule, and when.
//
// It is small on purpose. A schedule carries no user payload — a trigger that
// could also supply arbitrary content is two features, and the second one
// belongs to whatever reacts to the event. What is here is what a rule cannot
// reconstruct from the topic alone: the id, and the firing time as the
// Scheduler saw it.
func firedPayload(sc Schedule, at time.Time) []byte {
	body, err := json.Marshal(struct {
		Schedule   string `json:"schedule"`
		ScheduleID string `json:"schedule_id"`
		Cron       string `json:"cron"`
		FiredAt    string `json:"fired_at"`
	}{
		Schedule:   sc.Name,
		ScheduleID: sc.ID,
		Cron:       sc.Cron,
		FiredAt:    at.Format(time.RFC3339Nano),
	})
	if err != nil {
		// Four strings cannot fail to marshal. If they ever do, an empty
		// payload is still a valid event and the topic still says what fired.
		return nil
	}
	return body
}

// Stop cancels every running timer and stops the Scheduler. Safe to call more
// than once; it returns once the cron goroutine, the optional poll goroutine
// and any schedule still mid-fire have all finished, so nothing is in flight
// when it returns.
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopPoll)
		if s.pollDone != nil {
			<-s.pollDone
		}
		// cron.Stop stops the run loop and returns a context that completes
		// when every job already running has returned — which is what makes
		// "no goroutine leak" true rather than merely likely.
		<-s.cron.Stop().Done()

		s.mu.Lock()
		s.entries = make(map[string]*entry)
		s.mu.Unlock()

		close(s.stopped)
	})
	<-s.stopped
}

// Stats reports what the Scheduler has done: how many times a schedule fired,
// and how many firings failed to complete (a store write that did not land, or
// a panic that was contained). A failed firing still reached the bus unless the
// log says otherwise.
type Stats struct {
	Schedules int    `json:"schedules"`
	Fired     uint64 `json:"fired"`
	Failed    uint64 `json:"failed"`
}

// Stats returns the current counters.
func (s *Scheduler) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{Schedules: len(s.entries), Fired: s.fired, Failed: s.failed}
}

func (s *Scheduler) count(ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		s.fired++
		return
	}
	s.failed++
}

// Entry is one running schedule as the Scheduler sees it, including when it
// will next fire. Next is the answer to "is this thing actually going to run,
// and when" — a question that otherwise needs a cron expression parsed by hand.
type Entry struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Cron  string    `json:"cron"`
	Topic string    `json:"topic"`
	Next  time.Time `json:"next"`
	Prev  time.Time `json:"prev,omitempty"`
}

// Entries returns every running schedule, by name. Disabled schedules are not
// here — they have no timer; the Store is what lists those.
func (s *Scheduler) Entries() []Entry {
	s.mu.Lock()
	running := make(map[cron.EntryID]Schedule, len(s.entries))
	for _, e := range s.entries {
		running[e.cronID] = e.schedule
	}
	s.mu.Unlock()

	out := make([]Entry, 0, len(running))
	for _, ce := range s.cron.Entries() {
		sc, ok := running[ce.ID]
		if !ok {
			continue
		}
		out = append(out, Entry{
			ID:    sc.ID,
			Name:  sc.Name,
			Cron:  sc.Cron,
			Topic: sc.Topic(),
			Next:  ce.Next,
			Prev:  ce.Prev,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Scheduler) poll(every time.Duration) {
	defer close(s.pollDone)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-s.stopPoll:
			return
		case <-t.C:
			if err := s.Reload(context.Background()); err != nil {
				s.logger.Warn("scheduler: periodic reload failed; keeping the schedules already running",
					"error", err)
			}
		}
	}
}

// newEventID matches the id format the HTTP API's and the rule engine's publish
// paths produce (a random 16-byte hex string), because these events sit in the
// same store and the same stream as those and there is no reason to be able to
// tell them apart by id shape — Source says where they came from.
func newEventID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("scheduler: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
