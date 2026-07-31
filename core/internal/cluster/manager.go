package cluster

import (
	"fmt"
	"strings"
	"time"
)

// Node is a Core this node knows about — itself excluded; a Manager holds its
// own role directly, and a node in its own peer list is the first thing that
// makes "how many nodes are there" wrong.
type Node struct {
	// ID is the peer's identity. Today it is its configured address, because
	// nothing has asked the peer who it is: identity comes out of a handshake,
	// and there is no handshake until Part M. The field exists separately from
	// Addr anyway, because the moment a peer answers for itself the two stop
	// being the same string — a node that moves to a new address is the same
	// node, and a list keyed by address cannot say so.
	ID string `json:"id"`

	// Addr is where the peer is expected to be reachable. It is not dialled,
	// parsed for a port, or resolved here: what a peer address *is* — host:port
	// for gRPC, a URL, something else — is the transport question Part M
	// answers, and validating it now would presume that answer.
	Addr string `json:"addr"`

	// Role is the peer's role, when it is known. The zero value means "not
	// known", which is what every statically configured peer is at this stage:
	// a role is a fact about a machine, and the only honest way to learn it is
	// to ask the machine. Configuration cannot supply it — an operator writing
	// down what they believe another node's role to be produces a record that
	// disagrees with that node the first time it is restarted differently.
	Role Role `json:"role,omitempty"`

	// LastSeen is when this peer was last heard from. Zero means never, which
	// is every peer here: nothing contacts anything in this part. It is on the
	// struct now rather than added later because the shape of a peer record is
	// what Part M is written against, and a field that appears with the
	// networking is a field that has no meaning for anything written before it.
	LastSeen time.Time `json:"last_seen,omitempty"`
}

// Seen reports whether this peer has ever been heard from. It is always false
// today; it exists so callers ask the question through the type rather than
// each writing their own IsZero check against a convention.
func (n Node) Seen() bool { return !n.LastSeen.IsZero() }

// Config is what New needs. Both fields come from the environment via
// config.Load, which is the only place in this system that reads it.
type Config struct {
	// Role is this node's own role. Required — New will not guess, because
	// DefaultRole is a decision configuration makes, not one this constructor
	// makes on configuration's behalf.
	Role Role

	// Peers is the static list of peer addresses, already split by ParsePeers.
	// Empty is the normal case: a single-node Core has no peers and is not
	// degraded for it.
	Peers []string
}

// Manager holds this node's own role and the peers it knows about.
//
// It is immutable after New, and the accessors return copies. That is not
// defensiveness for its own sake — it is the type-level statement of the
// package's one behavioural rule: a role changes by restarting the process.
// With nothing to mutate there is no lock, no renegotiation, and no way for
// two goroutines to disagree about what this node is.
type Manager struct {
	role  Role
	peers []Node
}

// New builds a Manager from configuration.
//
// It re-validates what config.Load already validated, which is deliberate
// belt-and-braces rather than duplication: config.Load is today's only caller,
// but a Manager holding a role nothing can interpret would be a bug that only
// appears wherever that role is finally read — which, for Part M, is on
// another machine. The same reasoning main.go's rules.Store type assertion is
// commented with.
func New(cfg Config) (*Manager, error) {
	if !cfg.Role.Valid() {
		if cfg.Role == "" {
			return nil, fmt.Errorf("cluster: role is required (one of %s)", roleList())
		}
		return nil, fmt.Errorf("cluster: unknown role %q (want one of %s)", cfg.Role, roleList())
	}

	peers := make([]Node, 0, len(cfg.Peers))
	seen := make(map[string]bool, len(cfg.Peers))
	for _, addr := range cfg.Peers {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return nil, fmt.Errorf("cluster: peer address is empty")
		}
		if seen[addr] {
			return nil, fmt.Errorf("cluster: peer %q is listed more than once", addr)
		}
		seen[addr] = true
		// Role and LastSeen are left at their zero values on purpose: nothing
		// has asked this peer anything, so anything else here would be a guess
		// recorded as a fact.
		peers = append(peers, Node{ID: addr, Addr: addr})
	}

	return &Manager{role: cfg.Role, peers: peers}, nil
}

// Role is this node's own role. Read-only: see the package comment for why
// there is no setter.
func (m *Manager) Role() Role { return m.role }

// Peers is every known peer, in the order they were configured.
//
// The returned slice is a copy, so a caller that sorts or filters it — an
// admin surface rendering a table, say — cannot reorder the Manager's own list
// underneath everything else reading it. Node contains no reference types, so
// copying the slice copies the peers.
func (m *Manager) Peers() []Node {
	out := make([]Node, len(m.peers))
	copy(out, m.peers)
	return out
}

// PeerAddrs is every known peer's address, in configured order. It exists for
// the log line and for anything that wants the list without the record; a
// caller that needs more than the address wants Peers.
func (m *Manager) PeerAddrs() []string {
	out := make([]string, 0, len(m.peers))
	for _, p := range m.peers {
		out = append(out, p.Addr)
	}
	return out
}

// ParsePeers splits a comma-separated peer list, mirroring how the CORS
// allowlist is parsed (api.parseOrigins) — trim each entry, drop the empty
// ones, so "a, b," and "a,b" are the same list and a trailing comma is not an
// error.
//
// It is stricter than that parser in exactly one way: a repeated address is
// refused rather than collapsed, the same call NEXUSCORE_MODULES makes about a
// repeated module id. A duplicate is always either a typo or a bad paste, and
// the two plausible silent behaviours are both wrong — deduplicating hides the
// mistake, keeping both makes Part M open two connections to one node and
// count it twice.
func ParsePeers(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if seen[p] {
			return nil, fmt.Errorf("cluster: peer %q is listed more than once", p)
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}
