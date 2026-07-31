// Package tasks is NexusCore's record of the async work a module is currently
// doing: an AI completion that takes a few seconds, an OCR job, a long upload.
//
// It exists because the event bus cannot answer "is it still going?". An event
// is a fact about an instant — "a completion was requested", "a completion came
// back" — and the interval between two of them is not represented anywhere. A
// module that dies mid-job publishes the first event and never the second, and
// nothing in the Core can tell that from a job that is merely slow. A Task is
// exactly that missing interval, with a status that moves.
//
// It is deliberately *not* general module storage. Module data is
// module_records (docs/ARCHITECTURE.md §7), typed by the (module_id,
// record_type) pair and opaque to Core; a Task is operational metadata Core
// itself understands, which is why it has a fixed set of statuses and its own
// table rather than being a record_type. Keeping the two apart is what stops
// this from becoming a second, weaker record store: nothing here carries a
// payload, and nothing here is for anything but job status.
//
// Reporting is opt-in per module, not per operator. A module that never calls
// CoreService.ReportTaskStatus has no tasks and is unaffected — there is no
// NEXUSCORE_TASKS_ENABLED, because the capability needs no consent (a task
// record cannot cause anything to happen, unlike a rule) and enabling it costs
// nothing when unused (unlike the scheduler, whose boot fails against a
// database missing its migration). See core/internal/module/grpcmodule's
// coreservice for the enforcement.
package tasks

import (
	"fmt"
	"strings"
	"time"
)

// Status is where a task is in its life. The four values are the plan's, and
// they are deliberately a closed set: a module that could invent a status would
// make "how many jobs are stuck" unanswerable without knowing every module's
// private vocabulary, which is the thing a shared task record exists to avoid.
type Status string

const (
	// StatusPending is accepted but not started — queued behind something, or
	// waiting on a rate limit.
	StatusPending Status = "pending"

	// StatusRunning is in flight.
	StatusRunning Status = "running"

	// StatusDone is finished successfully. Terminal.
	StatusDone Status = "done"

	// StatusFailed is finished unsuccessfully. Terminal, and the one status
	// that expects Task.Error to say something.
	StatusFailed Status = "failed"
)

// Statuses is every valid Status, in lifecycle order. Exported so an error
// message or an admin surface can list them without re-declaring the set.
var Statuses = []Status{StatusPending, StatusRunning, StatusDone, StatusFailed}

// Valid reports whether s is one of the four statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusDone, StatusFailed:
		return true
	}
	return false
}

// Terminal reports whether s is an end state. A terminal task will not change
// again on its own; the store does not enforce that, because a module that
// retries in place and reports running again is describing something real, and
// refusing it would only push the module into inventing a second task.
func (s Status) Terminal() bool { return s == StatusDone || s == StatusFailed }

// Task is one unit of async work a module is doing.
//
// There is no payload, no result and no progress percentage, and that is the
// boundary this package is defending. A result belongs on the bus (the module
// publishes it) or in module_records (the module stores it); a percentage is a
// second reporting vocabulary that only some jobs can supply. What is here is
// what Core can meaningfully hold for every module at once: who owns it, what
// state it is in, when that last changed, and — when it failed — why.
type Task struct {
	// ID is assigned by the Store on create. A caller does not choose it, for
	// the reason rules and schedules do not either: two callers that both pick
	// "job-1" produce one task that disagrees with itself.
	ID string `json:"id"`

	// ModuleID is the module that owns this task. Core sets it from the
	// calling module's bound identity, never from a value the caller supplies
	// (docs/ARCHITECTURE.md §9) — the same anchor SaveRecord uses.
	ModuleID string `json:"module_id"`

	// Kind is a short module-defined label for what sort of work this is
	// ("completion", "ocr"). It is never interpreted by Core and may be empty;
	// it exists so a module with two kinds of slow job can tell them apart in a
	// list without parsing anything.
	Kind string `json:"kind,omitempty"`

	// Status is where the task is. Required, and one of Statuses.
	Status Status `json:"status"`

	// Error is why it failed. It is only meaningful with StatusFailed, and
	// UpdateStatus clears it on any other status rather than letting a stale
	// message survive a retry — a task that reads "running" and still carries
	// last attempt's error is the kind of record that gets misread at 3am.
	Error string `json:"error,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// maxErrorBytes caps Task.Error. A provider that returns its whole HTML error
// page, stored once per failed job, is how an operational table becomes a
// content store. Truncating is better than refusing: the write is a status
// report, and losing the status because the reason was long would be the wrong
// half to drop.
const maxErrorBytes = 4 << 10 // 4 KiB

// Validate reports whether t is well-formed. Stores call it on create so a task
// nothing can interpret is refused at the point it is written, the same
// contract rules.Rule.Validate and scheduler.Schedule.Validate have.
func (t Task) Validate() error {
	if strings.TrimSpace(t.ModuleID) == "" {
		return fmt.Errorf("tasks: module_id is required")
	}
	if t.Status == "" {
		return fmt.Errorf("tasks: status is required (%s)", statusList())
	}
	if !t.Status.Valid() {
		return fmt.Errorf("tasks: unknown status %q (want one of %s)", t.Status, statusList())
	}
	return nil
}

// Normalize returns t with the conventions this package guarantees applied:
// the error trimmed to maxErrorBytes, and cleared entirely unless the status is
// failed. Stores call it on every write so the two backends cannot disagree
// about it — the alternative is the same three lines in memstore and pgstore,
// which is how they drift.
func (t Task) Normalize() Task {
	if t.Status != StatusFailed {
		t.Error = ""
		return t
	}
	if len(t.Error) > maxErrorBytes {
		t.Error = t.Error[:maxErrorBytes]
	}
	return t
}

func statusList() string {
	out := make([]string, 0, len(Statuses))
	for _, s := range Statuses {
		out = append(out, string(s))
	}
	return strings.Join(out, ", ")
}
