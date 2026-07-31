package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"nexuscore/core/internal/rules"
)

var _ rules.Store = (*Store)(nil) // compile-time check: Store satisfies the rule engine's own store

// Rule persistence lives in the rules table (deploy/migrations/0003_rules.sql).
// As with events and records, Open does not create it — running the migration
// stays a deliberate operator step.
//
// The column names differ from the Go field names in one place: Rule.Field and
// Rule.Equals are stored as match_field and match_value, because "field" and
// "equals" both read as SQL keywords in a query and a column you have to quote
// is a column someone will forget to quote.

const ruleColumns = `id, name, topic, match_field, match_value, action_kind, action_topic, action_module, enabled, created_at, updated_at`

// CreateRule validates r and inserts it. When r.ID or the timestamps are zero,
// Postgres assigns them (gen_random_uuid() / now()), matching memstore; either
// way the stored row is returned via RETURNING.
func (s *Store) CreateRule(ctx context.Context, r rules.Rule) (rules.Rule, error) {
	if err := r.Validate(); err != nil {
		return rules.Rule{}, err
	}

	cols := []string{"name", "topic", "match_field", "match_value", "action_kind", "action_topic", "action_module", "enabled"}
	args := []any{r.Name, r.Topic, r.Field, r.Equals, string(r.Action.Kind), r.Action.Topic, r.Action.Module, r.Enabled}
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
	query := fmt.Sprintf(`INSERT INTO rules (%s) VALUES (%s) RETURNING %s`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "), ruleColumns)

	out, err := scanRule(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		return rules.Rule{}, fmt.Errorf("pgstore: create rule: %w", err)
	}
	return out, nil
}

// ListRules returns every rule, oldest first — enabled and disabled alike, as
// rules.Store documents.
func (s *Store) ListRules(ctx context.Context) ([]rules.Rule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+ruleColumns+` FROM rules ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list rules: %w", err)
	}
	defer rows.Close()

	var out []rules.Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, fmt.Errorf("pgstore: scan rule: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list rules: %w", err)
	}
	return out, nil
}

// UpdateRule replaces the stored rule with r.ID and bumps updated_at. It
// returns rules.ErrNotFound when there is no such rule, so a caller can tell
// "nothing changed" from "the write failed" — which an UPDATE affecting zero
// rows does not say on its own.
func (s *Store) UpdateRule(ctx context.Context, r rules.Rule) (rules.Rule, error) {
	if err := r.Validate(); err != nil {
		return rules.Rule{}, err
	}
	if r.ID == "" {
		return rules.Rule{}, fmt.Errorf("pgstore: update rule: id is required")
	}

	out, err := scanRule(s.db.QueryRowContext(ctx,
		`UPDATE rules
		    SET name = $2, topic = $3, match_field = $4, match_value = $5,
		        action_kind = $6, action_topic = $7, action_module = $8,
		        enabled = $9, updated_at = $10
		  WHERE id = $1
		RETURNING `+ruleColumns,
		r.ID, r.Name, r.Topic, r.Field, r.Equals,
		string(r.Action.Kind), r.Action.Topic, r.Action.Module,
		r.Enabled, time.Now().UTC(),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return rules.Rule{}, fmt.Errorf("%w: %s", rules.ErrNotFound, r.ID)
	}
	if err != nil {
		return rules.Rule{}, fmt.Errorf("pgstore: update rule: %w", err)
	}
	return out, nil
}

// DeleteRule removes the rule with this id. Deleting one that isn't there is
// not an error, matching memstore and rules.Store's contract.
func (s *Store) DeleteRule(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM rules WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgstore: delete rule: %w", err)
	}
	return nil
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows, so one scanRule
// serves the single-row RETURNING paths and the list path alike.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanRule(sc rowScanner) (rules.Rule, error) {
	var (
		r    rules.Rule
		kind string
	)
	err := sc.Scan(
		&r.ID, &r.Name, &r.Topic, &r.Field, &r.Equals,
		&kind, &r.Action.Topic, &r.Action.Module,
		&r.Enabled, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return rules.Rule{}, err
	}
	r.Action.Kind = rules.ActionKind(kind)
	return r, nil
}
