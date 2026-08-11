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
// # Why there is no schema_migrations table
//
// KB-16 proposed one, and the usual migration runner has one, because the usual
// migration is not safe to run twice. These are: all seven files were read
// before this was written, and every statement in them is `CREATE TABLE IF NOT
// EXISTS`, `CREATE INDEX IF NOT EXISTS`, `ADD COLUMN IF NOT EXISTS`, or
// `REPLICA IDENTITY USING INDEX`, which sets a value rather than changing one.
// Re-running the whole set is a no-op by construction — which is exactly the
// property docker-compose.dev.yml already relies on when it tells an operator
// to loop psql over the directory.
//
// A tracking table would therefore not prevent a failure; it would add one. It
// is a second source of truth about the schema, and the interesting way it
// breaks is that it disagrees with the database — a row saying 0004 was applied
// against a database restored from a backup taken before it. The runner then
// skips the migration that is actually missing, which is a worse failure than
// the one it was added to prevent, and it is silent.
//
// If a future migration is *not* idempotent, this stops being true and the
// tracking table has to arrive with it. That is the trigger to watch for, and
// it is why deploy/migrations' own test fails the moment a file gains a bare
// CREATE or ALTER — the check is on the property this depends on, not on the
// count of files, so it cannot be satisfied by updating a number.
//
// # Why one transaction per file, and not one for all of them
//
// Per file, because a migration that fails halfway must not leave half of
// itself applied — KB-16 names that as the edge to mitigate. Not one
// transaction across all seven, because then a failure in 0007 would roll back
// 0001, and an operator who has to re-run everything to retry one file learns
// to run migrations less often. Each file is atomic; the set is resumable
// because each file is idempotent.
//
// Every statement here is transaction-safe. Nothing uses CREATE INDEX
// CONCURRENTLY, which PostgreSQL refuses inside a transaction block — checked
// across the directory rather than assumed, and asserted by the same test.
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
