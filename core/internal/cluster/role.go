// Package cluster is the membership half of running NexusCore on more than one
// machine: what part this node plays, and which other Cores it knows about.
//
// It is deliberately only that half. Nothing here dials anything, and nothing
// here replicates anything — that is the Sync Manager's work
// (docs/ARCHITECTURE.md §7), which needs a second real node to test against.
// What can be built and proved with one node is the state that work will read:
// a validated Role, a list of peers parsed from configuration, and one place
// that holds both.
//
// Everything here is read once, at startup, from the environment. Changing a
// node's role means restarting it, and that is a decision rather than a gap:
// this system's multi-node behaviour is config-driven on purpose, so there is
// no live renegotiation to race with, no split brain to resolve, and no state
// machine that can disagree with the operator's intent. The cost is a restart;
// what it buys is that "what is this node?" has exactly one answer, and it is
// the one somebody wrote down.
//
// A Manager is therefore immutable after New. That is the same fact as the
// paragraph above, expressed in the type: there is no setter, so the read-only
// accessors are safe from any goroutine without a mutex, and a caller that
// wants a different role restarts the process instead of talking this one out
// of its configuration.
package cluster

import (
	"fmt"
	"strings"
)

// Role is the part this node plays in a multi-node deployment. The three
// values are a closed set for the reason tasks.Status is: a node that could
// invent a role would make "which machine is holding the shared state" a
// question you can only answer by knowing every node's private vocabulary,
// which is the thing a shared membership record exists to avoid.
type Role string

const (
	// RoleClientOnly is a Core that runs modules for the person sitting at it
	// and keeps nothing on anyone else's behalf. It is the default because it
	// is the deployment that needs no second machine to be correct — a laptop
	// that is sometimes on the network is a client, not half a server.
	RoleClientOnly Role = "client-only"

	// RoleServer is a Core that other nodes are expected to reach: the
	// always-on box, typically headless (docs/ARCHITECTURE.md §6 — it is the
	// machine with no desktop session and therefore no OS keyring).
	RoleServer Role = "server"

	// RoleServerAggregate is a server that additionally holds the merged view
	// of what the other nodes have. The distinction from RoleServer only
	// starts to *do* anything in Part M, where it answers "whose copy wins";
	// it exists here because that answer must be configuration an operator
	// chose, not a fight the nodes have among themselves at 3am.
	RoleServerAggregate Role = "server+aggregate"
)

// Roles is every valid Role. Exported so an error message, a log line or an
// admin surface can list them without re-declaring the set — the same reason
// tasks.Statuses is exported.
var Roles = []Role{RoleClientOnly, RoleServer, RoleServerAggregate}

// DefaultRole is what a Core is when nothing says otherwise.
//
// The default is the *least* privileged of the three on purpose: a node that
// silently believed it was a server would be one whose absence other nodes
// eventually notice, and a wrong default that only shows up as someone else's
// missing data is the worst kind. A machine that should serve says so.
const DefaultRole = RoleClientOnly

// Valid reports whether r is one of the three roles. The zero value is not one
// of them: an unset role must not be a claim about the machine, which is the
// same call config.getBool makes for NEXUSCORE_RULES_ENABLED=yes.
func (r Role) Valid() bool {
	switch r {
	case RoleClientOnly, RoleServer, RoleServerAggregate:
		return true
	}
	return false
}

// String makes Role printable in a log line without a conversion at every call
// site.
func (r Role) String() string { return string(r) }

// ParseRole turns a configured string into a Role, refusing anything that is
// not one of the three.
//
// Surrounding whitespace and letter case are tolerated because they are typing,
// not meaning: NEXUSCORE_ROLE=" Server " is unambiguous. Synonyms are not
// tolerated — "aggregate" and "primary" are not accepted for
// server+aggregate — because a second name for a role is a second vocabulary,
// and the point of the closed set is that there is only one.
//
// An unrecognized value is an error rather than a fallback to the default, for
// the fail-fast reason main.go refuses an unreachable NEXUSCORE_DATABASE_URL:
// a typo that quietly demotes a server to a client is a failure nobody sees
// until they go looking for data that was never kept.
func ParseRole(s string) (Role, error) {
	r := Role(strings.ToLower(strings.TrimSpace(s)))
	if r == "" {
		return "", fmt.Errorf("cluster: role is required (one of %s)", roleList())
	}
	if !r.Valid() {
		return "", fmt.Errorf("cluster: unknown role %q (want one of %s)", s, roleList())
	}
	return r, nil
}

func roleList() string {
	out := make([]string, 0, len(Roles))
	for _, r := range Roles {
		out = append(out, string(r))
	}
	return strings.Join(out, ", ")
}
