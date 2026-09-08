package sync

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"nexuscore/core/internal/cluster"
)

// ErrNotParticipating is returned by Apply on a client-only node.
//
// It is an error rather than a silent no-op because Apply is only called when
// an operator set NEXUSCORE_SYNC_ENABLED, and a node that was asked to
// replicate and cannot is a contradiction someone has to resolve — the same
// call the rule engine makes when NEXUSCORE_RULES_ENABLED meets a store that
// cannot persist rules. The two settings involved are named in main.go's
// message, because the one that is wrong depends on what the operator meant.
var ErrNotParticipating = errors.New("sync: a client-only node never publishes or subscribes")

// Replicates reports whether a module_records row written on one node is kept
// by a subscriber with this role and this module set.
//
// This is the plan's decision, as one pure function over values: no database,
// no configuration, no clock. It is what ddl.go's publication row filters have
// to mean, and manager_test.go checks that the filters and this function agree
// on every combination — the rule is written twice because SQL and Go cannot
// share an expression, so the test is what keeps the second copy honest.
//
// The order of the checks is the rule:
//
//  1. LocalOnly loses first, before role is even looked at. There is no role
//     that keeps one, which is what "hard opt-out" means.
//  2. Global wins for every participating subscriber.
//  3. server+aggregate keeps whatever is left, including modules it does not
//     run — that is the aggregate view, and it is the only behaviour that
//     distinguishes the role from server.
//  4. Otherwise a ModuleMatch row is kept exactly when the subscriber has that
//     module enabled.
func Replicates(scope Scope, moduleID string, subscriber cluster.Role, subscriberModules []string) bool {
	if scope == ScopeLocalOnly {
		return false
	}
	if !participates(subscriber) {
		return false
	}
	if !scope.Valid() {
		// An unrecognized scope replicates nowhere, and this check comes
		// before the aggregate one rather than after it. That order is the
		// whole point: the aggregate role keeps "everything else", and if
		// "everything else" included a value nothing in this build can
		// interpret, an unknown scope would be shipped by default. PubAll's
		// filter is enumerated for the same reason, and the two agreeing is
		// what TestFiltersAgreeWithReplicates checks.
		return false
	}
	if scope == ScopeGlobal {
		return true
	}
	if subscriber == cluster.RoleServerAggregate {
		return true
	}
	for _, m := range subscriberModules {
		if m == moduleID {
			return true
		}
	}
	return false
}

// participates reports whether a role takes part in replication at all.
// client-only never does — the plan's second constraint, and the reason
// ErrNotParticipating exists.
func participates(r cluster.Role) bool {
	return r == cluster.RoleServer || r == cluster.RoleServerAggregate
}

// Config is what New needs. Every field comes from configuration by way of
// main.go; nothing here reads the environment.
type Config struct {
	// Role is this node's own role, already validated by config.Load.
	Role cluster.Role

	// Modules is this node's enabled module ids, in configured order — the
	// NEXUSCORE_MODULES list. It is the "which modules does this node have
	// enabled" half of the decision, and it is this node's own list: a node
	// never needs to know a peer's, which is what lets the whole design work
	// without a handshake.
	Modules []string

	// Peers is the static peer list from cluster.Manager.
	//
	// From this part on, a peer's Addr is a **PostgreSQL connection string**
	// for that peer's database — either a URI ("postgres://user@host/db") or
	// libpq keyword form ("host=10.0.0.2 port=5432 dbname=nexuscore"). Part L
	// left the shape unvalidated on purpose, saying it was the transport
	// question this part answers; this is the answer. The thing a subscriber
	// must reach is the peer's database, not its HTTP port, because the
	// connection is made by the local PostgreSQL server and not by Core.
	Peers []cluster.Node
}

// Manager holds what this node replicates and what it accepts.
//
// It is immutable after New and has no mutator, for cluster.Manager's reason
// expressed in the same way: replication topology is configuration, a change to
// it is a restart, and a type that cannot be changed cannot be changed
// inconsistently by two goroutines. Apply is the one method that touches
// anything outside the process, and it takes what it needs as an argument
// rather than holding a connection.
type Manager struct {
	role    cluster.Role
	modules []string
	peers   []cluster.Node
}

// New builds a Manager from configuration.
//
// It re-validates the role for cluster.New's stated reason, and additionally
// validates every peer's connection string. That second check is new here
// because it is only answerable here: Part L could not say what a peer address
// should look like without presuming this part's transport, and now that the
// transport is logical replication, "10.0.0.2:8080" — the form Part L's own
// documentation used as an example — is a value that would be accepted, stored,
// logged, and then fail inside PostgreSQL with a message about a database name.
func New(cfg Config) (*Manager, error) {
	if !cfg.Role.Valid() {
		if cfg.Role == "" {
			return nil, fmt.Errorf("sync: role is required")
		}
		return nil, fmt.Errorf("sync: unknown role %q", cfg.Role)
	}
	for _, p := range cfg.Peers {
		if err := ValidatePeerAddr(p.Addr); err != nil {
			return nil, err
		}
	}

	modules := make([]string, len(cfg.Modules))
	copy(modules, cfg.Modules)
	peers := make([]cluster.Node, len(cfg.Peers))
	copy(peers, cfg.Peers)

	return &Manager{role: cfg.Role, modules: modules, peers: peers}, nil
}

// ValidatePeerAddr checks that addr could be a libpq connection string.
//
// The check is deliberately shallow: a URI scheme, or at least one "key=value"
// pair. It is not an attempt to parse conninfo — libpq is the authority on that
// and will say so precisely. What it catches is the one wrong shape that is
// likely rather than possible, "host:port", which is what a reader of Part L's
// documentation would write and what every other address in this system looks
// like. Refusing it here, naming the variable and both accepted forms, turns a
// confusing failure in a background apply worker into a boot error.
func ValidatePeerAddr(addr string) error {
	a := strings.TrimSpace(addr)
	if a == "" {
		return fmt.Errorf("sync: NEXUSCORE_PEERS: peer address is empty")
	}
	if strings.HasPrefix(a, "postgres://") || strings.HasPrefix(a, "postgresql://") {
		return nil
	}
	if strings.Contains(a, "=") {
		return nil
	}
	return fmt.Errorf(
		"sync: NEXUSCORE_PEERS entry %q is not a PostgreSQL connection string: with "+
			"NEXUSCORE_SYNC_ENABLED a peer is reached by its database, so each entry must be "+
			"either \"postgres://user@host:5432/nexuscore\" or "+
			"\"host=10.0.0.2 port=5432 dbname=nexuscore user=nexuscore\"", addr)
}

// RedactPeerAddr returns addr with any password removed, for logging.
//
// It exists because this part changed what a peer address *is*. Part L logs the
// peer list at startup — a good decision, and the only way a machine that came
// up with the wrong membership is visible at all — and it was logging host and
// port. From here a peer address is a connection string, and a connection
// string routinely carries a credential, so the same log line became a way to
// write a database password into a file that is collected, shipped and kept.
// synccheck asserts that no peer's raw address appears in a Core's output; this
// is what makes that pass.
//
// Both libpq forms are handled: the userinfo half of a URI, and a password=
// keyword. Anything it does not recognize is returned unchanged, which is the
// safe direction only because what it does not recognize is a string with no
// password in either standard place — a caller wanting a guarantee should log
// SubscriptionName instead, which is derived and carries nothing.
func RedactPeerAddr(addr string) string {
	const mask = "***"

	if i := strings.Index(addr, "://"); i >= 0 {
		rest := addr[i+3:]
		at := strings.LastIndex(rest, "@")
		if at < 0 {
			return addr
		}
		userinfo := rest[:at]
		colon := strings.Index(userinfo, ":")
		if colon < 0 {
			return addr // a user with no password
		}
		return addr[:i+3] + userinfo[:colon+1] + mask + rest[at:]
	}

	// Keyword form. *Every* occurrence is redacted, not the first: "sslpassword="
	// ends in "password=", so a scan that stopped at the first match landed
	// inside the wrong keyword, decided it was not one, and returned the whole
	// string — with both secrets still in it. sslpassword is a different
	// setting and just as much a secret, so it goes too.
	return keywordPassword.ReplaceAllString(addr, "${1}${2}"+mask)
}

// keywordPassword matches one libpq password keyword and its value: a keyword
// boundary, "password=" or "sslpassword=", and then either a single-quoted
// value — backslash escapes included, an unterminated quote tolerated — or a
// bare one running to the next space. Quoting is why the value cannot simply
// end at the first space.
var keywordPassword = regexp.MustCompile(`(^|[ \t])((?:ssl)?password=)(?:'(?:[^'\\]|\\.)*'?|[^ \t]*)`)

// RedactPeerAddrs is RedactPeerAddr over a list.
func RedactPeerAddrs(addrs []string) []string {
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, RedactPeerAddr(a))
	}
	return out
}

// Participates reports whether this node takes part in replication at all.
// False for client-only, and that is checked here — at the point of service —
// rather than only at startup, so the answer cannot drift from the role being
// logged.
func (m *Manager) Participates() bool { return participates(m.role) }

// Modules is this node's enabled module ids. The returned slice is a copy, for
// cluster.Manager.Peers's reason.
func (m *Manager) Modules() []string {
	out := make([]string, len(m.modules))
	copy(out, m.modules)
	return out
}

// Peers is this node's peers. A copy, as above.
func (m *Manager) Peers() []cluster.Node {
	out := make([]cluster.Node, len(m.peers))
	copy(out, m.peers)
	return out
}

// Publications is what this node offers other nodes: PubGlobal, PubAll, and one
// per enabled module. A client-only node offers none.
func (m *Manager) Publications() []Publication {
	if !m.Participates() {
		return nil
	}
	return publications(m.modules)
}

// Keeps reports whether this node keeps a row with this scope and module —
// Replicates with this node as the subscriber. It is the question an admin
// surface or a log line asks, and it exists so no caller has to remember the
// argument order of the free function.
func (m *Manager) Keeps(scope Scope, moduleID string) bool {
	return Replicates(scope, moduleID, m.role, m.modules)
}

// Wants returns the publication names this node should subscribe to on a peer
// that offers peerHas, in a stable order.
//
// This is where the module-match decision is actually made, and it is made by
// the subscriber, by choosing names. The publisher published one publication
// per module it runs and knows nothing about who is reading; this node asks for
// the ones matching modules it runs itself. No handshake, no negotiation, and
// no row that was fetched and then thrown away.
//
// The intersection with peerHas is not defensive, it is required. A
// subscription naming a publication the publisher does not have is created with
// only a WARNING, and then its apply worker dies on the first START_REPLICATION
// with "publication ... does not exist" and retries forever — so one module the
// peer happens not to run would stop that peer's entire stream, including the
// modules it does run.
func (m *Manager) Wants(peerHas []string) []string {
	if !m.Participates() {
		return nil
	}
	have := make(map[string]bool, len(peerHas))
	for _, p := range peerHas {
		have[p] = true
	}

	// An aggregate node asks for everything the peer will part with, and asks
	// for it as one publication. This is the whole behavioural difference
	// between server+aggregate and server: it receives rows for modules it
	// does not run. It is still not given local-only rows, because PubAll does
	// not carry them.
	if m.role == cluster.RoleServerAggregate {
		if have[PubAll] {
			return []string{PubAll}
		}
		return nil
	}

	var out []string
	if have[PubGlobal] {
		out = append(out, PubGlobal)
	}
	for _, mod := range m.modules {
		if name := ModulePublication(mod); have[name] {
			out = append(out, name)
		}
	}
	return out
}

// Missing returns the modules this node runs that a peer offering peerHas does
// not publish — the difference between what this node asked for and what it
// could get.
//
// It exists because that difference is invisible otherwise and has two very
// different causes: the peer does not run that module (fine, and the common
// case), or the peer has not restarted since sync was switched on, so its
// publications do not exist yet (not fine, and it looks identical). Reporting
// it lets the log line say which modules are not arriving from where, instead
// of leaving somebody to work that out from an empty table.
//
// An aggregate node has no per-module expectations, so it reports none.
func (m *Manager) Missing(peerHas []string) []string {
	if !m.Participates() || m.role == cluster.RoleServerAggregate {
		return nil
	}
	have := make(map[string]bool, len(peerHas))
	for _, p := range peerHas {
		have[p] = true
	}
	var out []string
	for _, mod := range m.modules {
		if !have[ModulePublication(mod)] {
			out = append(out, mod)
		}
	}
	return out
}

// Applier is the database side of the Sync Manager: the small set of things
// that need a driver.
//
// It is an interface in this package, implemented in pgstore, for the reason
// rules.Store and scheduler.Store are: the base Core has no database driver and
// must not grow one (docs/ARCHITECTURE.md, "About pgstore"). The split is also
// what makes Apply testable — manager_test.go drives the whole startup sequence
// against a recording fake, so the ordering and the idempotency are checked
// without a PostgreSQL, and synccheck then checks the same sequence against two
// real ones.
//
// memstore deliberately does not implement this. An in-memory store cannot
// replicate to anything, and a Core asked to sync with one is a boot error
// naming the store — not a warning, because unlike task reporting, something
// was explicitly switched on.
type Applier interface {
	// LogicalReplicationReady returns nil when the local server can actually
	// do this: wal_level = logical, and the current user may create
	// publications and subscriptions. Checked first, because CREATE
	// PUBLICATION succeeds on a server with wal_level = replica and then
	// streams nothing, forever, with no error anywhere.
	LogicalReplicationReady(ctx context.Context) error

	// EnsurePublications creates any of pubs that do not exist and drops any
	// publication under this package's prefix that is not in pubs, returning
	// the names created and dropped. Dropping is what makes removing a module
	// from NEXUSCORE_MODULES take effect: a publication left behind would keep
	// offering a module this node no longer runs.
	EnsurePublications(ctx context.Context, pubs []Publication) (created, dropped []string, err error)

	// PeerPublications lists the publications under this package's prefix on
	// the peer reachable at conninfo. This is the one call that leaves the
	// machine, and it is a plain read: it is how a subscriber finds out what it
	// may name without a handshake protocol existing.
	PeerPublications(ctx context.Context, conninfo string) ([]string, error)

	// SubscriptionPublications returns the publication list of an existing
	// subscription, and whether it exists at all.
	SubscriptionPublications(ctx context.Context, name string) ([]string, bool, error)

	// CreateSubscription creates one. It must not be called inside a
	// transaction — PostgreSQL refuses CREATE SUBSCRIPTION there when it
	// creates a slot.
	CreateSubscription(ctx context.Context, name, conninfo string, pubs []string) error

	// DropSubscription removes one, along with its slot on the peer.
	DropSubscription(ctx context.Context, name string) error
}

// PeerReport is what Apply did about one peer.
type PeerReport struct {
	// Addr is the peer's connection string as configured. It is a connection
	// string, so it can carry a password — callers log Name and the
	// publications, never this. It is on the struct because an error message
	// about a peer that names no peer is not much of an error message, and the
	// caller is main.go, which already holds the same string.
	Addr string

	// Name is the subscription name, which is safe to log and is what appears
	// in pg_stat_subscription.
	Name string

	// Publications is what this node subscribed to on that peer.
	Publications []string

	// MissingModules is Missing's answer for that peer.
	MissingModules []string

	// Action is what happened: "created", "replaced", "unchanged", "dropped",
	// or "dropped-not-replaced" — a replace whose create failed after the drop
	// had committed, which is the one value that means data is being lost.
	Action string
}

// Report is what Apply did, for one log line and for a test to assert on.
type Report struct {
	Role                cluster.Role
	PublicationsOffered []string
	PublicationsCreated []string
	PublicationsDropped []string
	Peers               []PeerReport
}

// Apply makes the database match this Manager: publications for what this node
// offers, one subscription per peer for what it wants.
//
// The order is the one that has to hold. Publications first, so that a two-node
// cluster brought up together has something for the other side to discover;
// then, per peer, discovery, then the subscription. A peer that cannot be
// reached fails that peer and not the others — one unreachable node must not
// stop a Core from serving, which is the same call StartAll makes about a
// module that will not start.
//
// It is idempotent by comparison, not by trying and ignoring the error: an
// existing subscription whose publication list already matches is left alone.
// That matters more than it looks. Dropping and re-creating one on every
// restart would re-negotiate the replication slot each time and, with
// copy_data = false, silently lose every change that happened in the gap.
func (m *Manager) Apply(ctx context.Context, db Applier) (Report, error) {
	rep := Report{Role: m.role}
	if !m.Participates() {
		return rep, ErrNotParticipating
	}
	if err := db.LogicalReplicationReady(ctx); err != nil {
		return rep, err
	}

	pubs := m.Publications()
	for _, p := range pubs {
		rep.PublicationsOffered = append(rep.PublicationsOffered, p.Name)
	}
	created, dropped, err := db.EnsurePublications(ctx, pubs)
	if err != nil {
		return rep, fmt.Errorf("sync: publications: %w", err)
	}
	rep.PublicationsCreated, rep.PublicationsDropped = created, dropped

	var errs []error
	for _, peer := range m.peers {
		pr, err := m.applyPeer(ctx, db, peer)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		rep.Peers = append(rep.Peers, pr)
	}
	return rep, errors.Join(errs...)
}

func (m *Manager) applyPeer(ctx context.Context, db Applier, peer cluster.Node) (PeerReport, error) {
	name := SubscriptionName(peer.Addr)
	pr := PeerReport{Addr: peer.Addr, Name: name}

	peerHas, err := db.PeerPublications(ctx, peer.Addr)
	if err != nil {
		return pr, fmt.Errorf("sync: peer %s: %w", name, err)
	}
	want := m.Wants(peerHas)
	pr.Publications = want
	pr.MissingModules = m.Missing(peerHas)

	current, exists, err := db.SubscriptionPublications(ctx, name)
	if err != nil {
		return pr, fmt.Errorf("sync: peer %s: %w", name, err)
	}

	// Nothing to subscribe to. A peer that offers this node nothing it wants
	// gets no subscription, and an existing one is dropped rather than left
	// pointing at a list that is now empty — a subscription with no
	// publications is a slot on the peer holding WAL for changes nobody will
	// ever read.
	if len(want) == 0 {
		if exists {
			if err := db.DropSubscription(ctx, name); err != nil {
				return pr, fmt.Errorf("sync: peer %s: %w", name, err)
			}
			pr.Action = "dropped"
			return pr, nil
		}
		pr.Action = "unchanged"
		return pr, nil
	}

	replacing := false
	if exists {
		if sameSet(current, want) {
			pr.Action = "unchanged"
			return pr, nil
		}
		// Replaced rather than ALTER ... SET PUBLICATION, because SET does not
		// re-copy: widening a node's scope with ALTER leaves every row that
		// already matched the wider filter behind, which reads as a
		// replication that half worked. Dropping and re-creating is at least
		// one honest rule — forward-only from the moment the subscription
		// exists — rather than two.
		if err := db.DropSubscription(ctx, name); err != nil {
			return pr, fmt.Errorf("sync: peer %s: %w", name, err)
		}
		replacing = true
	}

	if err := db.CreateSubscription(ctx, name, peer.Addr, want); err != nil {
		if replacing {
			// The drop has already committed, so this node now has *no*
			// subscription to that peer — and copy_data = false means there is
			// no back-fill, so everything written there from this moment until
			// a restart that succeeds is lost for good. Saying so is the whole
			// job of this branch: the action was set to "replaced" before the
			// create was attempted, which made one error line the only trace of
			// a window nothing else records.
			pr.Action = "dropped-not-replaced"
			return pr, fmt.Errorf("sync: peer %s: the old subscription was dropped and the new one "+
				"could not be created, so this node has no subscription to that peer and nothing "+
				"written there is being replicated until this succeeds — and there is no back-fill "+
				"(copy_data = false), so that window is lost: %w", name, err)
		}
		return pr, fmt.Errorf("sync: peer %s: %w", name, err)
	}
	if replacing {
		pr.Action = "replaced"
	} else {
		pr.Action = "created"
	}
	return pr, nil
}

// sameSet reports whether a and b hold the same names, order ignored.
// PostgreSQL returns a subscription's publication list in its own order, so
// comparing sequences would report a difference on every restart and re-create
// a subscription that was already right.
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		seen[v]--
		if seen[v] < 0 {
			return false
		}
	}
	return true
}
