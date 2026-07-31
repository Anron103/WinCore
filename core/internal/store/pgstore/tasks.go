package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"nexuscore/core/internal/tasks"
)

var _ tasks.Store = (*Store)(nil) // compile-time check: Store satisfies the task store

// Task persistence lives in the tasks table (deploy/migrations/0005_tasks.sql).
// As with events, records, rules and schedules, Open does not create it —
// running the migration stays a deliberate operator step.
//
// Unlike 0004, a database missing this table does not stop Core booting:
// nothing loads tasks at startup, so the missing relation surfaces as an error
// on the first ReportTaskStatus a module makes and affects only that module.
// That difference is why task reporting has no NEXUSCORE_TASKS_ENABLED to go
// with NEXUSCORE_RULES_ENABLED and NEXUSCORE_SCHEDULER_ENABLED.

const taskColumns = `id, module_id, kind, status, COALESCE(error, ''), created_at, updated_at`

// CreateTask validates t and inserts it. When t.ID or the timestamps are zero,
// Postgres assigns them (gen_random_uuid() / now()), matching memstore; either
// way the stored row is returned via RETURNING.
func (s *Store) CreateTask(ctx context.Context, t tasks.Task) (tasks.Task, error) {
	if err := t.Validate(); err != nil {
		return tasks.Task{}, err
	}
	t = t.Normalize()

	cols := []string{"module_id", "kind", "status", "error"}
	args := []any{t.ModuleID, t.Kind, string(t.Status), nullIfEmpty(t.Error)}
	if t.ID != "" {
		cols = append([]string{"id"}, cols...)
		args = append([]any{t.ID}, args...)
	}
	if !t.CreatedAt.IsZero() {
		cols = append(cols, "created_at", "updated_at")
		args = append(args, t.CreatedAt, t.CreatedAt)
	}

	placeholders := make([]string, len(args))
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf(`INSERT INTO tasks (%s) VALUES (%s) RETURNING %s`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "), taskColumns)

	out, err := scanTask(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		return tasks.Task{}, fmt.Errorf("pgstore: create task: %w", err)
	}
	return out, nil
}

// UpdateTaskStatus moves one task to status and bumps updated_at. It returns
// tasks.ErrNotFound when there is no such task, so a caller can tell "nothing
// changed" from "the write failed" — which an UPDATE affecting zero rows does
// not say on its own.
//
// The error message is normalized in Go rather than in SQL (cleared unless the
// status is failed, truncated when long) so that both backends apply exactly
// one rule, written once.
func (s *Store) UpdateTaskStatus(ctx context.Context, id string, status tasks.Status, errMsg string) (tasks.Task, error) {
	if !status.Valid() {
		return tasks.Task{}, fmt.Errorf("pgstore: update task: unknown status %q", status)
	}
	if id == "" {
		return tasks.Task{}, fmt.Errorf("pgstore: update task: id is required")
	}
	normalized := tasks.Task{Status: status, Error: errMsg}.Normalize()

	out, err := scanTask(s.db.QueryRowContext(ctx,
		`UPDATE tasks
		    SET status = $2, error = $3, updated_at = $4
		  WHERE id = $1
		RETURNING `+taskColumns,
		id, string(status), nullIfEmpty(normalized.Error), time.Now().UTC(),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, fmt.Errorf("%w: %s", tasks.ErrNotFound, id)
	}
	if err != nil {
		return tasks.Task{}, fmt.Errorf("pgstore: update task: %w", err)
	}
	return out, nil
}

// GetTask returns one task by id, or tasks.ErrNotFound.
func (s *Store) GetTask(ctx context.Context, id string) (tasks.Task, error) {
	out, err := scanTask(s.db.QueryRowContext(ctx,
		`SELECT `+taskColumns+` FROM tasks WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, fmt.Errorf("%w: %s", tasks.ErrNotFound, id)
	}
	if err != nil {
		return tasks.Task{}, fmt.Errorf("pgstore: get task: %w", err)
	}
	return out, nil
}

// ListTasks returns the tasks matching f, newest first — by updated_at, as
// tasks.Store documents and as memstore does.
func (s *Store) ListTasks(ctx context.Context, f tasks.Filter) ([]tasks.Task, error) {
	query := `SELECT ` + taskColumns + ` FROM tasks`
	var (
		where []string
		args  []any
	)
	if f.ModuleID != "" {
		args = append(args, f.ModuleID)
		where = append(where, fmt.Sprintf("module_id = $%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, string(f.Status))
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	// id breaks the tie so a page is stable when two tasks share a timestamp —
	// which they do, because a create and its first status report can land in
	// the same millisecond.
	query += ` ORDER BY updated_at DESC, id DESC`
	if f.Limit > 0 {
		args = append(args, f.Limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list tasks: %w", err)
	}
	defer rows.Close()

	var out []tasks.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("pgstore: scan task: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list tasks: %w", err)
	}
	return out, nil
}

func scanTask(sc rowScanner) (tasks.Task, error) {
	var out tasks.Task
	var status string
	if err := sc.Scan(&out.ID, &out.ModuleID, &out.Kind, &status,
		&out.Error, &out.CreatedAt, &out.UpdatedAt); err != nil {
		return tasks.Task{}, err
	}
	out.Status = tasks.Status(status)
	return out, nil
}

// nullIfEmpty writes NULL rather than the empty string so that "failed with no
// message" and "not failed" are distinguishable rows, which a NOT NULL column
// defaulting to empty would flatten. Reads go through COALESCE, so the Go side
// never sees a NULL.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
