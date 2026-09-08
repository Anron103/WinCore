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

// Store is this package's own persistence: one small interface for one concern,
// with *Schedule(s) method names. rules/store.go states the argument for both
// (docs/KNOWN_BUGS.md KB-19); this is that shape applied again.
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
