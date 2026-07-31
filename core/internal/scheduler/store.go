package scheduler

import (
	"context"
	"errors"
)

// ErrNotFound is returned by UpdateSchedule when the schedule being updated is
// not in the store. Every backend normalizes its own "no such row" to this one,
// so callers use errors.Is(err, scheduler.ErrNotFound) regardless of which is
// active — the same contract rules.ErrNotFound and secrets.ErrNotFound have.
var ErrNotFound = errors.New("scheduler: schedule not found")

// Store is this package's own persistence, one small interface for one
// concern. It is deliberately *not* an extension of store.Store, and not a
// second use of rules.Store: those carry unrelated responsibilities, and a
// backend that wants one should not be forced to grow the others before it
// compiles. rules.Store is the worked example this copies
// (docs/KNOWN_BUGS.md KB-19), down to the naming.
//
// The methods are *Schedule(s) rather than the bare Create/List/Update/Delete
// this package would otherwise use because the concrete types satisfy several
// of these interfaces at once: on memstore.Store a bare List would sit next to
// ListEvents, ListRecords and ListRules and read as a riddle.
type Store interface {
	// CreateSchedule validates and persists s, assigning ID, CreatedAt and
	// UpdatedAt, and returns the stored schedule.
	CreateSchedule(ctx context.Context, s Schedule) (Schedule, error)

	// ListSchedules returns every schedule, enabled or not, oldest first. The
	// Scheduler filters on Enabled itself; an admin surface needs to see
	// disabled schedules in order to switch them back on.
	ListSchedules(ctx context.Context) ([]Schedule, error)

	// UpdateSchedule replaces the stored schedule with s.ID, setting UpdatedAt,
	// and returns the stored schedule. It returns ErrNotFound if no such
	// schedule exists.
	UpdateSchedule(ctx context.Context, s Schedule) (Schedule, error)

	// DeleteSchedule removes the schedule with this id. Deleting one that does
	// not exist is not an error, matching rules.Store and secrets.Store — a
	// caller that wanted it gone gets what it wanted either way.
	DeleteSchedule(ctx context.Context, id string) error
}
