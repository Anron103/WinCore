package memstore

import (
	"context"
	"fmt"
	"sort"
	"time"

	"nexuscore/core/internal/tasks"
)

var _ tasks.Store = (*Store)(nil) // compile-time check: Store satisfies the task store

// Tasks live in the same Store as events, records, rules and schedules, and are
// lost on restart with everything else. Here the trade-off lands differently
// again: a lost rule means automation stops and a lost schedule means a Core
// that can never fire, but a lost *task* is a job that was in flight when the
// process died and whose record of being in flight died with it. That is the
// one case where forgetting is arguably right — nothing is going to finish that
// job either — and it is the reason memstore needs no restart recovery here.
// What it does mean is that "which jobs were running when we crashed" is a
// question only pgstore can answer, which is exactly when it is asked.

// CreateTask validates t, assigns an id and timestamps, and stores it.
func (s *Store) CreateTask(_ context.Context, t tasks.Task) (tasks.Task, error) {
	if err := t.Validate(); err != nil {
		return tasks.Task{}, err
	}
	t = t.Normalize()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.taskSeq++
	if t.ID == "" {
		t.ID = fmt.Sprintf("task-%d", s.taskSeq)
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	s.tasks = append(s.tasks, t)
	s.evictFinishedTasks()
	return t, nil
}

// DefaultMaxTasks is how many tasks the Store keeps before finished ones start
// falling off the back.
//
// Tasks are history, not configuration, so they grow with traffic the way
// events do — one per AI completion on a Core left running for a week is the
// same slow leak `DefaultMaxEvents` exists to bound (docs/KNOWN_BUGS.md KB-5).
// Rules and schedules need no cap for the opposite reason: an operator writes
// those by hand and there are a handful.
const DefaultMaxTasks = 10_000

// evictFinishedTasks drops the oldest **finished** tasks once the cap is
// exceeded. Callers hold s.mu.
//
// Only finished ones, and this is the whole point: a bound that evicted by
// insertion order would eventually drop a task that is still running, and a
// still-running task is the single record here worth keeping — "what was in
// flight" is the question a task list exists to answer. So a store whose cap
// can only be met by forgetting live work grows instead. That is not a leak
// with extra steps: 10,000 simultaneously unfinished jobs is a module that has
// stopped reporting completion, and a table that keeps growing is the honest
// symptom of it.
func (s *Store) evictFinishedTasks() {
	if len(s.tasks) <= DefaultMaxTasks {
		return
	}
	drop := len(s.tasks) - DefaultMaxTasks
	kept := make([]tasks.Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		if drop > 0 && t.Status.Terminal() {
			drop--
			continue
		}
		kept = append(kept, t)
	}
	// Re-slice into a fresh backing array rather than in place, so the evicted
	// tasks are actually collectable — the same reason SaveEvent copies.
	s.tasks = kept
}

// UpdateTaskStatus moves one task to status, keeping everything else about it.
func (s *Store) UpdateTaskStatus(_ context.Context, id string, status tasks.Status, errMsg string) (tasks.Task, error) {
	if !status.Valid() {
		return tasks.Task{}, fmt.Errorf("tasks: unknown status %q", status)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.tasks {
		if existing.ID != id {
			continue
		}
		existing.Status = status
		existing.Error = errMsg
		existing = existing.Normalize()
		existing.UpdatedAt = time.Now().UTC()
		s.tasks[i] = existing
		return existing, nil
	}
	return tasks.Task{}, fmt.Errorf("%w: %s", tasks.ErrNotFound, id)
}

// GetTask returns one task by id.
func (s *Store) GetTask(_ context.Context, id string) (tasks.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, t := range s.tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return tasks.Task{}, fmt.Errorf("%w: %s", tasks.ErrNotFound, id)
}

// ListTasks returns the tasks matching f, newest (by UpdatedAt) first.
//
// By UpdatedAt rather than CreatedAt: the question a task list answers is "what
// has been happening", and a job created an hour ago that just failed is the
// one worth seeing first. Events sort by CreatedAt because an event never
// changes; a task does, which is the whole point of it.
func (s *Store) ListTasks(_ context.Context, f tasks.Filter) ([]tasks.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]tasks.Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		if f.ModuleID != "" && t.ModuleID != f.ModuleID {
			continue
		}
		if f.Status != "" && t.Status != f.Status {
			continue
		}
		out = append(out, t)
	}
	// Newest first, ties broken by id descending — the same total order as
	// pgstore's `ORDER BY updated_at DESC, id DESC`. The tiebreak is not
	// decoration: UpdatedAt comes from time.Now, whose resolution on Windows
	// is coarse enough that tasks created in one call share a timestamp to the
	// last digit. Without it the two stores answer the same query differently,
	// and the one that looks correct depends on the clock of the machine the
	// tests happen to run on.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}
