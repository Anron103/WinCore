// Package memstore is an in-memory store.Store implementation.
// Everything it holds is lost on restart — that trade-off is intentional
// and enforced at the config layer (main.go refuses to start with
// NEXUSCORE_DATABASE_URL set, specifically so nobody mistakes this for
// persistence). It exists so the Core is runnable before pgstore is
// wired in.
package memstore

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/scheduler"
	"nexuscore/core/internal/store"
	// Aliased because this file also uses the standard library's sync. The
	// Core's package is the one that needs qualifying, since the standard
	// one is what a reader expects an unqualified "sync." to mean.
	coresync "nexuscore/core/internal/sync"
	"nexuscore/core/internal/tasks"
	"nexuscore/core/internal/workflows"
)

// Store is a goroutine-safe, in-memory implementation of store.Store — and, in
// rules.go, of rules.Store, in schedules.go, of scheduler.Store, in tasks.go,
// of tasks.Store, and in workflows.go, of workflows.Store. Those are five
// interfaces on one type on purpose: the interfaces stay one-per-concern (so a
// future backend can implement any of them alone) while an operator still
// configures exactly one place for data to live.
type Store struct {
	mu          sync.RWMutex
	events      []eventbus.Event
	records     []store.Record
	rules       []rules.Rule
	schedules   []scheduler.Schedule
	tasks       []tasks.Task
	workflows   []workflows.Workflow
	runs        []workflows.Run
	seq         uint64
	ruleSeq     uint64
	scheduleSeq uint64
	taskSeq     uint64
	workflowSeq uint64
	runSeq      uint64
	maxEvents   int
	evicted     uint64
}

// DefaultMaxEvents is how many events New keeps before the oldest start
// falling off the back.
//
// There used to be no cap at all, which made a long-running Core with a chatty
// module a slow memory leak by design — and made ListEvents, which copies and
// sorts the whole history on every call, slower the longer the process lived.
// Neither is acceptable just because "memstore is for development": a
// development Core is exactly the one left running for a week. 10,000 events
// is far more than the dashboard or any `?limit=` asks for, and bounded.
// docs/KNOWN_BUGS.md KB-5.
const DefaultMaxEvents = 10_000

// New returns an empty Store holding at most DefaultMaxEvents events.
func New() *Store { return NewWithMaxEvents(DefaultMaxEvents) }

// NewWithMaxEvents returns an empty Store holding at most maxEvents events;
// maxEvents <= 0 means unbounded, which is what every caller got before the
// cap existed and is still occasionally what a test wants.
func NewWithMaxEvents(maxEvents int) *Store {
	return &Store{maxEvents: maxEvents}
}

// SaveEvent appends evt, evicting the oldest events once the cap is reached.
//
// Eviction is by insertion order, not by CreatedAt: insertion order is what
// actually bounds memory, and the two only differ for an event saved out of
// order, which nothing does. ListEvents still sorts by CreatedAt, so what a
// caller sees is unchanged apart from the oldest history no longer being
// there.
func (s *Store) SaveEvent(_ context.Context, evt eventbus.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, evt)
	if s.maxEvents > 0 && len(s.events) > s.maxEvents {
		drop := len(s.events) - s.maxEvents
		// Re-slice into a fresh backing array rather than reslicing in place,
		// so the evicted events are actually collectable instead of being
		// kept alive by the slice header.
		kept := make([]eventbus.Event, s.maxEvents)
		copy(kept, s.events[drop:])
		s.events = kept
		s.evicted += uint64(drop)
	}
	return nil
}

// Evicted reports how many events have been dropped off the back of the
// history to stay within the cap. Zero means nothing has been lost.
func (s *Store) Evicted() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.evicted
}

// ListEvents returns up to limit events, newest (by CreatedAt) first.
func (s *Store) ListEvents(_ context.Context, limit int) ([]eventbus.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]eventbus.Event, len(s.events))
	copy(out, s.events)
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		// The id breaks the tie, descending, which is what pgstore's
		// ", id DESC" does — so the two backends answer the same question the
		// same way. sort.Slice is documented as not stable and CreatedAt alone
		// is not unique: tasks.go says why a burst shares one timestamp to the
		// last digit, and under that a "newest first" page returned the
		// *oldest* N, in insertion order, labelled newest.
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SaveRecord assigns an id and timestamps if unset, appends the record, and
// returns it as stored.
//
// An empty SyncScope becomes sync.DefaultScope here rather than being left
// blank, so that a record read back from memstore and one read back from
// pgstore carry the same value — pgstore gets the default from the column's
// DEFAULT, and a Core that reported a scope of "" on one backend and
// "module-match" on the other would make the two stores disagree about a row
// they both hold. memstore never replicates anything; it agrees about the
// vocabulary anyway, which is the whole reason the two backends are
// interchangeable.
func (s *Store) SaveRecord(_ context.Context, rec store.Record) (store.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("rec-%d", s.seq)
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	if rec.SyncScope == "" {
		rec.SyncScope = string(coresync.DefaultScope)
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = rec.CreatedAt
	}
	s.records = append(s.records, rec)
	return rec, nil
}

// ListRecords returns up to limit records for moduleID (optionally filtered by
// recordType), newest (by CreatedAt) first.
func (s *Store) ListRecords(_ context.Context, moduleID, recordType string, limit int) ([]store.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]store.Record, 0, len(s.records))
	for _, r := range s.records {
		if r.ModuleID != moduleID {
			continue
		}
		if recordType != "" && r.RecordType != recordType {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID // the event listing's tiebreak, for its reason
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
