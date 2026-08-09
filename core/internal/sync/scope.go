// Package sync is the replication half of running NexusCore on more than one
// machine: which module_records rows leave a node, and which of the rows
// arriving from a peer that node keeps.
//
// It is the other half of core/internal/cluster (docs/ARCHITECTURE.md §7):
// cluster says what this node is, this says what that means for data.
//
// # Nothing here moves a row
//
// Replication is PostgreSQL logical replication and the filtering is done by
// publication row filters (PostgreSQL 15+). A row that must not leave a node is
// not in the WAL stream any subscriber can ask for, rather than being fetched
// and discarded by Go code that could have a bug in it. This package decides
// what the filters say and renders them as DDL; pgstore executes them, because
// pgstore is what has a driver.
//
// So: no goroutine, no connection, no retry loop, no poll. A Manager is built at
// startup, applied once, and read from. An unreachable peer is PostgreSQL's own
// apply worker to retry — a Core with opinions about that would be a second,
// weaker replication system beside the real one.
//
// # The decision
//
// A row replicates from node A to node B when its scope is Global, or its scope
// is ModuleMatch and B runs that module, or B is server+aggregate — and never
// when the scope is LocalOnly, whatever B's role is.
//
// Replicates states that as one pure function over values, so it can be tested
// without a database. ddl.go expresses the same rule as row filters and
// manager_test.go checks the two agree: a decision written twice is one that
// will eventually be written differently.
//
// # Deliberately absent
//
// No multi-master, no conflict resolution: one primary per table, forward-only.
// Secrets are permanently out of scope (§7), and so are tasks — a task is a
// statement about work in *this* node's process, and a replicated "running"
// task from a node that is down is worse than no record.
package sync

import (
	"fmt"
	"strings"
)

// Scope is what a module_records row says about where it may go.
//
// A closed set, like cluster.Role and tasks.Status, and with a sharper
// consequence than either: an unrecognized scope fails nowhere, it matches no
// row filter, so the row never replicates and nothing says why. Closed in Go,
// and closed again in the schema by 0006_module_records_sync.sql so a
// hand-written INSERT cannot open it.
type Scope string

const (
	// ScopeModuleMatch belongs to a module and goes wherever that module runs.
	// The default, because it is what "module data" already meant.
	ScopeModuleMatch Scope = "module-match"

	// ScopeGlobal is kept by every participating node whatever it runs: a fact
	// about the deployment rather than about one machine's copy of a module.
	ScopeGlobal Scope = "global"

	// ScopeLocalOnly never leaves the node that wrote it, for any role,
	// including server+aggregate.
	//
	// Enforced one layer below this package: such a row appears in no
	// publication, so a subscriber cannot receive one by misconfiguration, by
	// being given the wrong role, or by a bug in this package. There is nothing
	// to receive.
	ScopeLocalOnly Scope = "local-only"
)

// Scopes is every valid Scope, exported so an error or an admin surface can
// list them without re-declaring the set.
var Scopes = []Scope{ScopeModuleMatch, ScopeGlobal, ScopeLocalOnly}

// DefaultScope is the scope a row written without one carries.
//
// Not the least privileged of the three — ScopeLocalOnly is — and that is the
// opposite call to cluster.DefaultRole on purpose. A role is a claim an
// operator makes about a machine. A scope describes a row some module already
// wrote, under the assumption that module data belongs to its module;
// defaulting those to local-only would silently switch the feature off for
// every existing row. A module that wants a row to stay put says so.
const DefaultScope = ScopeModuleMatch

// Valid reports whether s is one of the three. The zero value is not: an unset
// scope must not be a claim about a row.
func (s Scope) Valid() bool {
	switch s {
	case ScopeModuleMatch, ScopeGlobal, ScopeLocalOnly:
		return true
	}
	return false
}

func (s Scope) String() string { return string(s) }

// ParseScope turns a stored or configured string into a Scope.
//
// The empty string is DefaultScope rather than an error — the one place this is
// more forgiving than cluster.ParseRole, because of where the value comes from.
// A role is typed by an operator, so silence means "not configured". A scope is
// read back off a row, and a row written before this column existed genuinely
// has no scope; the migration's DEFAULT gives those 'module-match', and this
// agrees with the migration rather than calling the same row valid in SQL and
// invalid in Go.
//
// Case and surrounding whitespace are typing, not meaning, so both are
// tolerated. Synonyms are not: "local", "private" and "node-only" are refused,
// because a second name for a scope is a second vocabulary.
func ParseScope(s string) (Scope, error) {
	v := Scope(strings.ToLower(strings.TrimSpace(s)))
	if v == "" {
		return DefaultScope, nil
	}
	if !v.Valid() {
		return "", fmt.Errorf("sync: unknown sync_scope %q (want one of %s)", s, scopeList())
	}
	return v, nil
}

func scopeList() string {
	out := make([]string, 0, len(Scopes))
	for _, s := range Scopes {
		out = append(out, string(s))
	}
	return strings.Join(out, ", ")
}
