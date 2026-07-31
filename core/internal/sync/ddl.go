package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// The table replicated. Events are the other half of what an aggregate node is
// eventually meant to hold (docs/ARCHITECTURE.md §7), and they are not here:
// events have no sync_scope column, so there is nothing to filter them by, and
// a plan that shipped "everything or nothing" replication for events would be
// the opposite of the row-filtered design this one is. Tasks are excluded
// permanently, not for now — see the package comment.
const syncTable = "module_records"

// Publication name prefixes.
//
// Every name this package generates starts with namePrefix, and nothing else in
// this schema does. That is what makes the peer-side discovery query safe to
// write as a prefix match: a node lists the peer's publications to find out
// what it may subscribe to, and it must not pick up a publication some other
// system on the same database happens to have created.
const (
	namePrefix = "nexuscore_sync_"

	// PubGlobal carries every row scoped Global. Every participating node
	// offers it, whatever modules it runs, because "global" is a claim about
	// the row rather than about the publisher.
	PubGlobal = namePrefix + "global"

	// PubAll carries every row that is allowed to leave the node at all —
	// which is everything except LocalOnly. It is what a server+aggregate
	// subscriber asks for, and it is the one thing that makes that role
	// different from server rather than a second spelling of it.
	PubAll = namePrefix + "all"

	// pubModulePrefix + <module id> carries the ModuleMatch rows of exactly
	// one module. One publication per module rather than one filtered by a
	// list is what lets the *subscriber* make the module-match decision — it
	// picks the names it wants — without the publisher having to know
	// anything about it. There is no handshake in this part, and this is how
	// the design does without one.
	pubModulePrefix = namePrefix + "module_"

	// subPrefix + <hash of the peer's connection string> names a subscription.
	// Derived from the connection string rather than from the peer's position
	// in NEXUSCORE_PEERS, so reordering that list does not rename every
	// subscription, and rather than from a node id, because there is no
	// handshake and a peer's address is still the only identity it has
	// (cluster.Node.ID says the same thing).
	subPrefix = "nexuscore_from_"
)

// ModulePublication is the publication name carrying one module's ModuleMatch
// rows. It is exported because both halves of the design need it and must agree
// exactly: the publisher creates this name, and the subscriber asks the peer
// for it by this name.
func ModulePublication(moduleID string) string { return pubModulePrefix + moduleID }

// SubscriptionName is the subscription (and replication slot) name for a peer.
//
// Twelve hex characters of SHA-256 over the connection string. It only has to
// be stable and collision-free across the handful of peers one node has, and
// short enough to read in a log line and in pg_stat_subscription; a full digest
// would be neither. Hashing rather than sanitising is what keeps the name a
// legal identifier whatever the connection string contains.
func SubscriptionName(peerAddr string) string {
	sum := sha256.Sum256([]byte(peerAddr))
	return subPrefix + hex.EncodeToString(sum[:])[:12]
}

// Publication is one publication this node offers: a name and the row filter
// that decides what goes into it.
type Publication struct {
	// Name is the publication name, unquoted.
	Name string

	// Where is the row filter, without the WHERE keyword and without the
	// enclosing parentheses.
	Where string

	// ModuleID is the module this publication carries, for a per-module
	// publication, and empty for PubGlobal and PubAll. It exists so a caller
	// can report what was created in the vocabulary the operator configured —
	// "publishing module discord" rather than a publication name they have to
	// decode.
	ModuleID string
}

// DDL renders p as the CREATE PUBLICATION statement Core issues.
//
// The name is quoted because a module id may contain a hyphen
// (module.ValidName allows [a-z][a-z0-9-]{0,63}) and an unquoted identifier
// with a hyphen in it is a subtraction. The scope and module literals are
// single-quoted string constants, and they are safe to interpolate for a reason
// worth stating rather than assuming: Scope is a closed set this package
// defines, and a module id has already been through module.ValidName, which
// admits neither a quote nor a backslash. Nothing operator-supplied and
// unchecked reaches this string.
func (p Publication) DDL() string {
	return fmt.Sprintf(`CREATE PUBLICATION %s FOR TABLE %s WHERE (%s)`,
		quoteIdent(p.Name), syncTable, p.Where)
}

// DropDDL renders the statement that removes p.
func (p Publication) DropDDL() string {
	return fmt.Sprintf(`DROP PUBLICATION IF EXISTS %s`, quoteIdent(p.Name))
}

// publications is what a node with these modules offers. Order is stable —
// global, all, then the modules in configured order — so a log line and a
// diff of two nodes read the same way twice.
func publications(modules []string) []Publication {
	out := make([]Publication, 0, len(modules)+2)
	out = append(out,
		Publication{
			Name:  PubGlobal,
			Where: fmt.Sprintf("sync_scope = '%s'", ScopeGlobal),
		},
		Publication{
			// Enumerated, not written as "sync_scope <> 'local-only'", even
			// though today the two select exactly the same rows.
			//
			// The negation was the first version and manager_test.go rejected
			// it, which is the reason it is worth the comment: under the
			// negation, a scope this build does not know about — a fourth one
			// added later, a hand-written INSERT that predates the CHECK
			// constraint — is *not* local-only, so it matches, and an
			// aggregate node ships it. A value nothing in this system can
			// interpret would replicate by default. Enumerating makes the
			// failure the safe one: an unknown scope goes nowhere, and adding
			// a fourth is a deliberate edit here rather than something that
			// happens on its own.
			Name: PubAll,
			Where: fmt.Sprintf("sync_scope IN ('%s', '%s')",
				ScopeModuleMatch, ScopeGlobal),
		},
	)
	for _, m := range modules {
		out = append(out, Publication{
			Name:     ModulePublication(m),
			ModuleID: m,
			Where: fmt.Sprintf("sync_scope = '%s' AND module_id = '%s'",
				ScopeModuleMatch, m),
		})
	}
	return out
}

// CreateSubscriptionDDL renders the CREATE SUBSCRIPTION statement for one peer.
//
// copy_data = false is not a tuning choice, it is this part's no-conflict-
// resolution constraint applied to the initial copy. A copy into a table that
// already holds some of the same primary keys ends in a duplicate-key error
// that stops the apply worker permanently, and there is nothing here to resolve
// that — so a subscription replicates from the moment it exists and never
// back-fills. Back-filling a node is an operator's explicit act.
//
// The connection string is single-quoted with embedded quotes doubled. It is
// the one genuinely operator-supplied string that reaches SQL here, so it is
// escaped rather than trusted; Validate refuses the shapes that would produce a
// confusing failure much later.
func CreateSubscriptionDDL(name, conninfo string, pubs []string) string {
	quoted := make([]string, 0, len(pubs))
	for _, p := range pubs {
		quoted = append(quoted, quoteIdent(p))
	}
	return fmt.Sprintf(
		`CREATE SUBSCRIPTION %s CONNECTION %s PUBLICATION %s WITH (copy_data = false)`,
		quoteIdent(name), quoteLiteral(conninfo), strings.Join(quoted, ", "))
}

// DropSubscriptionDDL renders the statement that removes a subscription. It
// drops the replication slot on the peer as well, which is why it needs the
// peer to be reachable — a slot left behind on an unreachable publisher holds
// WAL forever, and that is the failure that fills a disk.
func DropSubscriptionDDL(name string) string {
	return fmt.Sprintf(`DROP SUBSCRIPTION IF EXISTS %s`, quoteIdent(name))
}

// quoteIdent double-quotes a SQL identifier, doubling any embedded quote.
// Nothing this package generates can contain one — publication names are built
// from a constant prefix and a validated module id — so this is the belt to the
// braces, not the mechanism.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// quoteLiteral single-quotes a SQL string constant, doubling any embedded
// quote.
func quoteLiteral(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `''`) + `'`
}
