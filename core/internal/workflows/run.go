package workflows

import (
	"fmt"
	"strings"
	"time"
)

// RunStatus is where one execution of a workflow is in its life.
//
// The set is smaller than tasks.Status by one: there is no "pending". A task is
// reported by a module that may have queued it; a run is created by the engine
// at the moment it starts executing, so a run that exists is a run that
// started. Inventing a status nothing can produce would make "how many runs are
// waiting" a question with a permanent answer of zero.
type RunStatus string

const (
	// RunRunning is in flight: the engine is on some step of it.
	RunRunning RunStatus = "running"

	// RunDone finished with every step it reached having succeeded or having
	// been correctly skipped. Terminal.
	RunDone RunStatus = "done"

	// RunFailed stopped because a step failed and nothing was willing to run
	// after it. Terminal, and the status that expects Run.Error to say why.
	RunFailed RunStatus = "failed"
)

// RunStatuses is every valid RunStatus, in lifecycle order.
var RunStatuses = []RunStatus{RunRunning, RunDone, RunFailed}

// Valid reports whether s is one of the three statuses.
func (s RunStatus) Valid() bool {
	switch s {
	case RunRunning, RunDone, RunFailed:
		return true
	}
	return false
}

// Terminal reports whether s is an end state.
func (s RunStatus) Terminal() bool { return s == RunDone || s == RunFailed }

// AbandonedReason is the Error written on a run that was still marked running
// when a Core started up. It is a constant rather than a phrase each caller
// composes so that "which runs died with the last process" is one exact-match
// query, not a LIKE over prose.
//
// On why abandon rather than resume — the choice plan N step 5 asks to make and
// document: **a run interrupted by a restart is closed as failed and is not
// continued.** The engine cannot know whether the step it was waiting on
// happened. A Discord message whose result event never arrived may have been
// sent, or may not; no module here is idempotent and nothing carries a
// deduplication key, so resuming would re-send some unknowable fraction of the
// side effects that already landed. Failing the run states the one thing that is
// actually true — nobody knows how far this got — and leaves acting on it to a
// person, who can see the step index it stopped at.
//
// The cost is real and is the reason this is written down: a long workflow
// interrupted by a routine deployment is abandoned mid-way with earlier steps
// already applied, and nothing compensates for them. Resuming would trade that
// for duplicate side effects, which is worse in every case this system has —
// duplicate notifications and duplicate file writes — but would be better for a
// workflow whose steps were all idempotent. If a later plan gives steps a
// declared idempotency, resume becomes reachable for the steps that claim it;
// until then, "abandon" is the only answer that is honest about what the engine
// does not know.
const AbandonedReason = "core restarted while this run was in flight; " +
	"it was abandoned rather than resumed, because a step whose result never " +
	"arrived may or may not have already happened"

// Run is one execution of one workflow: the in-progress state plan N step 5
// requires to survive a restart.
//
// It carries which step it reached, not what each step returned. A per-step
// result log is a bigger record and a bigger question — how long to keep it,
// whether payloads go in it, what it costs on a busy Core — and the thing the
// plan asks for is that a restart does not *silently* lose a partial workflow.
// A run that says "failed on step 3 of 5, because the core restarted" is not
// silent. Per-step detail is in the log and, for a confirmed step, in the
// result event itself, which is already in the event store.
type Run struct {
	// ID is assigned by the Store on create.
	ID string `json:"id"`

	// WorkflowID is the workflow this is a run of. It is not a foreign key in
	// the schema, for the same reason tasks.module_id is not: deleting a
	// workflow should not delete the history of what it did.
	WorkflowID string `json:"workflow_id"`

	// TriggerEventID is the id of the event that started this run, so a run can
	// be traced back to the event store. Its payload is what every step in the
	// run published.
	TriggerEventID string `json:"trigger_event_id,omitempty"`

	// Status is where the run is.
	Status RunStatus `json:"status"`

	// Step is the 1-based index of the step the run is on, or stopped on. Zero
	// means it has not started a step yet.
	//
	// 1-based because every message about a run says "step 3 of 5" to a person,
	// and an off-by-one between the log line and the stored row is the kind of
	// thing that costs an hour at 3am. StepCount is stored beside it so that
	// "of 5" needs no join against a workflow that may since have been edited.
	Step      int `json:"step"`
	StepCount int `json:"step_count"`

	// Error is why the run failed, and is only meaningful with RunFailed —
	// Normalize clears it otherwise, so a run cannot read "running" while
	// carrying the previous attempt's reason. That is tasks.Task's rule, and
	// it is applied here for the same reason.
	Error string `json:"error,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// maxErrorBytes caps Run.Error, exactly as tasks does and for the same reason:
// a module's whole HTML error page, stored once per failed run, is how an
// operational table becomes a content store. Truncating beats refusing — the
// write is the status, and losing the status because the reason was long is the
// wrong half to drop.
const maxErrorBytes = 4 << 10 // 4 KiB

// Validate reports whether r is well-formed. Stores call it on create.
func (r Run) Validate() error {
	if strings.TrimSpace(r.WorkflowID) == "" {
		return fmt.Errorf("workflows: run workflow_id is required")
	}
	if r.Status == "" {
		return fmt.Errorf("workflows: run status is required (%s)", runStatusList())
	}
	if !r.Status.Valid() {
		return fmt.Errorf("workflows: unknown run status %q (want one of %s)", r.Status, runStatusList())
	}
	if r.Step < 0 {
		return fmt.Errorf("workflows: run step must not be negative, got %d", r.Step)
	}
	if r.StepCount < 0 {
		return fmt.Errorf("workflows: run step_count must not be negative, got %d", r.StepCount)
	}
	return nil
}

// Normalize applies the conventions this package guarantees: the error trimmed
// and cleared unless the run failed. Both backends call it so there is one copy
// of the rule rather than the same three lines in memstore and pgstore, which is
// how they drift.
func (r Run) Normalize() Run {
	if r.Status != RunFailed {
		r.Error = ""
		return r
	}
	if len(r.Error) > maxErrorBytes {
		r.Error = r.Error[:maxErrorBytes]
	}
	return r
}

// RunFilter narrows ListRuns. A zero RunFilter means "every run, newest first",
// which is tasks.Filter's contract and shape.
type RunFilter struct {
	// WorkflowID, when non-empty, restricts the result to one workflow's runs.
	WorkflowID string

	// Status, when non-empty, restricts the result to one status.
	Status RunStatus

	// Limit caps how many are returned, newest first. <= 0 means no limit,
	// matching every other List in this codebase.
	Limit int
}

func runStatusList() string {
	out := make([]string, 0, len(RunStatuses))
	for _, s := range RunStatuses {
		out = append(out, string(s))
	}
	return strings.Join(out, ", ")
}
