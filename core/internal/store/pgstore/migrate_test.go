package pgstore

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

// TestMigrateRefusesAnEmptyFS covers the one branch of Migrate that can be
// reached without a database, and it is the branch that matters most when it
// fires: a binary whose migrations did not get embedded.
//
// The failure that branch prevents is a quiet one. Without it, an empty file
// set is an empty loop, Migrate returns no error, and `nexuscore setup` prints
// "0 applied" and then PASS — telling an operator their schema is ready on a
// database with no tables in it. The next thing they see is Core failing at
// boot naming a migration file, which is the exact experience KB-16 exists to
// end. So the message says it is a build problem, because that is the only
// thing that can cause it and it is not something the operator can fix by
// touching their database.
func TestMigrateRefusesAnEmptyFS(t *testing.T) {
	// No database is dialled: the file set is checked first, on purpose, so
	// this failure does not need a working connection to be reported.
	_, err := Migrate(context.Background(), "postgres://nobody@127.0.0.1:1/none", fstest.MapFS{})
	if err == nil {
		t.Fatal("Migrate accepted an empty migration set; a setup run would report success against a database with no tables")
	}
	if !strings.Contains(err.Error(), "build problem") {
		t.Fatalf("the error does not tell the operator this is a build problem, so they will look at their database: %v", err)
	}
}

// TestMigrateIgnoresNonSQL holds the glob: the embedded directory also contains
// migrations.go, and a package file executed as SQL would fail on its first
// line. This asserts the selection rather than the execution, which is the half
// that does not need PostgreSQL.
func TestMigrateIgnoresNonSQL(t *testing.T) {
	only := fstest.MapFS{
		"migrations.go": {Data: []byte("package migrations\n")},
		"README.md":     {Data: []byte("# not sql\n")},
	}
	_, err := Migrate(context.Background(), "postgres://nobody@127.0.0.1:1/none", only)
	if err == nil || !strings.Contains(err.Error(), "build problem") {
		t.Fatalf("a directory holding only non-SQL files should read as no migrations at all, got %v", err)
	}
}
