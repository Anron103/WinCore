// Package pgstore is NexusCore's PostgreSQL-backed store.Store
// implementation. It is a separate Go module, on purpose (see this
// repo's README, "About pgstore"): a real Postgres driver and network
// access to fetch it are the only things the base Core needs that
// aren't in the standard library, and the base Core should never
// require either by default. main.go only imports this package when
// NEXUSCORE_DATABASE_URL is actually set.
//
// Driver note: this uses database/sql with lib/pq rather than pgx.
// pgx is the more actively developed driver and a perfectly reasonable
// choice — the reason it isn't this one is specific to the sandbox this
// package was built and verified in: pgx's dependency graph pulls in a
// test-only chain (pgservicefile -> testify -> yaml.v3 -> check.v1) that
// needs several gopkg.in hosts a restricted network egress allowlist
// doesn't include, whereas lib/pq has zero third-party dependencies and
// built cleanly first try. On a machine with normal internet access this
// isn't a real constraint either way — swapping the driver later is a
// contained change: only this file and go.mod would need to change, since
// nothing outside this package touches database/sql or lib/pq directly.
package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"

	_ "github.com/lib/pq"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store"
)

// Store is a *sql.DB-backed store.Store. Construct one with Open.
type Store struct {
	db *sql.DB
}

var _ store.Store = (*Store)(nil) // compile-time check: Store satisfies the Core's Store interface

// Open connects to databaseURL, verifies the connection with a real ping
// (a malformed DSN or an unreachable server should fail here, at
// startup, not on the first request), and returns a ready-to-use Store.
// databaseURL is a standard Postgres connection string, e.g.
// "postgres://user:pass@localhost:5432/nexuscore?sslmode=disable".
//
// Run deploy/migrations/0001_init.sql against the target database before
// calling Open — Open does not run migrations itself, so schema changes
// stay a deliberate, reviewable step rather than something that happens
// implicitly on every restart.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("pgstore: open: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("pgstore: ping: %w", err)
	}
	return &Store{db: db}, nil
}

// Unreachable reports whether err — from Open, or from anything else here that
// dials a database — means no server was ever reached.
//
// It separates "could not run" from "did not hold", which are different
// verdicts and belong in different places. A caller that never reached a
// database has learned nothing about it and should say so; a caller that
// reached one and was then refused has a finding. Conflating them files a
// database nobody started as a defect in the code, and that costs an hour every
// time — it is the mechanism behind KB-60 and behind synccheck's two-node SKIP.
//
// The test is *net.OpError, not a substring of the message. Connection-refused
// reads differently on every platform — Windows says "connectex: No connection
// could be made because the target machine actively refused it", Linux says
// "connect: connection refused" — so a check that greps for one behaves
// differently depending on who runs it. syscall.ECONNREFUSED is no better:
// Windows does not return it (golang/go#45621), so that spelling passes on a
// Linux CI box and quietly stops working on the machine this ships to. A dial
// that never completed is a type, so ask the type.
//
// Op matters as much as the type, and this is the part that is easy to miss. A
// server that accepts the connection and then drops it mid-handshake fails with
// the same *net.OpError carrying Op "read" — something *is* listening there, so
// that is a finding and must not be reported as "nothing answered". Only Op
// "dial" means the connection was never established at all, and it covers
// refused, DNS failure and timeout alike.
func Unreachable(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

// Close releases the underlying connection pool. Call it once, during
// Core shutdown.
func (s *Store) Close() error {
	return s.db.Close()
}

// SaveEvent persists evt. ON CONFLICT DO NOTHING makes SaveEvent
// idempotent on evt.ID, which matters once modules and the Sync Manager
// (docs/ARCHITECTURE.md §7) can both attempt to write the same
// event during a retry or a re-sync.
func (s *Store) SaveEvent(ctx context.Context, evt eventbus.Event) error {
	payload := evt.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO events (id, topic, source, payload, created_at)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (id) DO NOTHING`,
		evt.ID, evt.Topic, evt.Source, payload, evt.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("pgstore: save event: %w", err)
	}
	return nil
}

// ListEvents returns up to limit of the most recently saved events,
// newest first. limit <= 0 means "no limit," matching store.Store and
// memstore's documented behavior exactly, so main.go can swap one Store
// implementation for the other with no other code changes.
func (s *Store) ListEvents(ctx context.Context, limit int) ([]eventbus.Event, error) {
	// ", id DESC" is the tiebreak, not decoration: created_at alone is not
	// unique — a burst of events in one clock tick shares a timestamp to the
	// last digit — so a LIMIT returned an arbitrary subset, different on
	// identical consecutive calls and different again from memstore's answer.
	query := `SELECT id, topic, source, payload, created_at FROM events ORDER BY created_at DESC, id DESC`
	var args []any
	if limit > 0 {
		query += ` LIMIT $1`
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list events: %w", err)
	}
	defer rows.Close()

	var out []eventbus.Event
	for rows.Next() {
		var evt eventbus.Event
		if err := rows.Scan(&evt.ID, &evt.Topic, &evt.Source, &evt.Payload, &evt.CreatedAt); err != nil {
			return nil, fmt.Errorf("pgstore: scan event: %w", err)
		}
		out = append(out, evt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list events: %w", err)
	}
	return out, nil
}

// SaveRecord persists rec into module_records. When rec.ID / rec.CreatedAt are
// zero, Postgres assigns them (gen_random_uuid() / now(), per
// deploy/migrations/0002_module_records.sql), matching memstore's behavior;
// either way the stored row is returned via RETURNING so the caller sees the
// assigned id and timestamp.
//
// sync_scope and updated_at (deploy/migrations/0006_module_records_sync.sql)
// are handled the same way: an unset scope is left to the column's DEFAULT
// rather than written as a literal here, so there is one place that decides
// what "not stated" means. updated_at is set by this function rather than by a
// trigger, for the reason tasks.updated_at is — one writer of a timestamp
// cannot disagree with itself.
func (s *Store) SaveRecord(ctx context.Context, rec store.Record) (store.Record, error) {
	payload := rec.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}

	cols := []string{"module_id", "record_type", "payload"}
	args := []any{rec.ModuleID, rec.RecordType, payload}
	if rec.ID != "" {
		cols = append([]string{"id"}, cols...)
		args = append([]any{rec.ID}, args...)
	}
	if rec.SyncScope != "" {
		cols = append(cols, "sync_scope")
		args = append(args, rec.SyncScope)
	}
	if !rec.CreatedAt.IsZero() {
		cols = append(cols, "created_at")
		args = append(args, rec.CreatedAt)
	}
	if !rec.UpdatedAt.IsZero() {
		cols = append(cols, "updated_at")
		args = append(args, rec.UpdatedAt)
	}
	placeholders := make([]string, len(args))
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf(
		`INSERT INTO module_records (%s) VALUES (%s) RETURNING id, sync_scope, created_at, updated_at`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "),
	)
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&rec.ID, &rec.SyncScope, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
		return store.Record{}, fmt.Errorf("pgstore: save record: %w", err)
	}
	rec.Payload = payload
	return rec, nil
}

// ListRecords returns up to limit of module_records for moduleID, newest first,
// optionally filtered by recordType. limit <= 0 means "no limit," matching
// store.Store and memstore exactly.
func (s *Store) ListRecords(ctx context.Context, moduleID, recordType string, limit int) ([]store.Record, error) {
	query := `SELECT id, module_id, record_type, payload, sync_scope, created_at, updated_at FROM module_records WHERE module_id = $1`
	args := []any{moduleID}
	if recordType != "" {
		query += fmt.Sprintf(" AND record_type = $%d", len(args)+1)
		args = append(args, recordType)
	}
	query += ` ORDER BY created_at DESC, id DESC` // the event listing's tiebreak, same reason
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT $%d", len(args)+1)
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("pgstore: list records: %w", err)
	}
	defer rows.Close()

	var out []store.Record
	for rows.Next() {
		var rec store.Record
		if err := rows.Scan(&rec.ID, &rec.ModuleID, &rec.RecordType, &rec.Payload,
			&rec.SyncScope, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("pgstore: scan record: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: list records: %w", err)
	}
	return out, nil
}
