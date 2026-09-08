package sync

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"nexuscore/core/internal/cluster"
)

// ---------------------------------------------------------------- the decision

func TestReplicates(t *testing.T) {
	mods := []string{"discord", "obsidian"}

	cases := []struct {
		name    string
		scope   Scope
		module  string
		role    cluster.Role
		modules []string
		want    bool
	}{
		{"module-match, module enabled", ScopeModuleMatch, "discord", cluster.RoleServer, mods, true},
		{"module-match, module not enabled", ScopeModuleMatch, "telegram", cluster.RoleServer, mods, false},
		{"global, module enabled", ScopeGlobal, "discord", cluster.RoleServer, mods, true},
		{"global, module not enabled", ScopeGlobal, "telegram", cluster.RoleServer, mods, true},

		// The aggregate override: a module this node does not run.
		{"aggregate keeps a module it does not run", ScopeModuleMatch, "telegram", cluster.RoleServerAggregate, mods, true},
		{"aggregate keeps global", ScopeGlobal, "telegram", cluster.RoleServerAggregate, mods, true},
		{"aggregate with no modules at all", ScopeModuleMatch, "discord", cluster.RoleServerAggregate, nil, true},

		// The hard opt-out, checked against every role including the one that
		// keeps everything else.
		{"local-only never leaves, server", ScopeLocalOnly, "discord", cluster.RoleServer, mods, false},
		{"local-only never leaves, aggregate", ScopeLocalOnly, "discord", cluster.RoleServerAggregate, mods, false},
		{"local-only never leaves, client", ScopeLocalOnly, "discord", cluster.RoleClientOnly, mods, false},

		// A client-only node never participates, whatever it runs.
		{"client-only keeps nothing, module-match", ScopeModuleMatch, "discord", cluster.RoleClientOnly, mods, false},
		{"client-only keeps nothing, global", ScopeGlobal, "discord", cluster.RoleClientOnly, mods, false},

		// An unrecognized scope matches no publication filter, so it must not
		// be kept by Go either.
		{"unknown scope is kept by nobody", Scope("everywhere"), "discord", cluster.RoleServerAggregate, mods, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Replicates(c.scope, c.module, c.role, c.modules); got != c.want {
				t.Fatalf("Replicates(%q, %q, %q, %v) = %v, want %v",
					c.scope, c.module, c.role, c.modules, got, c.want)
			}
		})
	}
}

// The rule is written twice — once as Replicates, once as the publication row
// filters — because SQL and Go cannot share an expression. This is what keeps
// the second copy honest.
//
// Two properties, not one, because the two copies are not unconditionally
// equal and pretending otherwise would mean weakening the test until it passed:
//
//	Sound: landed implies decided. Nothing arrives that the rule would have
//	rejected. This is the property that matters — it is what makes local-only
//	hard, what keeps a client-only node inert, and what stops an unknown scope
//	from being shipped.
//
//	Complete where it can be: when the publisher runs the same modules as the
//	subscriber, landed equals decided exactly.
//
// The gap between them is real and is this design's one honest limitation: a
// subscriber only receives a module's rows if the *publisher* offers that
// module's publication, and a publisher only offers publications for modules it
// runs. A node holding rows for a module it does not run keeps them from a
// non-aggregate subscriber that does. Manager.Missing exists to report exactly
// that.
func TestFiltersAgreeWithReplicates(t *testing.T) {
	publisherModules := []string{"discord", "obsidian"}
	subscriberSets := [][]string{
		nil,
		{"discord"},
		{"discord", "obsidian"},
		{"telegram"},
	}
	rowModules := []string{"discord", "obsidian", "telegram"}
	scopes := append(append([]Scope{}, Scopes...), Scope("everywhere"), Scope(""))

	for _, pubRole := range []cluster.Role{cluster.RoleServer, cluster.RoleServerAggregate} {
		publisher, err := New(Config{Role: pubRole, Modules: publisherModules})
		if err != nil {
			t.Fatalf("New(publisher): %v", err)
		}
		offered := publisher.Publications()
		var offeredNames []string
		for _, p := range offered {
			offeredNames = append(offeredNames, p.Name)
		}

		for _, subRole := range cluster.Roles {
			for _, subModules := range subscriberSets {
				sub, err := New(Config{Role: subRole, Modules: subModules})
				if err != nil {
					t.Fatalf("New(subscriber): %v", err)
				}
				wanted := sub.Wants(offeredNames)
				homogeneous := strings.Join(subModules, ",") == strings.Join(publisherModules, ",")

				for _, scope := range scopes {
					for _, mod := range rowModules {
						landed := rowLands(t, offered, wanted, scope, mod)
						decided := Replicates(scope, mod, subRole, subModules)

						if landed && !decided {
							t.Fatalf("(%s, %s) publisher=%s subscriber=%s/%v: the filters carried a row Replicates rejects (wanted=%v)",
								scope, mod, pubRole, subRole, subModules, wanted)
						}
						if homogeneous && landed != decided {
							t.Fatalf("(%s, %s) publisher=%s subscriber=%s/%v run the same modules: filters say %v, Replicates says %v (wanted=%v)",
								scope, mod, pubRole, subRole, subModules, landed, decided, wanted)
						}
					}
				}
			}
		}
	}
}

// rowLands evaluates the publisher's row filters for the publications the
// subscriber asked for.
func rowLands(t *testing.T, offered []Publication, wanted []string, scope Scope, moduleID string) bool {
	t.Helper()
	byName := make(map[string]Publication, len(offered))
	for _, p := range offered {
		byName[p.Name] = p
	}
	for _, name := range wanted {
		p, ok := byName[name]
		if !ok {
			t.Fatalf("Wants asked for %q, which the publisher does not offer", name)
		}
		if matchesFilter(t, p.Where, scope, moduleID) {
			return true
		}
	}
	return false
}

// matchesFilter interprets the three filter shapes ddl.go generates, and fails
// the test on anything else. That failure is the point: a filter written in a
// shape this does not understand is a filter nothing is checking.
var (
	filterEq       = regexp.MustCompile(`^sync_scope = '([^']*)'$`)
	filterIn       = regexp.MustCompile(`^sync_scope IN \('([^']*)', '([^']*)'\)$`)
	filterEqAndMod = regexp.MustCompile(`^sync_scope = '([^']*)' AND module_id = '([^']*)'$`)
)

func matchesFilter(t *testing.T, where string, scope Scope, moduleID string) bool {
	t.Helper()
	if m := filterEqAndMod.FindStringSubmatch(where); m != nil {
		return string(scope) == m[1] && moduleID == m[2]
	}
	if m := filterEq.FindStringSubmatch(where); m != nil {
		return string(scope) == m[1]
	}
	if m := filterIn.FindStringSubmatch(where); m != nil {
		return string(scope) == m[1] || string(scope) == m[2]
	}
	t.Fatalf("row filter %q is in a shape this test cannot evaluate; if the filters changed, this check stopped checking them", where)
	return false
}

func contains(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

// No publication carries a local-only row — that is what makes the opt-out hard
// rather than a rule a subscriber applies and could get wrong.
func TestNoPublicationCarriesLocalOnly(t *testing.T) {
	m, err := New(Config{Role: cluster.RoleServerAggregate, Modules: []string{"discord", "obsidian"}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, p := range m.Publications() {
		for _, mod := range []string{"discord", "obsidian", "telegram"} {
			if matchesFilter(t, p.Where, ScopeLocalOnly, mod) {
				t.Fatalf("publication %q carries a local-only row (%s)", p.Name, p.Where)
			}
		}
	}
}

// ------------------------------------------------------------------ the shapes

func TestPublicationsOffered(t *testing.T) {
	m, err := New(Config{Role: cluster.RoleServer, Modules: []string{"discord", "obsidian"}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var names []string
	for _, p := range m.Publications() {
		names = append(names, p.Name)
	}
	want := []string{PubGlobal, PubAll, "nexuscore_sync_module_discord", "nexuscore_sync_module_obsidian"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("Publications() = %v, want %v", names, want)
	}

	// A client-only node offers nothing at all.
	c, err := New(Config{Role: cluster.RoleClientOnly, Modules: []string{"discord"}})
	if err != nil {
		t.Fatalf("New(client): %v", err)
	}
	if pubs := c.Publications(); len(pubs) != 0 {
		t.Fatalf("a client-only node offers %v, want none", pubs)
	}
}

// The first assertion this part owes: a server+aggregate node does something a
// server node does not.
func TestAggregateAsksForMoreThanServer(t *testing.T) {
	offers := []string{PubGlobal, PubAll, "nexuscore_sync_module_discord", "nexuscore_sync_module_telegram"}

	server, _ := New(Config{Role: cluster.RoleServer, Modules: []string{"discord"}})
	aggregate, _ := New(Config{Role: cluster.RoleServerAggregate, Modules: []string{"discord"}})

	if got := server.Wants(offers); strings.Join(got, ",") != PubGlobal+",nexuscore_sync_module_discord" {
		t.Fatalf("server wants %v", got)
	}
	if got := aggregate.Wants(offers); strings.Join(got, ",") != PubAll {
		t.Fatalf("aggregate wants %v, want just %q", got, PubAll)
	}
	// And the difference is real, not just differently spelled: the aggregate
	// keeps a row for a module neither node runs.
	if server.Keeps(ScopeModuleMatch, "telegram") {
		t.Fatal("a server node kept a row for a module it does not run")
	}
	if !aggregate.Keeps(ScopeModuleMatch, "telegram") {
		t.Fatal("a server+aggregate node did not keep a row for a module it does not run; the third role has no behaviour")
	}
}

// A subscriber must never name a publication the publisher does not have: the
// apply worker dies on it, taking that peer's whole stream with it.
func TestWantsOnlyNamesWhatThePeerOffers(t *testing.T) {
	m, _ := New(Config{Role: cluster.RoleServer, Modules: []string{"discord", "telegram"}})
	offers := []string{PubGlobal, PubAll, "nexuscore_sync_module_discord"}

	got := m.Wants(offers)
	for _, name := range got {
		if !contains(offers, name) {
			t.Fatalf("Wants named %q, which the peer does not offer", name)
		}
	}
	if missing := m.Missing(offers); strings.Join(missing, ",") != "telegram" {
		t.Fatalf("Missing() = %v, want [telegram]", missing)
	}

	// An aggregate node has no per-module expectations, so it reports none.
	agg, _ := New(Config{Role: cluster.RoleServerAggregate, Modules: []string{"discord", "telegram"}})
	if missing := agg.Missing(offers); len(missing) != 0 {
		t.Fatalf("aggregate Missing() = %v, want none", missing)
	}
	// A peer that offers nothing this node wants gets asked for nothing.
	if got := m.Wants(nil); len(got) != 0 {
		t.Fatalf("Wants(nil) = %v, want none", got)
	}
}

func TestSubscriptionNameIsStableAndDistinct(t *testing.T) {
	a := SubscriptionName("host=10.0.0.2 dbname=nexuscore")
	b := SubscriptionName("host=10.0.0.3 dbname=nexuscore")
	if a == b {
		t.Fatal("two peers got the same subscription name")
	}
	if a != SubscriptionName("host=10.0.0.2 dbname=nexuscore") {
		t.Fatal("the subscription name is not stable across calls")
	}
	if !strings.HasPrefix(a, "nexuscore_from_") || len(a) != len("nexuscore_from_")+12 {
		t.Fatalf("subscription name %q is not the documented shape", a)
	}
}

// The identifiers this package generates go into DDL, so a module id with a
// hyphen in it — which module.ValidName allows — must be quoted rather than
// subtracted.
func TestDDLQuotesIdentifiers(t *testing.T) {
	m, _ := New(Config{Role: cluster.RoleServer, Modules: []string{"my-module"}})
	var found bool
	for _, p := range m.Publications() {
		if p.ModuleID != "my-module" {
			continue
		}
		found = true
		ddl := p.DDL()
		if !strings.Contains(ddl, `"nexuscore_sync_module_my-module"`) {
			t.Fatalf("publication DDL does not quote the name: %s", ddl)
		}
		if !strings.Contains(ddl, `module_id = 'my-module'`) {
			t.Fatalf("publication DDL lost the module filter: %s", ddl)
		}
	}
	if !found {
		t.Fatal("no publication was generated for the module")
	}

	sub := CreateSubscriptionDDL("nexuscore_from_abc", "host=x dbname=it's", []string{PubGlobal})
	if !strings.Contains(sub, `'host=x dbname=it''s'`) {
		t.Fatalf("subscription DDL did not escape the connection string: %s", sub)
	}
	if !strings.Contains(sub, "copy_data = false") {
		t.Fatalf("subscription DDL lost copy_data = false, which is what keeps it forward-only: %s", sub)
	}
}

// ------------------------------------------------------------------ peer shape

func TestValidatePeerAddr(t *testing.T) {
	for _, good := range []string{
		"postgres://nexuscore@10.0.0.2:5432/nexuscore",
		"postgresql://nexuscore:pw@db/nexuscore?sslmode=require",
		"host=10.0.0.2 port=5432 dbname=nexuscore user=nexuscore",
		"dbname=nexuscore",
	} {
		if err := ValidatePeerAddr(good); err != nil {
			t.Errorf("ValidatePeerAddr(%q): %v", good, err)
		}
	}
	// The one wrong shape that is likely rather than merely possible: what
	// Part L's own documentation used as an example.
	for _, bad := range []string{"10.0.0.2:8080", "core-b", "", "   "} {
		err := ValidatePeerAddr(bad)
		if err == nil {
			t.Errorf("ValidatePeerAddr(%q) was accepted", bad)
			continue
		}
		if !strings.Contains(err.Error(), "NEXUSCORE_PEERS") {
			t.Errorf("ValidatePeerAddr(%q) error %q does not name the variable", bad, err)
		}
	}
	// And New refuses one, so it is a boot error rather than a surprise later.
	if _, err := New(Config{
		Role:  cluster.RoleServer,
		Peers: []cluster.Node{{ID: "10.0.0.2:8080", Addr: "10.0.0.2:8080"}},
	}); err == nil {
		t.Fatal("New accepted a host:port peer address")
	}
}

// Part L logs the peer list at startup, and this part turned a peer address
// into a connection string — so the log line that makes a wrongly-configured
// node visible must not also write a database password into every collected
// log. synccheck asserts the same thing against a real Core's output.
func TestRedactPeerAddr(t *testing.T) {
	for addr, want := range map[string]string{
		"postgres://user:hunter2@10.0.0.2:5432/nexuscore":  "postgres://user:***@10.0.0.2:5432/nexuscore",
		"postgresql://user:pw@db/nexuscore?sslmode=verify": "postgresql://user:***@db/nexuscore?sslmode=verify",
		"host=10.0.0.2 password=hunter2 dbname=nexuscore":  "host=10.0.0.2 password=*** dbname=nexuscore",
		"host=10.0.0.2 dbname=nexuscore password=hunter2":  "host=10.0.0.2 dbname=nexuscore password=***",
		"host=10.0.0.2 password='hu nter2' dbname=nc":      "host=10.0.0.2 password=*** dbname=nc",
		// A conninfo using client-cert auth carries two secrets, and
		// "sslpassword=" ends in "password=" — so a scan that stops at the
		// first match lands inside the wrong keyword. Both must go.
		"host=h sslpassword=certpw password=hunter2 dbname=n": "host=h sslpassword=*** password=*** dbname=n",
		"host=h sslpassword=certpw dbname=n":                  "host=h sslpassword=*** dbname=n",
		// Nothing to redact: left exactly as it was, so the log line is still
		// the address somebody configured.
		"postgres://user@10.0.0.2:5432/nexuscore": "postgres://user@10.0.0.2:5432/nexuscore",
		"host=10.0.0.2 dbname=nexuscore":          "host=10.0.0.2 dbname=nexuscore",
		"10.0.0.2:8080":                           "10.0.0.2:8080",
	} {
		if got := RedactPeerAddr(addr); got != want {
			t.Errorf("RedactPeerAddr(%q) = %q, want %q", addr, got, want)
		}
	}

	// Whatever the form, the secret itself must be gone.
	for _, addr := range []string{
		"postgres://user:hunter2@10.0.0.2:5432/nexuscore",
		"host=10.0.0.2 password=hunter2 dbname=nexuscore",
		"host=10.0.0.2 password='hunter2' dbname=nexuscore",
		"host=10.0.0.2 sslpassword=hunter2 dbname=nexuscore",
		"host=10.0.0.2 sslpassword=hunter2 password=hunter2 dbname=nexuscore",
	} {
		if strings.Contains(RedactPeerAddr(addr), "hunter2") {
			t.Errorf("RedactPeerAddr(%q) still contains the password", addr)
		}
	}
}

// ------------------------------------------------------------------ read-only

func TestManagerIsReadOnly(t *testing.T) {
	m, err := New(Config{
		Role:    cluster.RoleServer,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: "p", Addr: "dbname=a"}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.Modules()[0] = "tampered"
	if m.Modules()[0] != "discord" {
		t.Fatal("mutating the returned module list changed the Manager")
	}
	m.Peers()[0].Addr = "tampered"
	if m.Peers()[0].Addr != "dbname=a" {
		t.Fatal("mutating the returned peer list changed the Manager")
	}
}

// ---------------------------------------------------------------------- Apply

// fakeApplier records what Apply asked it to do, so the startup sequence can be
// checked without a PostgreSQL. synccheck then checks the same sequence against
// two real ones.
type fakeApplier struct {
	ready error

	existingPubs []string
	peerPubs     map[string][]string
	peerErr      map[string]error
	createErr    map[string]error

	subs map[string][]string

	log []string
}

func newFakeApplier() *fakeApplier {
	return &fakeApplier{
		peerPubs:  map[string][]string{},
		peerErr:   map[string]error{},
		createErr: map[string]error{},
		subs:      map[string][]string{},
	}
}

func (f *fakeApplier) LogicalReplicationReady(context.Context) error {
	f.log = append(f.log, "ready")
	return f.ready
}

func (f *fakeApplier) EnsurePublications(_ context.Context, pubs []Publication) ([]string, []string, error) {
	var created []string
	want := map[string]bool{}
	for _, p := range pubs {
		want[p.Name] = true
		if !contains(f.existingPubs, p.Name) {
			created = append(created, p.Name)
		}
	}
	var dropped []string
	for _, e := range f.existingPubs {
		if !want[e] {
			dropped = append(dropped, e)
		}
	}
	f.log = append(f.log, "publications")
	return created, dropped, nil
}

func (f *fakeApplier) PeerPublications(_ context.Context, conninfo string) ([]string, error) {
	f.log = append(f.log, "peer:"+conninfo)
	if err := f.peerErr[conninfo]; err != nil {
		return nil, err
	}
	return f.peerPubs[conninfo], nil
}

func (f *fakeApplier) SubscriptionPublications(_ context.Context, name string) ([]string, bool, error) {
	pubs, ok := f.subs[name]
	return pubs, ok, nil
}

func (f *fakeApplier) CreateSubscription(_ context.Context, name, _ string, pubs []string) error {
	f.log = append(f.log, "create:"+name)
	if err := f.createErr[name]; err != nil {
		return err
	}
	f.subs[name] = pubs
	return nil
}

func (f *fakeApplier) DropSubscription(_ context.Context, name string) error {
	f.log = append(f.log, "drop:"+name)
	delete(f.subs, name)
	return nil
}

func TestApplyCreatesThenSubscribes(t *testing.T) {
	peer := "host=10.0.0.2 dbname=nexuscore"
	f := newFakeApplier()
	f.peerPubs[peer] = []string{PubGlobal, PubAll, "nexuscore_sync_module_discord"}

	m, err := New(Config{
		Role:    cluster.RoleServer,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: peer, Addr: peer}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rep, err := m.Apply(context.Background(), f)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Publications before peers: a two-node cluster brought up together has to
	// have something for the other side to discover.
	if strings.Join(f.log[:2], ",") != "ready,publications" {
		t.Fatalf("Apply did %v; readiness and publications come first", f.log)
	}
	if len(rep.Peers) != 1 || rep.Peers[0].Action != "created" {
		t.Fatalf("peer report = %+v, want one created", rep.Peers)
	}
	want := []string{PubGlobal, "nexuscore_sync_module_discord"}
	if strings.Join(rep.Peers[0].Publications, ",") != strings.Join(want, ",") {
		t.Fatalf("subscribed to %v, want %v", rep.Peers[0].Publications, want)
	}
	// The connection string can carry a password, so the loggable name is not
	// the address.
	if rep.Peers[0].Name != SubscriptionName(peer) {
		t.Fatalf("peer report name = %q", rep.Peers[0].Name)
	}
}

// Re-running must not re-create a subscription that is already right: with
// copy_data = false, dropping and re-creating one silently loses every change
// that happened in the gap.
func TestApplyIsIdempotent(t *testing.T) {
	peer := "host=10.0.0.2 dbname=nexuscore"
	f := newFakeApplier()
	f.peerPubs[peer] = []string{PubGlobal, PubAll, "nexuscore_sync_module_discord"}

	m, _ := New(Config{
		Role:    cluster.RoleServer,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: peer, Addr: peer}},
	})
	if _, err := m.Apply(context.Background(), f); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	f.existingPubs = []string{PubGlobal, PubAll, "nexuscore_sync_module_discord"}
	f.log = nil

	rep, err := m.Apply(context.Background(), f)
	if err != nil {
		t.Fatalf("Apply (again): %v", err)
	}
	if rep.Peers[0].Action != "unchanged" {
		t.Fatalf("second Apply reported %q, want unchanged", rep.Peers[0].Action)
	}
	for _, entry := range f.log {
		if strings.HasPrefix(entry, "drop:") || strings.HasPrefix(entry, "create:") {
			t.Fatalf("second Apply touched the subscription: %v", f.log)
		}
	}
	if len(rep.PublicationsCreated) != 0 {
		t.Fatalf("second Apply created publications again: %v", rep.PublicationsCreated)
	}

	// PostgreSQL returns the publication list in its own order, so a
	// difference in order alone must not count as a change.
	f.subs[SubscriptionName(peer)] = []string{"nexuscore_sync_module_discord", PubGlobal}
	rep, err = m.Apply(context.Background(), f)
	if err != nil {
		t.Fatalf("Apply (reordered): %v", err)
	}
	if rep.Peers[0].Action != "unchanged" {
		t.Fatalf("a reordered publication list reported %q, want unchanged", rep.Peers[0].Action)
	}
}

// A role change is a restart, and the restart has to move the subscription with
// it — otherwise a node promoted to aggregate keeps receiving a server's slice.
func TestApplyReplacesWhenTheWantedSetChanges(t *testing.T) {
	peer := "host=10.0.0.2 dbname=nexuscore"
	f := newFakeApplier()
	f.peerPubs[peer] = []string{PubGlobal, PubAll, "nexuscore_sync_module_discord"}
	f.subs[SubscriptionName(peer)] = []string{PubGlobal, "nexuscore_sync_module_discord"}

	agg, _ := New(Config{
		Role:    cluster.RoleServerAggregate,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: peer, Addr: peer}},
	})
	rep, err := agg.Apply(context.Background(), f)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if rep.Peers[0].Action != "replaced" {
		t.Fatalf("action = %q, want replaced", rep.Peers[0].Action)
	}
	if strings.Join(f.subs[SubscriptionName(peer)], ",") != PubAll {
		t.Fatalf("subscription now names %v, want %q", f.subs[SubscriptionName(peer)], PubAll)
	}
}

// A peer offering nothing this node wants leaves no subscription behind: an
// empty one is a slot on the peer holding WAL nobody will read.
func TestApplyDropsASubscriptionWithNothingLeftToWant(t *testing.T) {
	peer := "host=10.0.0.2 dbname=nexuscore"
	f := newFakeApplier()
	f.peerPubs[peer] = nil
	f.subs[SubscriptionName(peer)] = []string{PubGlobal}

	m, _ := New(Config{
		Role:    cluster.RoleServer,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: peer, Addr: peer}},
	})
	rep, err := m.Apply(context.Background(), f)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if rep.Peers[0].Action != "dropped" {
		t.Fatalf("action = %q, want dropped", rep.Peers[0].Action)
	}
	if _, ok := f.subs[SubscriptionName(peer)]; ok {
		t.Fatal("the subscription survived")
	}
}

// One unreachable peer must not stop the others, or stop the Core — the same
// call Manager.StartAll makes about a module that will not start.
func TestApplyIsolatesAFailingPeer(t *testing.T) {
	bad := "host=10.255.255.1 dbname=nexuscore"
	good := "host=10.0.0.3 dbname=nexuscore"
	f := newFakeApplier()
	f.peerErr[bad] = errors.New("connection refused")
	f.peerPubs[good] = []string{PubGlobal, PubAll}

	m, _ := New(Config{
		Role:    cluster.RoleServer,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: bad, Addr: bad}, {ID: good, Addr: good}},
	})
	rep, err := m.Apply(context.Background(), f)
	if err == nil {
		t.Fatal("Apply hid an unreachable peer")
	}
	if !strings.Contains(err.Error(), SubscriptionName(bad)) {
		t.Fatalf("the error %q does not name the failing peer's subscription", err)
	}
	if len(rep.Peers) != 1 || rep.Peers[0].Name != SubscriptionName(good) {
		t.Fatalf("the reachable peer was not reported: %+v", rep.Peers)
	}
}

// A client-only node never publishes or subscribes, and says so rather than
// quietly doing nothing.
func TestApplyRefusesClientOnly(t *testing.T) {
	f := newFakeApplier()
	m, _ := New(Config{Role: cluster.RoleClientOnly, Modules: []string{"discord"}})
	if _, err := m.Apply(context.Background(), f); !errors.Is(err, ErrNotParticipating) {
		t.Fatalf("Apply on a client-only node returned %v, want ErrNotParticipating", err)
	}
	if len(f.log) != 0 {
		t.Fatalf("a client-only node touched the database: %v", f.log)
	}
}

// wal_level is checked before anything is created, because CREATE PUBLICATION
// succeeds on a server that will never stream and then nothing says why.
func TestApplyChecksReadinessFirst(t *testing.T) {
	f := newFakeApplier()
	f.ready = fmt.Errorf("wal_level is \"replica\"")
	m, _ := New(Config{Role: cluster.RoleServer, Modules: []string{"discord"}})
	if _, err := m.Apply(context.Background(), f); err == nil {
		t.Fatal("Apply proceeded on a server that cannot stream")
	}
	if strings.Join(f.log, ",") != "ready" {
		t.Fatalf("Apply did %v after the readiness check failed", f.log)
	}
}

// Replacing a subscription is drop-then-create, and the drop commits first. If
// the create fails the peer is left with no subscription at all — and with
// copy_data = false there is no back-fill, so everything written on that peer
// from that moment until a restart that succeeds is lost permanently. The only
// visible symptom was one error line that said nothing about any of it.
func TestAFailedReplaceNamesTheDataLossWindow(t *testing.T) {
	peer := "host=10.0.0.2 dbname=nexuscore"
	name := SubscriptionName(peer)
	f := newFakeApplier()
	f.peerPubs[peer] = []string{PubGlobal, PubAll, "nexuscore_sync_module_discord"}
	f.subs[name] = []string{PubGlobal, "nexuscore_sync_module_discord"}
	f.createErr[name] = errors.New("connection refused")

	agg, err := New(Config{
		Role:    cluster.RoleServerAggregate,
		Modules: []string{"discord"},
		Peers:   []cluster.Node{{ID: peer, Addr: peer}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := agg.Apply(context.Background(), f); err == nil {
		t.Fatal("Apply hid a replace that left the peer with no subscription")
	} else {
		for _, want := range []string{name, "no subscription", "back-fill"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not mention %q, so the log does not name the window: %v", want, err)
			}
		}
	}
	if _, ok := f.subs[name]; ok {
		t.Fatal("the subscription survived, so this test is not exercising the drop")
	}
}
