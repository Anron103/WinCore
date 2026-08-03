package memstore

import (
	"context"
	"fmt"
	"sort"
	"time"

	"nexuscore/core/internal/scheduler"
)

var _ scheduler.Store = (*Store)(nil) // compile-time check: Store satisfies the Scheduler's own store

// Schedules live in the same Store as events, records and rules, and are lost
// on restart with everything else. As with rules that is a sharper trade-off
// than it is for events — a schedule is configuration rather than history, and
// a Core that forgets its nightly summary on every deploy has forgotten the
// point of having one. It is still the memstore bargain rather than a
// scheduler-specific one: an operator who wants schedules to survive a restart
// wants pgstore, which is what NEXUSCORE_DATABASE_URL selects.

// CreateSchedule validates s, assigns an id and timestamps, and stores it.
func (s *Store) CreateSchedule(_ context.Context, sc scheduler.Schedule) (scheduler.Schedule, error) {
	if err := sc.Validate(); err != nil {
		return scheduler.Schedule{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.scheduleSeq++
	if sc.ID == "" {
		sc.ID = fmt.Sprintf("schedule-%d", s.scheduleSeq)
	}
	now := time.Now().UTC()
	if sc.CreatedAt.IsZero() {
		sc.CreatedAt = now
	}
	sc.UpdatedAt = now
	s.schedules = append(s.schedules, sc)
	return sc, nil
}

// ListSchedules returns every schedule, oldest first.
func (s *Store) ListSchedules(_ context.Context) ([]scheduler.Schedule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]scheduler.Schedule, len(s.schedules))
	copy(out, s.schedules)
	// created_at ASC, id ASC — see ListTasks in tasks.go.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdateSchedule replaces the schedule with sc.ID, keeping its original
// CreatedAt.
func (s *Store) UpdateSchedule(_ context.Context, sc scheduler.Schedule) (scheduler.Schedule, error) {
	if err := sc.Validate(); err != nil {
		return scheduler.Schedule{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.schedules {
		if existing.ID != sc.ID {
			continue
		}
		sc.CreatedAt = existing.CreatedAt
		sc.UpdatedAt = time.Now().UTC()
		s.schedules[i] = sc
		return sc, nil
	}
	return scheduler.Schedule{}, fmt.Errorf("%w: %s", scheduler.ErrNotFound, sc.ID)
}

// DeleteSchedule removes the schedule with this id. Deleting one that isn't
// there is not an error.
func (s *Store) DeleteSchedule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.schedules {
		if existing.ID == id {
			s.schedules = append(s.schedules[:i], s.schedules[i+1:]...)
			return nil
		}
	}
	return nil
}
