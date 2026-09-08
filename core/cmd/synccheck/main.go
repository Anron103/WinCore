// Command synccheck is the end-to-end verification for the Sync Manager
// (core/internal/sync, Plan M).
//
// Plan M is the first part in this repo that cannot be verified alone, and that
// is stated in the plan rather than discovered here: replication needs a second
// node, the same way pgstore needed a real PostgreSQL rather than a careful
// reading. So this harness is in two halves, and only the first always runs.
//
// The offline half needs nothing but the Core binary, and checks the three ways
// a node can be configured to replicate and be unable to — each of which must
// be a boot failure naming what is wrong, because a node that was told to
// replicate and quietly did not is a node whose missing data nobody notices
// until they go looking for it.
//
// The two-node half needs two real PostgreSQL databases, given as
// NEXUSCORE_SYNC_TEST_DB_A and NEXUSCORE_SYNC_TEST_DB_B, both with
// deploy/migrations applied and both running wal_level = logical. It starts two
// real Core processes, one against each, lets them set up their own
// publications and subscriptions, and then writes rows on A through pgstore and
// watches what does and does not appear on B. Without both variables it skips,
// the way the pgstore tests and discordcheck's live half do — and says so,
// rather than passing quietly and leaving the impression the feature was
// checked.
//
// What the two-node half proves:
//
//   - a row for a module both nodes run arrives;
//   - a row for a module only the publisher runs does not, which is the
//     module-match filter doing its job rather than everything replicating;
//   - a global row arrives whatever modules the subscriber runs;
//   - a local-only row arrives nowhere, under either role — the hard opt-out;
//   - a server+aggregate subscriber receives the module it does not run, which
//     is the one behaviour that makes the third role different from server
//     rather than a second spelling of it;
//   - restarting a Core changes nothing, because a subscription re-created on
//     every boot would silently lose whatever happened in the gap;
//   - and with NEXUSCORE_SYNC_ENABLED unset, a node with a role and peers
//     creates nothing at all: off means off.
//
// It is a proof harness, not part of Core.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"nexuscore/core/internal/cluster"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/store/pgstore"
	coresync "nexuscore/core/internal/sync"
)

// The module sets the two nodes run. They overlap in exactly one module and
// differ in one each, which is what makes "only what both run crosses" a
// statement with evidence on both sides rather than a happy accident.
var (
	modulesA = []string{"discord", "obsidian"}
	modulesB = []string{"discord", "telegram"}
)

// peerPassword is planted in an unreachable peer's connection string so that
// "a peer's password never reaches the log" is checkable whatever the real test
// databases are configured with. It secures nothing.
const peerPassword = "synccheck-not-a-real-password"

func main() {
	coreBin := flag.String("core", "", "path to the built nexuscore binary")
	flag.Parse()
	if *coreBin == "" {
		fmt.Fprintln(os.Stderr, "synccheck: -core <binary> is required (go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore)")
		os.Exit(2)
	}

	if err := run(*coreBin); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	// This line claims only the half that always runs. The two-node half reports
	// itself line by line above, and says SKIP when it did not run — so a
	// summary that also spoke for it would be the one sentence in this output
	// that is untrue exactly when somebody is reading it to find out why.
	fmt.Println("PASS: sync refuses every configuration it cannot honour")
}

func run(coreBin string) error {
	for _, step := range []func(string) error{
		checkDecision,
		checkRefusesClientOnly,
		checkRefusesMemstore,
		checkRefusesHostPortPeer,
	} {
		if err := step(coreBin); err != nil {
			return err
		}
	}

	dsnA, dsnB := os.Getenv("NEXUSCORE_SYNC_TEST_DB_A"), os.Getenv("NEXUSCORE_SYNC_TEST_DB_B")
	if dsnA == "" || dsnB == "" {
		fmt.Println("SKIP         the two-node half: set NEXUSCORE_SYNC_TEST_DB_A and NEXUSCORE_SYNC_TEST_DB_B to two")
		fmt.Println("             separate PostgreSQL 15+ databases with deploy/migrations applied and")
		fmt.Println("             wal_level = logical. Nothing about replication itself was checked.")
		return nil
	}

	err := checkTwoNodes(coreBin, dsnA, dsnB)
	var un *unreachableError
	if errors.As(err, &un) {
		// A pointer to a database that is not there is not a replication
		// defect, and reporting it as one costs an hour every time.
		//
		// The variables are how an operator asks for this half, so "set" was
		// taken as "wanted" and anything after it as a finding. That oracle is
		// wrong at one point: MANUAL_TESTS §6 removes its two containers at
		// teardown and the shell goes on naming them, so the *next* run of
		// ./autotest.sh in that window fails a step about replication because
		// of a container that was deliberately deleted. It was diagnosed once
		// as KB-60 and fixed by adding an `unset` to two teardowns, which is a
		// fix that only works on the run where somebody remembers.
		//
		// Nothing stops being checked here. A database that never answered was
		// never checked, whichever word this prints; what changes is that the
		// word is true, and that it names the way out. A database that *does*
		// answer and then misbehaves still fails, which is the case this
		// harness exists for.
		fmt.Printf("SKIP         the two-node half: %s names %s, and nothing is listening there.\n", un.variable, un.address)
		fmt.Println("             That is a stale pointer, not a replication failure — MANUAL_TESTS §6's")
		fmt.Println("             teardown removes the containers and the shell keeps the variables. Clear")
		fmt.Println("             them, or start the databases again, and run this step once more:")
		fmt.Println("               unset NEXUSCORE_SYNC_TEST_DB_A NEXUSCORE_SYNC_TEST_DB_B")
		fmt.Println("             Nothing about replication itself was checked.")
		return nil
	}
	return err
}

// unreachableError says a test database could not be dialled at all, which is a
// different thing from a test database that answered and then disagreed.
//
// It carries the variable and the address rather than only wrapping, because
// the operator's next action depends on which of the two it was and the address
// is what tells them: "host.docker.internal" resolved to a LAN address is §6
// working as designed, and a stale one is the whole diagnosis.
type unreachableError struct {
	variable string
	address  string
	err      error
}

func (e *unreachableError) Error() string {
	return fmt.Sprintf("two-node: %s (%s) could not be reached: %v", e.variable, e.address, e.err)
}

func (e *unreachableError) Unwrap() error { return e.err }

// openTestDB opens one of the two test databases, separating "not there" from
// "there and wrong".
//
// pgstore.Unreachable draws that line and carries the reasoning: the question
// is asked of the error's *type*, because connection-refused reads differently
// on every platform and a check that greps for one platform's wording behaves
// differently depending on who runs it. It used to be asked here, and asked
// slightly wrong — any *net.OpError counted, so a server that accepted the
// connection and then dropped it mid-handshake (Op "read") was reported as
// nothing listening, contradicting the promise three comments below that a
// database which answers and then misbehaves still fails.
func openTestDB(ctx context.Context, variable, dsn string) (*pgstore.Store, error) {
	st, err := pgstore.Open(ctx, dsn)
	if err == nil {
		return st, nil
	}
	if pgstore.Unreachable(err) {
		// Addr is nil when the name never resolved — the same answer to the same
		// question, and it must not be a nil dereference inside the diagnosis of
		// an unreachable host. DNSError carries the host that failed to resolve,
		// which is the useful half and, unlike the DSN, carries no password:
		// this harness plants one specifically to prove credentials stay out of
		// output, so it may not leak one in its own error path.
		address := "an address that does not resolve"
		var opErr *net.OpError
		var dnsErr *net.DNSError
		switch {
		case errors.As(err, &opErr) && opErr.Addr != nil:
			address = opErr.Addr.String()
		case errors.As(err, &dnsErr) && dnsErr.Name != "":
			address = dnsErr.Name
		}
		return nil, &unreachableError{variable: variable, address: address, err: err}
	}
	return nil, fmt.Errorf("two-node: opening %s: %w", variable, err)
}

// ---------------------------------------------------------- the offline half

// The first assertion this part owes, per ROADMAP part 6: a server+aggregate
// node must do something a server node does not, or the third role is
// documentation pretending to be configuration.
func checkDecision(string) error {
	offers := []string{coresync.PubGlobal, coresync.PubAll,
		coresync.ModulePublication("discord"), coresync.ModulePublication("obsidian")}

	server, err := coresync.New(coresync.Config{Role: cluster.RoleServer, Modules: modulesB})
	if err != nil {
		return fmt.Errorf("decision: sync.New(server): %w", err)
	}
	aggregate, err := coresync.New(coresync.Config{Role: cluster.RoleServerAggregate, Modules: modulesB})
	if err != nil {
		return fmt.Errorf("decision: sync.New(aggregate): %w", err)
	}

	if server.Keeps(coresync.ScopeModuleMatch, "obsidian") {
		return errors.New("decision: a server node kept a row for a module it does not run")
	}
	if !aggregate.Keeps(coresync.ScopeModuleMatch, "obsidian") {
		return errors.New(
			"decision: a server+aggregate node did not keep a row for a module it does not run; " +
				"the third role has no behaviour and should be deleted rather than documented")
	}
	if got := strings.Join(aggregate.Wants(offers), ","); got != coresync.PubAll {
		return fmt.Errorf("decision: an aggregate node asked for %q, want %q", got, coresync.PubAll)
	}
	if got := strings.Join(server.Wants(offers), ","); got == strings.Join(aggregate.Wants(offers), ",") {
		return fmt.Errorf("decision: server and server+aggregate asked for the same thing (%q)", got)
	}

	// The hard opt-out, checked where it is actually enforced — in the filters,
	// rather than in a Go branch that a role could get past.
	for _, role := range []cluster.Role{cluster.RoleServer, cluster.RoleServerAggregate} {
		m, err := coresync.New(coresync.Config{Role: role, Modules: modulesA})
		if err != nil {
			return fmt.Errorf("decision: sync.New(%s): %w", role, err)
		}
		for _, p := range m.Publications() {
			if strings.Contains(p.Where, string(coresync.ScopeLocalOnly)) {
				return fmt.Errorf(
					"decision: publication %q mentions local-only at all (%s); no publication should "+
						"have to name it, because none should be able to select it", p.Name, p.Where)
			}
		}
		for _, mod := range append(append([]string{}, modulesA...), modulesB...) {
			if m.Keeps(coresync.ScopeLocalOnly, mod) {
				return fmt.Errorf("decision: role %s kept a local-only row for %s", role, mod)
			}
		}
	}

	fmt.Println("decision     an aggregate node keeps a module it does not run; no publication can select a local-only row")
	return nil
}

// A client-only node never participates. Asked to, it must say so at boot —
// silently ignoring the request is how a machine ends up believed to be
// replicating when it is not.
func checkRefusesClientOnly(coreBin string) error {
	body, err := bootAndExpectFailure(coreBin, map[string]string{
		"NEXUSCORE_ROLE":         "client-only",
		"NEXUSCORE_SYNC_ENABLED": "true",
		"NEXUSCORE_PEERS":        "host=127.0.0.1 dbname=nexuscore",
	})
	if err != nil {
		return fmt.Errorf("refuses-role: %w", err)
	}
	for _, want := range []string{"NEXUSCORE_SYNC_ENABLED", "NEXUSCORE_ROLE", "client-only"} {
		if !strings.Contains(body, want) {
			return fmt.Errorf("refuses-role: the failure does not mention %q:\n%s", want, body)
		}
	}
	fmt.Println("refuses-role  a client-only node asked to sync refuses at boot, naming both variables")
	return nil
}

// memstore cannot replicate to anything. Asked to, the Core must refuse and
// name the store rather than warn and carry on: unlike task reporting, here
// something was explicitly switched on.
func checkRefusesMemstore(coreBin string) error {
	body, err := bootAndExpectFailure(coreBin, map[string]string{
		"NEXUSCORE_ROLE":         "server",
		"NEXUSCORE_SYNC_ENABLED": "true",
	})
	if err != nil {
		return fmt.Errorf("refuses-store: %w", err)
	}
	for _, want := range []string{"NEXUSCORE_SYNC_ENABLED", "NEXUSCORE_DATABASE_URL", "memory"} {
		if !strings.Contains(body, want) {
			return fmt.Errorf("refuses-store: the failure does not mention %q:\n%s", want, body)
		}
	}
	fmt.Println("refuses-store a memstore Core asked to sync refuses at boot, naming the store")
	return nil
}

// Part L's own documentation used "10.0.0.2:8080" as a peer address, and from
// this part a peer is a database. That value has to stop the Core rather than
// travel into PostgreSQL and come back as a message about a database name.
func checkRefusesHostPortPeer(coreBin string) error {
	body, err := bootAndExpectFailure(coreBin, map[string]string{
		"NEXUSCORE_ROLE":         "server",
		"NEXUSCORE_SYNC_ENABLED": "true",
		"NEXUSCORE_DATABASE_URL": "postgres://nobody@127.0.0.1:1/nexuscore?sslmode=disable&connect_timeout=2",
		"NEXUSCORE_PEERS":        "10.0.0.2:8080",
	})
	if err != nil {
		return fmt.Errorf("refuses-peer: %w", err)
	}
	if !strings.Contains(body, "NEXUSCORE_PEERS") || !strings.Contains(body, "10.0.0.2:8080") {
		return fmt.Errorf("refuses-peer: the failure does not name the variable and the value:\n%s", body)
	}
	fmt.Println("refuses-peer  a host:port peer address is refused at boot, naming the variable")
	return nil
}

// ---------------------------------------------------------- the two-node half

func checkTwoNodes(coreBin, dsnA, dsnB string) error {
	ctx := context.Background()

	stA, err := openTestDB(ctx, "NEXUSCORE_SYNC_TEST_DB_A", dsnA)
	if err != nil {
		return err
	}
	defer stA.Close()
	stB, err := openTestDB(ctx, "NEXUSCORE_SYNC_TEST_DB_B", dsnB)
	if err != nil {
		return err
	}
	defer stB.Close()

	for name, st := range map[string]*pgstore.Store{"A": stA, "B": stB} {
		if err := st.LogicalReplicationReady(ctx); err != nil {
			return fmt.Errorf("two-node: database %s: %w", name, err)
		}
	}
	if err := resetSync(ctx, stA, stB, dsnA, dsnB); err != nil {
		return err
	}

	// Node A publishes; node B subscribes as a plain server. A runs discord and
	// obsidian, B runs discord and telegram, so the one module they share is
	// discord and each has one the other does not.
	stopA, logA, err := startCore(coreBin, coreConfig{
		dsn: dsnA, role: "server", modules: modulesA, sync: true,
	})
	if err != nil {
		return fmt.Errorf("two-node: starting node A: %w", err)
	}
	defer stopA()
	if _, err := waitForLine(logA, "nexuscore: listening", 45*time.Second); err != nil {
		return fmt.Errorf("two-node: node A never listened: %w\n%s", err, logA.String())
	}
	line, err := waitForLine(logA, "sync manager", 15*time.Second)
	if err != nil {
		return fmt.Errorf("two-node: node A logged no sync line: %w\n%s", err, logA.String())
	}
	for _, want := range []string{coresync.PubGlobal, coresync.PubAll, coresync.ModulePublication("discord")} {
		if !strings.Contains(line, want) {
			return fmt.Errorf("two-node: node A does not publish %q: %s", want, line)
		}
	}
	fmt.Println("publishes    node A came up as a server and offers global, all and one publication per module")

	// Node B is given a second peer that cannot be reached and carries a
	// password, which buys two assertions for one process. One unreachable
	// peer must not stop the reachable one or the Core — the same call
	// StartAll makes about a module that will not start — and the password in
	// it must not reach the log whether or not the real test databases happen
	// to need one. Port 1 refuses immediately rather than hanging, so this
	// costs no startup time.
	// Both secrets, in the order that used to defeat the redactor: "sslpassword="
	// ends in "password=", so a scan that stopped at the first match found this
	// one, decided it was not a keyword, and logged the whole string.
	const deadPeer = "host=127.0.0.1 port=1 dbname=nexuscore sslpassword=" + peerPassword +
		" password=" + peerPassword

	stopB, logB, err := startCore(coreBin, coreConfig{
		dsn: dsnB, role: "server", modules: modulesB, peers: []string{dsnA, deadPeer}, sync: true,
	})
	if err != nil {
		return fmt.Errorf("two-node: starting node B: %w", err)
	}
	defer stopB()
	if _, err := waitForLine(logB, "nexuscore: listening", 45*time.Second); err != nil {
		return fmt.Errorf("two-node: node B never listened: %w\n%s", err, logB.String())
	}
	peerLine, err := waitForLine(logB, "sync peer", 30*time.Second)
	if err != nil {
		return fmt.Errorf("two-node: node B logged no peer line: %w\n%s", err, logB.String())
	}
	if !strings.Contains(peerLine, "action=created") {
		return fmt.Errorf("two-node: node B's subscription was not created: %s", peerLine)
	}
	for _, want := range []string{coresync.PubGlobal, coresync.ModulePublication("discord")} {
		if !strings.Contains(peerLine, want) {
			return fmt.Errorf("two-node: node B did not subscribe to %q: %s", want, peerLine)
		}
	}
	if strings.Contains(peerLine, coresync.ModulePublication("obsidian")) {
		return fmt.Errorf("two-node: node B subscribed to a module it does not run: %s", peerLine)
	}
	// A connection string can carry a password, so the peer must appear in the
	// log redacted. Whether these test databases happen to need a password is
	// not this harness's business, so the check is written against what
	// redaction would do to *this* address: the redacted form must be there —
	// a membership line that dropped the peers would be a different regression
	// — and the raw form must not be, whenever the two differ.
	redactedA := coresync.RedactPeerAddr(dsnA)
	if !strings.Contains(logB.String(), redactedA) {
		return fmt.Errorf("two-node: node B did not log its peer at all:\n%s", logB.String())
	}
	if redactedA != dsnA && strings.Contains(logB.String(), dsnA) {
		return errors.New("two-node: node B logged a peer's connection string with the password still in it")
	}
	if strings.Contains(logB.String(), peerPassword) {
		return errors.New(
			"two-node: node B wrote a peer's database password into its log, where it will be " +
				"collected, shipped and kept")
	}
	if !strings.Contains(logB.String(), coresync.SubscriptionName(deadPeer)) {
		return fmt.Errorf("two-node: node B said nothing about the peer it could not reach:\n%s", logB.String())
	}
	fmt.Println("peer-secret  the unreachable peer was reported by name, with its password nowhere in the log")
	fmt.Println("subscribes   node B subscribed to global and to the one module both nodes run, and to nothing else")

	// Everything below is written *after* both subscriptions exist, because a
	// subscription is forward-only by design (copy_data = false).
	tag := fmt.Sprintf("sync-%d", time.Now().UnixNano())
	rows := []struct {
		module string
		scope  coresync.Scope
		want   bool
		why    string
	}{
		{"discord", coresync.ScopeModuleMatch, true, "a module both nodes run"},
		{"obsidian", coresync.ScopeModuleMatch, false, "a module only node A runs"},
		{"obsidian", coresync.ScopeGlobal, true, "global, whatever modules B runs"},
		{"discord", coresync.ScopeLocalOnly, false, "local-only, on a module B does run"},
		{"obsidian", coresync.ScopeLocalOnly, false, "local-only, on a module B does not"},
	}
	for i, r := range rows {
		if _, err := stA.SaveRecord(ctx, store.Record{
			ModuleID:   r.module,
			RecordType: recordType(tag, r.scope),
			Payload:    []byte(fmt.Sprintf(`{"n":%d}`, i)),
			SyncScope:  string(r.scope),
		}); err != nil {
			return fmt.Errorf("two-node: writing (%s, %s) on node A: %w", r.module, r.scope, err)
		}
	}

	for _, r := range rows {
		arrived, err := waitForRecord(ctx, stB, r.module, recordType(tag, r.scope), r.want)
		if err != nil {
			return fmt.Errorf("two-node: reading node B: %w", err)
		}
		if arrived != r.want {
			verb, should := "did not arrive", "should have"
			if arrived {
				verb, should = "arrived", "should not have"
			}
			return fmt.Errorf("two-node: a (%s, %s) row %s on node B — %s, so it %s",
				r.module, r.scope, verb, r.why, should)
		}
	}
	fmt.Println("replicates   the shared module's row and the global row crossed to node B")
	fmt.Println("filtered     the row for a module only node A runs did not")
	fmt.Println("local-only   neither local-only row crossed, on either module")

	// A restart must change nothing. A subscription dropped and re-created on
	// every boot would, with copy_data = false, silently lose every change that
	// happened while the Core was down.
	stopB()
	stopB2, logB2, err := startCore(coreBin, coreConfig{
		dsn: dsnB, role: "server", modules: modulesB, peers: []string{dsnA}, sync: true,
	})
	if err != nil {
		return fmt.Errorf("two-node: restarting node B: %w", err)
	}
	defer stopB2()
	peerLine, err = waitForLine(logB2, "sync peer", 45*time.Second)
	if err != nil {
		return fmt.Errorf("two-node: node B logged no peer line on restart: %w\n%s", err, logB2.String())
	}
	if !strings.Contains(peerLine, "action=unchanged") {
		return fmt.Errorf(
			"two-node: restarting node B reported %q; a subscription re-created on every boot loses "+
				"whatever happened while the Core was down", strings.TrimSpace(peerLine))
	}
	fmt.Println("idempotent   restarting node B left its subscription exactly as it was")

	// Promote B to server+aggregate. Rows filtered out before are not
	// back-filled — forward-only is the rule — so this writes new ones.
	stopB2()
	stopB3, logB3, err := startCore(coreBin, coreConfig{
		dsn: dsnB, role: "server+aggregate", modules: modulesB, peers: []string{dsnA}, sync: true,
	})
	if err != nil {
		return fmt.Errorf("two-node: restarting node B as an aggregate: %w", err)
	}
	defer stopB3()
	peerLine, err = waitForLine(logB3, "sync peer", 45*time.Second)
	if err != nil {
		return fmt.Errorf("two-node: aggregate node B logged no peer line: %w\n%s", err, logB3.String())
	}
	if !strings.Contains(peerLine, "action=replaced") || !strings.Contains(peerLine, coresync.PubAll) {
		return fmt.Errorf("two-node: an aggregate node B did not switch to %q: %s", coresync.PubAll, peerLine)
	}

	aggTag := fmt.Sprintf("agg-%d", time.Now().UnixNano())
	for _, r := range []struct {
		module string
		scope  coresync.Scope
		want   bool
	}{
		{"obsidian", coresync.ScopeModuleMatch, true}, // the module B does not run
		{"discord", coresync.ScopeLocalOnly, false},   // still never leaves A
	} {
		if _, err := stA.SaveRecord(ctx, store.Record{
			ModuleID:   r.module,
			RecordType: recordType(aggTag, r.scope),
			SyncScope:  string(r.scope),
		}); err != nil {
			return fmt.Errorf("two-node: writing (%s, %s) on node A: %w", r.module, r.scope, err)
		}
		arrived, err := waitForRecord(ctx, stB, r.module, recordType(aggTag, r.scope), r.want)
		if err != nil {
			return fmt.Errorf("two-node: reading node B: %w", err)
		}
		if arrived != r.want {
			if r.want {
				return fmt.Errorf(
					"two-node: an aggregate node B did not receive a (%s, %s) row; the aggregate role "+
						"has no behaviour a server role does not", r.module, r.scope)
			}
			return fmt.Errorf(
				"two-node: a (%s, %s) row reached an aggregate node; local-only is supposed to be a "+
					"hard opt-out no role gets past", r.module, r.scope)
		}
	}
	fmt.Println("aggregate    node B as server+aggregate received the module it does not run, and still no local-only row")

	// Off means off: the same node, with the same role and the same peer,
	// creates nothing when sync is not switched on.
	stopB3()
	if err := resetSync(ctx, stA, stB, dsnA, dsnB); err != nil {
		return err
	}
	stopB4, logB4, err := startCore(coreBin, coreConfig{
		dsn: dsnB, role: "server+aggregate", modules: modulesB, peers: []string{dsnA}, sync: false,
	})
	if err != nil {
		return fmt.Errorf("two-node: starting node B with sync off: %w", err)
	}
	defer stopB4()
	if _, err := waitForLine(logB4, "nexuscore: listening", 45*time.Second); err != nil {
		return fmt.Errorf("two-node: node B never listened with sync off: %w\n%s", err, logB4.String())
	}
	time.Sleep(2 * time.Second)
	if strings.Contains(logB4.String(), "sync manager") {
		return fmt.Errorf("two-node: a Core with NEXUSCORE_SYNC_ENABLED unset ran the Sync Manager:\n%s", logB4.String())
	}
	if _, exists, err := stB.SubscriptionPublications(ctx, coresync.SubscriptionName(dsnA)); err != nil {
		return fmt.Errorf("two-node: reading node B's subscriptions: %w", err)
	} else if exists {
		return errors.New("two-node: a Core with sync off created a subscription anyway")
	}
	fmt.Println("sync-off     with NEXUSCORE_SYNC_ENABLED unset, the same node created no subscription at all")
	return nil
}

// recordType keeps each row in this run individually findable. ListRecords
// narrows by (module_id, record_type), and two rows for one module differing
// only in scope would otherwise be indistinguishable on the receiving side —
// "did the global one arrive" has to be answerable without "and not the
// local-only one" being the same query.
func recordType(tag string, scope coresync.Scope) string { return tag + "-" + string(scope) }

// resetSync removes whatever a previous run left behind, so "created" and
// "unchanged" mean what they say. Subscriptions first: dropping one also drops
// its slot on the publisher, and a publication cannot be dropped while a
// subscription is streaming from it.
func resetSync(ctx context.Context, stA, stB *pgstore.Store, dsnA, dsnB string) error {
	for st, peer := range map[*pgstore.Store]string{stA: dsnB, stB: dsnA} {
		name := coresync.SubscriptionName(peer)
		_, exists, err := st.SubscriptionPublications(ctx, name)
		if err != nil {
			return fmt.Errorf("two-node: reset: %w", err)
		}
		if exists {
			if err := st.DropSubscription(ctx, name); err != nil {
				return fmt.Errorf("two-node: reset: %w", err)
			}
		}
	}
	for _, st := range []*pgstore.Store{stA, stB} {
		if _, _, err := st.EnsurePublications(ctx, nil); err != nil {
			return fmt.Errorf("two-node: reset: %w", err)
		}
	}
	return nil
}

// waitForRecord polls node B for a record. It waits longer when the row is
// expected than when it is not: proving something arrived needs patience,
// proving something did not needs only enough time that its absence is not
// merely earliness — and the rows that should not arrive are written in the
// same batch as the ones that should, so by the time the first has landed the
// others have had their chance.
func waitForRecord(ctx context.Context, st *pgstore.Store, moduleID, recType string, expected bool) (bool, error) {
	timeout := 30 * time.Second
	if !expected {
		timeout = 8 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		recs, err := st.ListRecords(ctx, moduleID, recType, 0)
		if err != nil {
			return false, err
		}
		if len(recs) > 0 {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// ------------------------------------------------------------- the plumbing

type coreConfig struct {
	dsn     string
	role    string
	modules []string
	peers   []string
	sync    bool
}

// startCore spawns a real Core and returns a stop function and its captured
// output. The stop function is safe to call more than once, because several
// checks stop a node early and every one of them is also deferred.
func startCore(coreBin string, c coreConfig) (func(), *syncBuf, error) {
	addr, err := freeLoopbackAddr()
	if err != nil {
		return nil, nil, fmt.Errorf("pick a listen address: %w", err)
	}
	env := map[string]string{
		"NEXUSCORE_LISTEN_ADDR":  addr,
		"NEXUSCORE_ROLE":         c.role,
		"NEXUSCORE_MODULES":      strings.Join(c.modules, ","),
		"NEXUSCORE_DATABASE_URL": c.dsn,
	}
	if len(c.peers) > 0 {
		env["NEXUSCORE_PEERS"] = strings.Join(c.peers, ",")
	}
	if c.sync {
		env["NEXUSCORE_SYNC_ENABLED"] = "true"
	}
	// The modules are named but never reached: each is given an address
	// nothing listens on, so Core registers it, fails to start it, reports
	// that and serves anyway (main.go's StartAll comment). What this harness
	// needs from NEXUSCORE_MODULES is the *list*, because that list is what
	// the Sync Manager filters by — and using it without any module process
	// existing is also the check that the two are independent.
	for _, m := range c.modules {
		env["NEXUSCORE_MODULE_"+strings.ToUpper(strings.ReplaceAll(m, "-", "_"))+"_ADDR"] = "127.0.0.1:1"
	}

	out := &syncBuf{}
	cmd := exec.Command(coreBin)
	cmd.Env = coreEnv(env)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("start %s: %w", coreBin, err)
	}

	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		})
	}
	return stop, out, nil
}

// bootAndExpectFailure starts a Core that should refuse to start, and returns
// what it printed. A Core that opened its listener has already failed the
// check: a configuration that cannot work should stop where it is still cheap
// to fix.
func bootAndExpectFailure(coreBin string, extra map[string]string) (string, error) {
	addr, err := freeLoopbackAddr()
	if err != nil {
		return "", fmt.Errorf("pick a listen address: %w", err)
	}
	env := map[string]string{"NEXUSCORE_LISTEN_ADDR": addr}
	for k, v := range extra {
		env[k] = v
	}

	out := &syncBuf{}
	cmd := exec.Command(coreBin)
	cmd.Env = coreEnv(env)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", coreBin, err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return "", fmt.Errorf("the Core started and exited 0:\n%s", out.String())
		}
	case <-time.After(45 * time.Second):
		_ = cmd.Process.Kill()
		return "", fmt.Errorf("the Core did not exit:\n%s", out.String())
	}
	body := out.String()
	if strings.Contains(body, "nexuscore: listening") {
		return "", fmt.Errorf("the Core opened its listener before refusing:\n%s", body)
	}
	return body, nil
}

// coreEnv builds the child's environment from this process's, with every
// NEXUSCORE_* variable stripped first — including the two test database URLs,
// which are this harness's configuration and not a Core's. Inheriting them
// would make a spawned Core's store depend on how the harness was invoked,
// which is how a harness passes for the wrong reason.
func coreEnv(extra map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra)+4)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "NEXUSCORE_") {
			continue
		}
		env = append(env, kv)
	}
	base := map[string]string{
		"NEXUSCORE_WEBHOOK_SECRET": "synccheck-secret",
		"NEXUSCORE_ADMIN_TOKEN":    "synccheck-token",
		"NEXUSCORE_MODULES":        "none",
		"NEXUSCORE_SECRETS_KEY":    "c3luY2NoZWNrLXRlc3Qta2V5LTMyLWJ5dGVzISEh",
	}
	for k, v := range extra {
		base[k] = v
	}
	for k, v := range base {
		env = append(env, k+"="+v)
	}
	return env
}

func waitForLine(buf *syncBuf, want string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(buf.String(), "\n") {
			if strings.Contains(line, want) {
				return line, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return "", fmt.Errorf("no log line containing %q within %s", want, timeout)
}

// syncBuf is an io.Writer the child process writes to from its own goroutine
// while this one reads it.
type syncBuf struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func freeLoopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}
