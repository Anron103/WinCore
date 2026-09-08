package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sort"
)

// Migrate applies every .sql file in fsys to databaseURL, in filename order,
// and returns the files it applied. It is what `nexuscore setup` calls, and it
// closes docs/KNOWN_BUGS.md KB-16.
//
// There is no schema_migrations table because every statement in these files is
// an IF NOT EXISTS or a REPLICA IDENTITY, so re-running the set is a no-op by
// construction — the property compose already relies on. A tracking table would
// not prevent a failure, it would add one: a row saying 0004 was applied
// against a database restored from an older backup makes the runner skip the
// migration that is actually missing, silently. deploy/migrations' own test
// fails the moment a file gains a bare CREATE or ALTER, which is the trigger to
// add the table with it.
//
// One transaction per file, so a file that fails halfway leaves none of itself
// applied — and not one across all seven, because a failure in 0007 rolling
// back 0001 teaches an operator to run migrations less often. Each file is
// atomic; the set is resumable because each file is idempotent. Nothing uses
// CREATE INDEX CONCURRENTLY, which PostgreSQL refuses inside a transaction
// block; the same test asserts that too.
func Migrate(ctx context.Context, databaseURL string, fsys fs.FS) ([]string, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, fmt.Errorf("pgstore: listing migrations: %w", err)
	}
	if len(names) == 0 {
		return nil, errors.New("pgstore: no .sql migrations were found, so this binary was built without its " +
			"schema and cannot create one — this is a build problem, not a database problem")
	}
	// Filename order is schema order: 0001 before 0002. The files are named for
	// that reason, so sorting them is reading their intent rather than imposing
	// one.
	sort.Strings(names)

	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("pgstore: open: %w", err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("pgstore: ping: %w", err)
	}

	var applied []string
	for _, name := range names {
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return applied, fmt.Errorf("pgstore: reading %s: %w", name, err)
		}
		// One Exec per file, with no arguments on purpose: lib/pq sends a
		// parameterless Exec down the simple query protocol (conn.Exec ->
		// simpleExec), and that is the protocol that accepts several
		// semicolon-separated statements in one message. Passing even one
		// argument would switch it to the extended protocol, which accepts
		// exactly one statement and would fail on every file here.
		if err := applyOne(ctx, db, string(body)); err != nil {
			return applied, fmt.Errorf("pgstore: applying %s: %w", name, err)
		}
		applied = append(applied, name)
	}
	return applied, nil
}

// applyOne runs one migration inside one transaction, rolling back if any
// statement in it fails.
func applyOne(ctx context.Context, db *sql.DB, body string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		// The rollback's own error is deliberately dropped: the caller needs to
		// see why the migration failed, and a rollback failure on a connection
		// that has already errored would replace that reason with a less useful
		// one. The transaction is released either way when the connection is.
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
