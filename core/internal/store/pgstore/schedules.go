package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"nexuscore/core/internal/scheduler"
)

var _ scheduler.Store = (*Store)(nil) // compile-time check: Store satisfies the Scheduler's own store

// Schedule persistence lives in the schedules table
// (deploy/migrations/0004_schedules.sql). As with events, records and rules,
// Open does not create it — running the migration stays a deliberate operator
// step.
//
// The column names differ from the Go field names in one place: Schedule.Cron
// is stored as cron_expr, because "cron" alone reads as a table rather than as
// the expression in it, and this column is the expression.

const scheduleColumns = `id, name, cron_expr, enabled, created_at, updated_at`

// CreateSchedule validates sc and inserts it. When sc.ID or the timestamps are
// zero, Postgres assigns them (gen_random_uuid() / now()), matching memstore;
// either way the stored row is returned via RETURNING.
func (s *Store) CreateSchedule(ctx context.Context, sc scheduler.Schedule) (scheduler.Schedule, error) {
	if err := sc.Validate(); err != nil {
		return scheduler.Schedule{}, err
	}

	cols := []string{"name", "cron_expr", "enabled"}
	args := []any{sc.Name, sc.Cron, sc.Enabled}
	if sc.ID != "" {
		cols = append([]string{"id"}, cols...)
		args = append([]any{sc.ID}, args...)
	}
	if !sc.CreatedAt.IsZero() {
		cols = append(cols, "created_at", "updated_at")
		args = append(args, sc.CreatedAt, sc.CreatedAt)
	}

	placeholders := make([]string, len(args))
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf(`INSERT INTO schedules (%s) VALUES (%s) RETURNING %s`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "), scheduleColumns)

	out, err := scanSchedule(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		return scheduler.Schedule{}, fmt.Errorf("pgstore: create schedule: %w", err)
	}
	return out, nil
}

// ListSchedules returns every schedule, oldest first — enabled and disabled
// alike, as scheduler.Store documents.
func (s *Store) ListSchedules(ctx context.Context) ([]scheduler.Schedule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+scheduleColumns+` FROM schedules ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list schedules: %w", err)
	}
	defer rows.Close()

	var out []scheduler.Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("pgstore: scan schedule: %w", err)
		}
		out = append(out, sc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list schedules: %w", err)
	}
	return out, nil
}

// UpdateSchedule replaces the stored schedule with sc.ID and bumps updated_at.
// It returns scheduler.ErrNotFound when there is no such schedule, so a caller
// can tell "nothing changed" from "the write failed" — which an UPDATE
// affecting zero rows does not say on its own.
func (s *Store) UpdateSchedule(ctx context.Context, sc scheduler.Schedule) (scheduler.Schedule, error) {
	if err := sc.Validate(); err != nil {
		return scheduler.Schedule{}, err
	}
	if sc.ID == "" {
		return scheduler.Schedule{}, fmt.Errorf("pgstore: update schedule: id is required")
	}

	out, err := scanSchedule(s.db.QueryRowContext(ctx,
		`UPDATE schedules
		    SET name = $2, cron_expr = $3, enabled = $4, updated_at = $5
		  WHERE id = $1
		RETURNING `+scheduleColumns,
		sc.ID, sc.Name, sc.Cron, sc.Enabled, time.Now().UTC(),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return scheduler.Schedule{}, fmt.Errorf("%w: %s", scheduler.ErrNotFound, sc.ID)
	}
	if err != nil {
		return scheduler.Schedule{}, fmt.Errorf("pgstore: update schedule: %w", err)
	}
	return out, nil
}

// DeleteSchedule removes the schedule with this id. Deleting one that isn't
// there is not an error, matching memstore and scheduler.Store's contract.
func (s *Store) DeleteSchedule(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM schedules WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgstore: delete schedule: %w", err)
	}
	return nil
}

func scanSchedule(sc rowScanner) (scheduler.Schedule, error) {
	var out scheduler.Schedule
	if err := sc.Scan(&out.ID, &out.Name, &out.Cron, &out.Enabled, &out.CreatedAt, &out.UpdatedAt); err != nil {
		return scheduler.Schedule{}, err
	}
	return out, nil
}
