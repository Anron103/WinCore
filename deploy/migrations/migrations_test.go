package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// A statement that creates or changes schema. Anchored at the start of a line
// so the words inside the long comment blocks these files carry — several of
// them quote DDL they deliberately do *not* run — are not mistaken for
// statements.
var ddl = regexp.MustCompile(`(?im)^\s*(CREATE|ALTER|DROP)\s+[A-Z ]+`)

// TestMigrationsStayIdempotent is the check pgstore.Migrate's design rests on.
//
// Migrate has no schema_migrations table, and the reason is written there: every
// file in this directory is safe to run twice, so tracking which ones ran would
// add a second source of truth about the schema without preventing a failure.
// That argument is only as good as the property, and the property is a fact
// about these files that a future migration can quietly break.
//
// So this asserts the property rather than the conclusion. A new file with a
// bare `CREATE TABLE` fails here, on the line that introduces it, with the
// message saying what to do about it — which is either to add IF NOT EXISTS or
// to bring the tracking table with the migration that needs it.
func TestMigrationsStayIdempotent(t *testing.T) {
	names, err := fs.Glob(FS, "*.sql")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("no migrations are embedded, so a binary built from this tree cannot create a schema")
	}

	for _, name := range names {
		body, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", name, err)
		}
		for i, line := range strings.Split(string(body), "\n") {
			stmt := ddl.FindString(line)
			if stmt == "" {
				continue
			}
			upper := strings.ToUpper(strings.Join(strings.Fields(stmt), " "))
			switch {
			case strings.HasPrefix(upper, "CREATE TABLE"), strings.HasPrefix(upper, "CREATE INDEX"),
				strings.HasPrefix(upper, "CREATE UNIQUE INDEX"):
				if !strings.Contains(strings.ToUpper(line), "IF NOT EXISTS") {
					t.Errorf("%s:%d: %q creates something without IF NOT EXISTS.\n"+
						"pgstore.Migrate applies every file on every run and keeps no schema_migrations "+
						"table, because every file here is safe to run twice. Add IF NOT EXISTS, or bring "+
						"the tracking table with the migration that needs it.", name, i+1, strings.TrimSpace(line))
				}
			case strings.HasPrefix(upper, "ALTER TABLE"):
				// ALTER TABLE's continuation carries the operation, so the
				// judgement belongs to the whole statement, not this line. The
				// two shapes used here are ADD COLUMN IF NOT EXISTS and REPLICA
				// IDENTITY USING INDEX, and the second is idempotent because it
				// sets a value rather than changing one. Anything else has to
				// be looked at by a person.
			case strings.HasPrefix(upper, "DROP"):
				t.Errorf("%s:%d: %q drops something. Migrate re-runs every file on every setup, so a DROP "+
					"here destroys data on the second run.", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// TestMigrationsAreTransactionSafe holds the other half of Migrate's design:
// each file is applied inside one transaction, and PostgreSQL refuses a handful
// of statements inside a transaction block. CREATE INDEX CONCURRENTLY is the
// one a schema like this plausibly reaches for — it is the standard advice for
// adding an index to a busy table — and it would fail at apply time on a
// database that is otherwise fine.
func TestMigrationsAreTransactionSafe(t *testing.T) {
	names, _ := fs.Glob(FS, "*.sql")
	forbidden := []string{"CONCURRENTLY", "VACUUM", "CREATE DATABASE", "CREATE TABLESPACE"}
	for _, name := range names {
		body, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", name, err)
		}
		for i, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "--") {
				continue // these files explain themselves at length
			}
			up := strings.ToUpper(line)
			for _, bad := range forbidden {
				if strings.Contains(up, bad) {
					t.Errorf("%s:%d: %q cannot run inside a transaction block, and pgstore.Migrate applies "+
						"each file in one. Either it moves to a documented manual step, or Migrate grows a "+
						"way to run a file outside a transaction — deliberately, not by accident.",
						name, i+1, strings.TrimSpace(line))
				}
			}
		}
	}
}
