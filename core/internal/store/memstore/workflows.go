package memstore

import (
	"context"
	"fmt"
	"sort"
	"time"

	"nexuscore/core/internal/workflows"
)

var _ workflows.Store = (*Store)(nil) // compile-time check: Store satisfies the workflow engine's own store

// Workflows and their runs live in the same Store as events, records, rules,
// schedules and tasks, and are lost on restart with everything else. The two
// halves land on opposite sides of that bargain, which is worth saying out loud
// because they are in one file:
//
//   - A workflow is configuration, like a rule. Losing it means the automation
//     is gone, and the answer is the same one rules got: an operator who wants
//     workflows to survive a restart wants pgstore.
//   - A run is history, like a task — and specifically it is the history plan N
//     step 5 asks to survive a restart, so that a partially-completed workflow
//     is not silently lost. memstore cannot do that, by construction. What it
//     can do is the other half of the same guarantee: AbandonRunningRuns still
//     works within one process's life, so a run interrupted by Close is failed
//     and visible for as long as anything is left to read it. "Which workflows
//     died with the last process" is a question only pgstore can answer, which
//     is exactly when it is asked.

// CreateWorkflow validates w, assigns an id and timestamps, and stores it.
func (s *Store) CreateWorkflow(_ context.Context, w workflows.Workflow) (workflows.Workflow, error) {
	if err := w.Validate(); err != nil {
		return workflows.Workflow{}, err
	}
	w = w.Normalize()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.workflowSeq++
	if w.ID == "" {
		w.ID = fmt.Sprintf("workflow-%d", s.workflowSeq)
	}
	now := time.Now().UTC()
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now
	s.workflows = append(s.workflows, w)
	return w, nil
}

// ListWorkflows returns every workflow, oldest first.
func (s *Store) ListWorkflows(_ context.Context) ([]workflows.Workflow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]workflows.Workflow, len(s.workflows))
	copy(out, s.workflows)
	// The steps slice is shared by that copy, so a caller mutating a step would
	// reach into the stored workflow. Rules and schedules have no slice field
	// and needed no such care; this one does.
	for i := range out {
		out[i].Steps = append([]workflows.Step(nil), out[i].Steps...)
	}
	// created_at ASC, id ASC — see ListTasks in tasks.go.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// GetWorkflow returns one workflow by id.
func (s *Store) GetWorkflow(_ context.Context, id string) (workflows.Workflow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, w := range s.workflows {
		if w.ID != id {
			continue
		}
		w.Steps = append([]workflows.Step(nil), w.Steps...)
		return w, nil
	}
	return workflows.Workflow{}, fmt.Errorf("%w: workflow %s", workflows.ErrNotFound, id)
}

// UpdateWorkflow replaces the workflow with w.ID, keeping its original
// CreatedAt.
func (s *Store) UpdateWorkflow(_ context.Context, w workflows.Workflow) (workflows.Workflow, error) {
	if err := w.Validate(); err != nil {
		return workflows.Workflow{}, err
	}
	w = w.Normalize()

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.workflows {
		if existing.ID != w.ID {
			continue
		}
		w.CreatedAt = existing.CreatedAt
		w.UpdatedAt = time.Now().UTC()
		s.workflows[i] = w
		return w, nil
	}
	return workflows.Workflow{}, fmt.Errorf("%w: workflow %s", workflows.ErrNotFound, w.ID)
}

// DeleteWorkflow removes the workflow with this id. Deleting one that isn't
// there is not an error, and its runs are left alone — deleting the
// configuration does not un-happen what it did.
func (s *Store) DeleteWorkflow(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.workflows {
		if existing.ID == id {
			s.workflows = append(s.workflows[:i], s.workflows[i+1:]...)
			return nil
		}
	}
	return nil
}

// CreateRun validates r, assigns an id and timestamps, and stores it.
func (s *Store) CreateRun(_ context.Context, r workflows.Run) (workflows.Run, error) {
	if err := r.Validate(); err != nil {
		return workflows.Run{}, err
	}
	r = r.Normalize()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.runSeq++
	if r.ID == "" {
		r.ID = fmt.Sprintf("run-%d", s.runSeq)
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	s.runs = append(s.runs, r)
	s.evictFinishedRuns()
	return r, nil
}

// DefaultMaxRuns is how many runs the Store keeps before finished ones start
// falling off the back — DefaultMaxTasks' argument, applied to the other
// history this Store holds: a workflow triggered by a chatty topic produces one
// run per event, which is the same slow leak DefaultMaxEvents exists to bound
// (docs/KNOWN_BUGS.md KB-5).
const DefaultMaxRuns = 10_000

// evictFinishedRuns drops the oldest **finished** runs once the cap is
// exceeded. Callers hold s.mu.
//
// Only finished ones, for evictFinishedTasks' reason and one of its own: a
// still-running run is the record that AbandonRunningRuns has to find, so a cap
// that could evict one would make the restart guarantee depend on how busy the
// Core had been. A store that keeps growing because 10,000 runs are unfinished
// is the honest symptom of an engine whose steps never complete.
func (s *Store) evictFinishedRuns() {
	if len(s.runs) <= DefaultMaxRuns {
		return
	}
	drop := len(s.runs) - DefaultMaxRuns
	kept := make([]workflows.Run, 0, len(s.runs))
	for _, r := range s.runs {
		if drop > 0 && r.Status.Terminal() {
			drop--
			continue
		}
		kept = append(kept, r)
	}
	// Fresh backing array so the evicted runs are actually collectable — the
	// same reason SaveEvent copies.
	s.runs = kept
}

// UpdateRun moves one run to status and step, keeping everything else about it.
func (s *Store) UpdateRun(_ context.Context, id string, status workflows.RunStatus, step int, errMsg string) (workflows.Run, error) {
	if !status.Valid() {
		return workflows.Run{}, fmt.Errorf("workflows: unknown run status %q", status)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.runs {
		if existing.ID != id {
			continue
		}
		existing.Status = status
		existing.Step = step
		existing.Error = errMsg
		existing = existing.Normalize()
		existing.UpdatedAt = time.Now().UTC()
		s.runs[i] = existing
		return existing, nil
	}
	return workflows.Run{}, fmt.Errorf("%w: run %s", workflows.ErrNotFound, id)
}

// GetRun returns one run by id.
func (s *Store) GetRun(_ context.Context, id string) (workflows.Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, r := range s.runs {
		if r.ID == id {
			return r, nil
		}
	}
	return workflows.Run{}, fmt.Errorf("%w: run %s", workflows.ErrNotFound, id)
}

// ListRuns returns the runs matching f, newest (by UpdatedAt) first — history,
// so the recent end is the one being asked about, exactly as ListTasks does.
func (s *Store) ListRuns(_ context.Context, f workflows.RunFilter) ([]workflows.Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]workflows.Run, 0, len(s.runs))
	for _, r := range s.runs {
		if f.WorkflowID != "" && r.WorkflowID != f.WorkflowID {
			continue
		}
		if f.Status != "" && r.Status != f.Status {
			continue
		}
		out = append(out, r)
	}
	// updated_at DESC, id DESC — see ListTasks in tasks.go for why the
	// tiebreak is required rather than tidy.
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

// AbandonRunningRuns fails every run still marked running and reports how many.
func (s *Store) AbandonRunningRuns(_ context.Context, reason string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	n := 0
	for i, r := range s.runs {
		if r.Status != workflows.RunRunning {
			continue
		}
		r.Status = workflows.RunFailed
		r.Error = reason
		r = r.Normalize()
		r.UpdatedAt = now
		s.runs[i] = r
		n++
	}
	return n, nil
}
