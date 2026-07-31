package tasks

import (
	"context"
	"errors"
)

// ErrNotFound is returned by Get and UpdateStatus when the task is not in the
// store. Every backend normalizes its own "no such row" to this one, so callers
// use errors.Is(err, tasks.ErrNotFound) regardless of which is active — the
// same contract rules.ErrNotFound, scheduler.ErrNotFound and secrets.ErrNotFound
// have.
var ErrNotFound = errors.New("tasks: task not found")

// Filter narrows List. A zero Filter means "every task, newest first".
//
// It is a struct rather than four positional arguments because this is the
// third List in the codebase to want optional narrowing (after ListRecords and
// ListEvents) and the first where the answer is more than one dimension. The
// cost of the struct is one type; the cost of the arguments is a call site
// reading List(ctx, "", "", 0) that nobody can decode.
type Filter struct {
	// ModuleID, when non-empty, restricts the result to one module's tasks.
	ModuleID string

	// Status, when non-empty, restricts the result to one status. It is not a
	// set: "everything unfinished" is two calls or a client-side filter today,
	// and a set here would be a query language this does not need yet.
	Status Status

	// Limit caps how many are returned, newest first. <= 0 means no limit,
	// matching store.Store.ListEvents and ListRecords exactly.
	Limit int
}

// Store is this package's own persistence, one small interface for one
// concern. It is deliberately *not* an extension of store.Store, and not a
// fourth use of rules.Store or scheduler.Store: those carry unrelated
// responsibilities, and a backend that wants one should not be forced to grow
// the others before it compiles. rules.Store is the worked example this copies
// and scheduler.Store is the confirmation it composes (docs/KNOWN_BUGS.md
// KB-19); this is the third.
//
// The methods are *Task(s) rather than the bare Create/Update/Get/List this
// package would otherwise use, for the reason the other two record: the
// concrete types satisfy several of these interfaces at once, so on
// memstore.Store a bare List would sit beside ListEvents, ListRecords,
// ListRules and ListSchedules and read as a riddle.
type Store interface {
	// CreateTask validates t, assigns ID, CreatedAt and UpdatedAt, and returns
	// the stored task.
	CreateTask(ctx context.Context, t Task) (Task, error)

	// UpdateTaskStatus moves the task with this id to status, recording
	// errMsg when status is failed and clearing it otherwise, and returns the
	// stored task. It returns ErrNotFound if no such task exists.
	//
	// It is a status-only update rather than a whole-record replace — the
	// pattern rules and schedules use — because a task has exactly one mutable
	// field and its owner is set once, at create, from an identity the caller
	// does not get to assert. A full replace would make it possible to write a
	// task's module_id, which is the one thing about it that must not move.
	UpdateTaskStatus(ctx context.Context, id string, status Status, errMsg string) (Task, error)

	// GetTask returns one task by id, or ErrNotFound.
	GetTask(ctx context.Context, id string) (Task, error)

	// ListTasks returns tasks matching f, newest first. Newest first rather
	// than oldest first — the opposite of ListRules and ListSchedules — because
	// those list configuration, which is read whole, and this lists history,
	// where the recent end is the one anybody is asking about.
	ListTasks(ctx context.Context, f Filter) ([]Task, error)
}
