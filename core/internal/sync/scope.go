// Package sync is the replication half of running NexusCore on more than one
// machine: which module_records rows leave a node, and which of the rows
// arriving from a peer that node keeps.
//
// It is the other half of core/internal/cluster (docs/ARCHITECTURE.md §7).
// Cluster says what this node is; this package says what that means for data.
// The two are separate packages because the vocabulary had to be settled and
// tested before anything depended on it across a network — see the cluster
// package comment.
//
// # Nothing here moves a row
//
// The replication itself is PostgreSQL logical replication, and the filtering
// is done by publication row filters (PostgreSQL 15 or newer). That is the
// whole design: a row that must not leave a node is not in the WAL stream any
// subscriber can ask for, rather than being fetched and then discarded by Go
// code that could have a bug in it. This package decides *what the filters
// say*, renders them as DDL, and hands them to something that can execute
// them — which is pgstore, because it is the package that has a driver.
//
// So there is no goroutine here, no connection, no retry loop and no poll. A
// Manager is built at startup, applied once, and read from afterwards. If a
// peer is unreachable, PostgreSQL's own apply worker is what retries; a Core
// that had opinions about that would be a second, weaker replication system
// running beside the real one.
//
// # The decision
//
// Every module_records row carries a Scope. A row replicates from node A to
// node B when:
//
//   - the scope is Global — B keeps it whatever modules B runs;
//   - the scope is ModuleMatch and B has that module_id enabled;
//   - or B's role is server+aggregate, which keeps everything that is allowed
//     to leave A at all.
//
// and never when the scope is LocalOnly, whatever B's role is.
//
// Replicates states exactly that, as one pure function over values, so the rule
// can be read and tested without a database. The DDL in ddl.go is that same
// rule expressed as publication row filters, and manager_test.go checks the two
// agree — a decision written twice is a decision that will eventually be
// written differently.
//
// # What this part deliberately does not do
//
// No multi-master and no automatic conflict resolution: one primary per table,
// explicit row filters, forward-only. Two nodes that both write the same
// primary key are not reconciled by anything here, and nothing here will
// pretend otherwise. Secrets are permanently out of scope (§7), and so are
// tasks — a task is a statement about work happening in *this* node's process,
// and a replicated "running" task from a node that is down is worse than no
// record at all.
package sync

import (
	"fmt"
	"strings"
)

// Scope is what a module_records row says about where it may go. The three
// values are a closed set for the reason cluster.Role and tasks.Status are, and
// with a sharper consequence than either: an unrecognized scope does not fail
// anywhere, it matches no publication row filter, so the row simply never
// replicates and nothing says why. The set is closed in Go, and
// deploy/migrations/0006_module_records_sync.sql closes it again in the schema
// so that a hand-written INSERT cannot open it.
type Scope string

const (
	// ScopeModuleMatch is a row that belongs to a module and goes wherever
	// that module runs: a node keeps it if that node has the row's module_id
	// in its own NEXUSCORE_MODULES. It is the default because it is what
	// "module data" already meant — the row is the module's, so it follows
	// the module.
	ScopeModuleMatch Scope = "module-match"

	// ScopeGlobal is a row every participating node keeps, whatever modules it
	// runs. It is for the rows whose value is that everyone can see them —
	// shared configuration a module publishes, a fact about the deployment
	// rather than about one machine's copy of a module.
	ScopeGlobal Scope = "global"

	// ScopeLocalOnly is a hard opt-out: the row never leaves the node that
	// wrote it, for any role, including server+aggregate.
	//
	// "Hard" is meant literally and is enforced one layer below this package.
	// A local-only row appears in no publication at all, so it is not in the
	// WAL stream a subscriber could ask for — a subscriber cannot receive one
	// by misconfiguration, by being given the wrong role, or by a bug in this
	// package, because there is nothing to receive.
	ScopeLocalOnly Scope = "local-only"
)

// Scopes is every valid Scope. Exported so an error message, a log line or an
// admin surface can list them without re-declaring the set — the same reason
// cluster.Roles and tasks.Statuses are.
var Scopes = []Scope{ScopeModuleMatch, ScopeGlobal, ScopeLocalOnly}

// DefaultScope is the scope a row written without one carries.
//
// Unlike cluster.DefaultRole, this default is not the least privileged of the
// three — ScopeLocalOnly is. That is deliberate and it is the opposite call,
// for a reason the role default does not have: a role is a claim about a
// machine, and guessing it wrong loses data nobody kept. A scope is a
// description of a row that some module already wrote, under the assumption
// that module data belongs to its module. Defaulting those to local-only would
// not be cautious, it would silently switch off the feature for every existing
// row and every module that has not been changed to ask for anything. A module
// that wants a row to stay put says so.
const DefaultScope = ScopeModuleMatch

// Valid reports whether s is one of the three scopes. The zero value is not one
// of them, for the reason cluster.Role's zero value is not a role: an unset
// scope must not be a claim about a row.
func (s Scope) Valid() bool {
	switch s {
	case ScopeModuleMatch, ScopeGlobal, ScopeLocalOnly:
		return true
	}
	return false
}

// String makes Scope printable in a log line without a conversion at every call
// site.
func (s Scope) String() string { return string(s) }

// ParseScope turns a stored or configured string into a Scope, refusing
// anything that is not one of the three.
//
// The empty string is DefaultScope rather than an error, which is the one place
// this type is more forgiving than cluster.ParseRole. The difference is where
// the value comes from: a role is typed by an operator, so silence means "not
// configured" and guessing is how a server becomes a client. A scope is read
// back off a row, and a row written before this column existed genuinely has no
// scope — the migration's DEFAULT gives those 'module-match', and this agrees
// with the migration rather than treating the same row as valid in SQL and
// invalid in Go.
//
// Surrounding whitespace and letter case are tolerated for cluster.ParseRole's
// reason: they are typing, not meaning. Synonyms are not — "local", "private"
// and "node-only" are all refused, because a second name for a scope is a
// second vocabulary and the closed set exists so there is only one.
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
