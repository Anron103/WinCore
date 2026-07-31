package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nexuscore/core/internal/workflows"
)

var _ workflows.Store = (*Store)(nil) // compile-time check: Store satisfies the workflow engine's own store

// Workflow persistence lives in the workflows and workflow_runs tables
// (deploy/migrations/0007_workflows.sql). As with everything before it, Open
// does not create them — running the migration stays a deliberate operator
// step, and a Core started with NEXUSCORE_WORKFLOWS_ENABLED against a database
// without them fails its first load rather than creating them behind your back.
//
// Two column names differ from the Go field names, both for 0003_rules.sql's
// reason: trigger_field/trigger_value hold Workflow.TriggerField and
// TriggerEquals, because "value" and "equals" read as keywords in a query.
// trigger_topic rather than "trigger" because TRIGGER is a reserved word in
// PostgreSQL, and a column that has to be quoted is a column someone forgets to
// quote.

const workflowColumns = `id, name, trigger_topic, trigger_field, trigger_value, steps, enabled, created_at, updated_at`

const runColumns = `id, workflow_id, trigger_event_id, status, step, step_count, COALESCE(error, ''), created_at, updated_at`

// CreateWorkflow validates w and inserts it. When w.ID or the timestamps are
// zero, Postgres assigns them (gen_random_uuid() / now()), matching memstore;
// either way the stored row is returned via RETURNING.
func (s *Store) CreateWorkflow(ctx context.Context, w workflows.Workflow) (workflows.Workflow, error) {
	if err := w.Validate(); err != nil {
		return workflows.Workflow{}, err
	}
	w = w.Normalize()

	steps, err := json.Marshal(w.Steps)
	if err != nil {
		return workflows.Workflow{}, fmt.Errorf("pgstore: create workflow: encoding steps: %w", err)
	}

	cols := []string{"name", "trigger_topic", "trigger_field", "trigger_value", "steps", "enabled"}
	args := []any{w.Name, w.Trigger, w.TriggerField, w.TriggerEquals, steps, w.Enabled}
	if w.ID != "" {
		cols = append([]string{"id"}, cols...)
		args = append([]any{w.ID}, args...)
	}
	if !w.CreatedAt.IsZero() {
		cols = append(cols, "created_at", "updated_at")
		args = append(args, w.CreatedAt, w.CreatedAt)
	}

	placeholders := make([]string, len(args))
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf(`INSERT INTO workflows (%s) VALUES (%s) RETURNING %s`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "), workflowColumns)

	out, err := scanWorkflow(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		return workflows.Workflow{}, fmt.Errorf("pgstore: create workflow: %w", err)
	}
	return out, nil
}

// ListWorkflows returns every workflow, oldest first — enabled and disabled
// alike, as workflows.Definitions documents.
func (s *Store) ListWorkflows(ctx context.Context) ([]workflows.Workflow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+workflowColumns+` FROM workflows ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list workflows: %w", err)
	}
	defer rows.Close()

	var out []workflows.Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, fmt.Errorf("pgstore: scan workflow: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list workflows: %w", err)
	}
	return out, nil
}

// GetWorkflow returns one workflow by id, or workflows.ErrNotFound.
func (s *Store) GetWorkflow(ctx context.Context, id string) (workflows.Workflow, error) {
	out, err := scanWorkflow(s.db.QueryRowContext(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return workflows.Workflow{}, fmt.Errorf("%w: workflow %s", workflows.ErrNotFound, id)
	}
	if err != nil {
		return workflows.Workflow{}, fmt.Errorf("pgstore: get workflow: %w", err)
	}
	return out, nil
}

// UpdateWorkflow replaces the stored workflow with w.ID and bumps updated_at.
// It returns workflows.ErrNotFound when there is no such workflow, so a caller
// can tell "nothing changed" from "the write failed" — which an UPDATE
// affecting zero rows does not say on its own.
func (s *Store) UpdateWorkflow(ctx context.Context, w workflows.Workflow) (workflows.Workflow, error) {
	if err := w.Validate(); err != nil {
		return workflows.Workflow{}, err
	}
	if w.ID == "" {
		return workflows.Workflow{}, fmt.Errorf("pgstore: update workflow: id is required")
	}
	w = w.Normalize()

	steps, err := json.Marshal(w.Steps)
	if err != nil {
		return workflows.Workflow{}, fmt.Errorf("pgstore: update workflow: encoding steps: %w", err)
	}

	out, err := scanWorkflow(s.db.QueryRowContext(ctx,
		`UPDATE workflows
		    SET name = $2, trigger_topic = $3, trigger_field = $4, trigger_value = $5,
		        steps = $6, enabled = $7, updated_at = $8
		  WHERE id = $1
		RETURNING `+workflowColumns,
		w.ID, w.Name, w.Trigger, w.TriggerField, w.TriggerEquals, steps, w.Enabled, time.Now().UTC(),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return workflows.Workflow{}, fmt.Errorf("%w: workflow %s", workflows.ErrNotFound, w.ID)
	}
	if err != nil {
		return workflows.Workflow{}, fmt.Errorf("pgstore: update workflow: %w", err)
	}
	return out, nil
}

// DeleteWorkflow removes the workflow with this id. Deleting one that isn't
// there is not an error, matching memstore and the interface's contract. Its
// runs are left in place — there is no foreign key and no cascade, because a
// run is a record of something that happened and deleting the configuration
// does not un-happen it.
func (s *Store) DeleteWorkflow(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM workflows WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgstore: delete workflow: %w", err)
	}
	return nil
}

// CreateRun validates r and inserts it.
func (s *Store) CreateRun(ctx context.Context, r workflows.Run) (workflows.Run, error) {
	if err := r.Validate(); err != nil {
		return workflows.Run{}, err
	}
	r = r.Normalize()

	cols := []string{"workflow_id", "trigger_event_id", "status", "step", "step_count", "error"}
	args := []any{r.WorkflowID, r.TriggerEventID, string(r.Status), r.Step, r.StepCount, nullIfEmpty(r.Error)}
	if r.ID != "" {
		cols = append([]string{"id"}, cols...)
		args = append([]any{r.ID}, args...)
	}
	if !r.CreatedAt.IsZero() {
		cols = append(cols, "created_at", "updated_at")
		args = append(args, r.CreatedAt, r.CreatedAt)
	}

	placeholders := make([]string, len(args))
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf(`INSERT INTO workflow_runs (%s) VALUES (%s) RETURNING %s`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "), runColumns)

	out, err := scanRun(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		return workflows.Run{}, fmt.Errorf("pgstore: create run: %w", err)
	}
	return out, nil
}

// UpdateRun moves one run to status and step and bumps updated_at.
//
// The error message is normalized in Go rather than in SQL (cleared unless the
// status is failed, truncated when long) so both backends apply exactly one
// rule, written once — tasks' argument, and the reason Run.Normalize exists.
func (s *Store) UpdateRun(ctx context.Context, id string, status workflows.RunStatus, step int, errMsg string) (workflows.Run, error) {
	if !status.Valid() {
		return workflows.Run{}, fmt.Errorf("pgstore: update run: unknown status %q", status)
	}
	if id == "" {
		return workflows.Run{}, fmt.Errorf("pgstore: update run: id is required")
	}
	if step < 0 {
		return workflows.Run{}, fmt.Errorf("pgstore: update run: step must not be negative, got %d", step)
	}
	normalized := workflows.Run{Status: status, Error: errMsg}.Normalize()

	out, err := scanRun(s.db.QueryRowContext(ctx,
		`UPDATE workflow_runs
		    SET status = $2, step = $3, error = $4, updated_at = $5
		  WHERE id = $1
		RETURNING `+runColumns,
		id, string(status), step, nullIfEmpty(normalized.Error), time.Now().UTC(),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return workflows.Run{}, fmt.Errorf("%w: run %s", workflows.ErrNotFound, id)
	}
	if err != nil {
		return workflows.Run{}, fmt.Errorf("pgstore: update run: %w", err)
	}
	return out, nil
}

// GetRun returns one run by id, or workflows.ErrNotFound.
func (s *Store) GetRun(ctx context.Context, id string) (workflows.Run, error) {
	out, err := scanRun(s.db.QueryRowContext(ctx,
		`SELECT `+runColumns+` FROM workflow_runs WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return workflows.Run{}, fmt.Errorf("%w: run %s", workflows.ErrNotFound, id)
	}
	if err != nil {
		return workflows.Run{}, fmt.Errorf("pgstore: get run: %w", err)
	}
	return out, nil
}

// ListRuns returns the runs matching f, newest first — by updated_at, as
// workflows.Runs documents and as memstore does.
func (s *Store) ListRuns(ctx context.Context, f workflows.RunFilter) ([]workflows.Run, error) {
	query := `SELECT ` + runColumns + ` FROM workflow_runs`
	var (
		where []string
		args  []any
	)
	if f.WorkflowID != "" {
		args = append(args, f.WorkflowID)
		where = append(where, fmt.Sprintf("workflow_id = $%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, string(f.Status))
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	// id breaks the tie so a page is stable when two runs share a timestamp,
	// which they do: a create and its first step update can land in the same
	// millisecond.
	query += ` ORDER BY updated_at DESC, id DESC`
	if f.Limit > 0 {
		args = append(args, f.Limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list runs: %w", err)
	}
	defer rows.Close()

	var out []workflows.Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("pgstore: scan run: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list runs: %w", err)
	}
	return out, nil
}

// AbandonRunningRuns fails every run still marked running and reports how many
// it changed.
//
// One statement rather than a select-then-update loop: this runs at startup,
// and the set it is closing out is by definition rows nobody is touching, but a
// single UPDATE is also the only version that cannot half-finish if the process
// is interrupted again while doing it. The partial index in 0007 exists for
// this WHERE clause.
func (s *Store) AbandonRunningRuns(ctx context.Context, reason string) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE workflow_runs
		    SET status = $1, error = $2, updated_at = $3
		  WHERE status = $4`,
		string(workflows.RunFailed), nullIfEmpty(reason), time.Now().UTC(), string(workflows.RunRunning),
	)
	if err != nil {
		return 0, fmt.Errorf("pgstore: abandon running runs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		// The driver knows how many rows it changed; if it ever cannot say, the
		// update still happened and reporting zero would be a lie about the
		// only number this returns.
		return 0, fmt.Errorf("pgstore: abandon running runs: counting the rows changed: %w", err)
	}
	return int(n), nil
}

func scanWorkflow(sc rowScanner) (workflows.Workflow, error) {
	var (
		w     workflows.Workflow
		steps []byte
	)
	err := sc.Scan(
		&w.ID, &w.Name, &w.Trigger, &w.TriggerField, &w.TriggerEquals,
		&steps, &w.Enabled, &w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		return workflows.Workflow{}, err
	}
	if len(steps) > 0 {
		if err := json.Unmarshal(steps, &w.Steps); err != nil {
			// Named, because the row is readable and the steps are not — an
			// operator who hand-wrote this JSON needs to know which workflow to
			// look at, and the engine's Reload will otherwise only be able to
			// say that a list failed.
			return workflows.Workflow{}, fmt.Errorf("decoding steps of workflow %s: %w", w.ID, err)
		}
	}
	return w, nil
}

func scanRun(sc rowScanner) (workflows.Run, error) {
	var (
		r      workflows.Run
		status string
	)
	err := sc.Scan(
		&r.ID, &r.WorkflowID, &r.TriggerEventID, &status,
		&r.Step, &r.StepCount, &r.Error, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return workflows.Run{}, err
	}
	r.Status = workflows.RunStatus(status)
	return r, nil
}
