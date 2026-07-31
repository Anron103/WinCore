package workflows

import (
	"context"
	"errors"
)

// ErrNotFound is returned by UpdateWorkflow, GetRun and UpdateRun when the row
// being addressed is not in the store. Every backend normalizes its own "no
// such row" to this one, so callers use errors.Is(err, workflows.ErrNotFound)
// regardless of which is active — the same contract rules.ErrNotFound,
// scheduler.ErrNotFound, tasks.ErrNotFound and secrets.ErrNotFound have.
var ErrNotFound = errors.New("workflows: not found")

// Definitions is the configuration half of this package's persistence: the
// workflows themselves. It is a handful of rows an operator writes.
//
// Splitting it from Runs rather than declaring nine methods in one interface is
// the shape store.go argues for and docs/KNOWN_BUGS.md KB-19 asks for: "the
// next responsibility is a *new interface*, not a fifth method every backend has
// to grow in lockstep". Parts I, J and K each added one interface for one
// concern; this part is the first to add a concern that is genuinely two —
// configuration that is read whole and rarely written, and history that is
// written constantly and read at the recent end — so it is the first to compose
// rather than to list.
//
// The methods are *Workflow(s) and *Run(s) rather than the bare
// Create/List/Update/Delete for the reason the other three packages record: the
// concrete backends satisfy several of these interfaces at once, so on
// memstore.Store a bare List would sit beside ListEvents, ListRecords,
// ListRules, ListSchedules and ListTasks and read as a riddle.
type Definitions interface {
	// CreateWorkflow validates and persists w, assigning ID, CreatedAt and
	// UpdatedAt, and returns the stored workflow.
	CreateWorkflow(ctx context.Context, w Workflow) (Workflow, error)

	// ListWorkflows returns every workflow, enabled or not, oldest first. The
	// engine filters on Enabled itself; an admin surface needs to see disabled
	// workflows in order to switch them back on. Oldest first, like rules and
	// schedules and unlike runs, because this is configuration — it is read
	// whole, and the order an operator wrote them in is the useful one.
	ListWorkflows(ctx context.Context) ([]Workflow, error)

	// GetWorkflow returns one workflow by id, or ErrNotFound.
	GetWorkflow(ctx context.Context, id string) (Workflow, error)

	// UpdateWorkflow replaces the stored workflow with w.ID, setting UpdatedAt,
	// and returns the stored workflow. It returns ErrNotFound if no such
	// workflow exists.
	UpdateWorkflow(ctx context.Context, w Workflow) (Workflow, error)

	// DeleteWorkflow removes the workflow with this id. Deleting one that does
	// not exist is not an error, matching rules.Store, scheduler.Store and
	// secrets.Store — a caller that wanted it gone gets what it wanted either
	// way.
	//
	// It does not delete that workflow's runs. A run is a record of something
	// that happened, and deleting the configuration does not un-happen it.
	DeleteWorkflow(ctx context.Context, id string) error
}

// Runs is the state half: the record of what each execution did, which is what
// makes a restart visible rather than silent (plan N step 5).
type Runs interface {
	// CreateRun validates r, assigns ID, CreatedAt and UpdatedAt, and returns
	// the stored run.
	CreateRun(ctx context.Context, r Run) (Run, error)

	// UpdateRun moves the run with this id to status and step, recording errMsg
	// when the status is failed and clearing it otherwise, and returns the
	// stored run. It returns ErrNotFound if no such run exists.
	//
	// Like tasks.Store.UpdateTaskStatus this is a targeted update rather than a
	// whole-record replace: workflow_id and trigger_event_id are set once, at
	// create, and are the two things about a run that must not move — a run
	// whose workflow_id could be rewritten is a run that can be made to lie
	// about what it was.
	UpdateRun(ctx context.Context, id string, status RunStatus, step int, errMsg string) (Run, error)

	// GetRun returns one run by id, or ErrNotFound.
	GetRun(ctx context.Context, id string) (Run, error)

	// ListRuns returns runs matching f, newest (by UpdatedAt) first — history,
	// so the recent end is the one anybody is asking about, exactly as
	// tasks.Store.ListTasks documents.
	ListRuns(ctx context.Context, f RunFilter) ([]Run, error)

	// AbandonRunningRuns marks every run still in RunRunning as RunFailed with
	// reason, and reports how many it changed. The engine calls it once at
	// startup; see AbandonedReason for why abandoning is the policy.
	//
	// It abandons every running row in *this database*, with no notion of which
	// process wrote them, because a node has no identity to filter on — see
	// docs/ROADMAP.md part 7, "A node still does not know its own identity".
	// That is correct for the one-Core-per-database deployment this system has
	// (module_records replicate between databases; runs, like tasks, do not
	// replicate at all) and it would be wrong for two Cores sharing one
	// database, which nothing here supports and which needs NEXUSCORE_NODE_ID
	// first. Stated rather than assumed, so the day someone tries it the
	// failure is documented instead of mysterious.
	AbandonRunningRuns(ctx context.Context, reason string) (int, error)
}

// Store is what the engine asks for: both halves. Composed from the two
// interfaces above rather than declared as nine methods here, so that a backend
// wanting only one of them can say so and the next responsibility is a third
// interface rather than a tenth method.
type Store interface {
	Definitions
	Runs
}
