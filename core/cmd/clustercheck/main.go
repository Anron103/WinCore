// Command clustercheck is the end-to-end verification for the cluster manager
// (core/internal/cluster, Plan L).
//
// Plan L is the membership half of multi-node NexusCore with the networking
// deliberately left out, which makes it the first part in this repo that is
// solo-testable by construction: there is no second node to stand up, no
// process to spawn on the other side of a connection, and — the constraint
// worth checking hardest — nothing that should be dialled at all. So this
// harness is shaped differently from the ones beside it. rulescheck and
// schedulercheck drive Core code in one process; the module harnesses spawn a
// real module binary; taskcheck does both. clustercheck drives the package in
// process for the parsing, and then spawns **the real Core binary** for the two
// claims that only the wired-up program can make: that a node says what it is
// at startup, and that a node with peers configured does not talk to them.
//
// What it proves:
//
//   - an unset NEXUSCORE_ROLE is client-only with no peers, so the single-node
//     deployment needs no configuration to be correct;
//   - all three roles load, with surrounding whitespace and letter case
//     tolerated, and nothing else does — a synonym is not a role;
//   - an unrecognized role is refused at boot, with the variable named and the
//     three valid values listed, and the Core never reaches its listener: a
//     typo must not quietly demote a server to a client, because the symptom of
//     that is data nobody kept;
//   - NEXUSCORE_PEERS parses like the CORS allowlist (split, trimmed, blanks
//     dropped) but refuses a repeated address, and each peer arrives with its
//     role and last-seen *unknown* rather than guessed;
//   - the Manager is read-only: the peer list it hands out is a copy, and the
//     type carries no mutator at all, which is "changing role requires a
//     restart" expressed where it cannot rot;
//   - the running Core logs its role and its peers at startup, so a machine
//     that came up as the wrong kind of node is visible immediately rather than
//     when somebody goes looking for missing data;
//   - and the part's hard constraint: with peers configured — one of them a
//     listener this harness owns and watches — a fully started Core makes no
//     connection to any of them. No networking in this part means none.
//
// It self-skips nothing and needs nothing installed. It is a proof harness, not
// part of Core.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nexuscore/core/internal/cluster"
	"nexuscore/core/internal/config"
)

func main() {
	coreBin := flag.String("core", "", "path to the built nexuscore binary")
	flag.Parse()
	if *coreBin == "" {
		fmt.Fprintln(os.Stderr, "clustercheck: -core <binary> is required (go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore)")
		os.Exit(2)
	}

	if err := run(*coreBin); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: role and peers load from configuration, a bad role is refused at boot, the Manager is read-only, and a Core with peers configured dials none of them")
}

func run(coreBin string) error {
	// The in-process checks below set NEXUSCORE_* variables on this process.
	// The two that matter to every config.Load are set once here.
	os.Setenv("NEXUSCORE_WEBHOOK_SECRET", "clustercheck-secret")
	os.Setenv("NEXUSCORE_ADMIN_TOKEN", "clustercheck-token")
	os.Setenv("NEXUSCORE_MODULES", "none")

	for _, step := range []func() error{
		checkDefaults,
		checkRoles,
		checkRejectsUnknownRole,
		checkPeers,
		checkReadOnly,
		func() error { return checkStartupLogsAndDialsNothing(coreBin) },
		func() error { return checkBootRefusesBadRole(coreBin) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- the checks

// A Core nobody configured for a cluster is a client-only node with no peers,
// and is not degraded for it.
func checkDefaults() error {
	os.Unsetenv("NEXUSCORE_ROLE")
	os.Unsetenv("NEXUSCORE_PEERS")

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("default: config.Load: %w", err)
	}
	if cfg.Role != cluster.RoleClientOnly {
		return fmt.Errorf("default: role = %q, want %q", cfg.Role, cluster.RoleClientOnly)
	}
	if len(cfg.Peers) != 0 {
		return fmt.Errorf("default: peers = %v, want none", cfg.Peers)
	}

	mgr, err := cluster.New(cluster.Config{Role: cfg.Role, Peers: cfg.Peers})
	if err != nil {
		return fmt.Errorf("default: cluster.New: %w", err)
	}
	if mgr.Role() != cluster.RoleClientOnly || len(mgr.Peers()) != 0 {
		return fmt.Errorf("default: manager = %q with %d peers, want client-only with none", mgr.Role(), len(mgr.Peers()))
	}

	fmt.Println("default      unset NEXUSCORE_ROLE is client-only with no peers")
	return nil
}

// All three roles load; whitespace and case are typing, not meaning.
func checkRoles() error {
	os.Unsetenv("NEXUSCORE_PEERS")
	for raw, want := range map[string]cluster.Role{
		"client-only":      cluster.RoleClientOnly,
		"server":           cluster.RoleServer,
		"server+aggregate": cluster.RoleServerAggregate,
		"  SERVER  ":       cluster.RoleServer,
		"Server+Aggregate": cluster.RoleServerAggregate,
	} {
		os.Setenv("NEXUSCORE_ROLE", raw)
		cfg, err := config.Load()
		if err != nil {
			return fmt.Errorf("roles: NEXUSCORE_ROLE=%q: %w", raw, err)
		}
		if cfg.Role != want {
			return fmt.Errorf("roles: NEXUSCORE_ROLE=%q loaded as %q, want %q", raw, cfg.Role, want)
		}
	}

	// A synonym is a second vocabulary for the same thing, which is what the
	// closed set exists to prevent.
	for _, bad := range []string{"aggregate", "primary", "client", "server-aggregate"} {
		os.Setenv("NEXUSCORE_ROLE", bad)
		if cfg, err := config.Load(); err == nil {
			return fmt.Errorf("roles: NEXUSCORE_ROLE=%q was accepted as %q; the three roles are a closed set", bad, cfg.Role)
		}
	}

	fmt.Println("roles        all three load; case and spacing tolerated, synonyms refused")
	return nil
}

// The error has to name the variable and list the alternatives, or the operator
// is left guessing at a closed set.
func checkRejectsUnknownRole() error {
	os.Setenv("NEXUSCORE_ROLE", "primary")
	_, err := config.Load()
	if err == nil {
		return errors.New("rejects: NEXUSCORE_ROLE=primary was accepted")
	}
	for _, want := range []string{"NEXUSCORE_ROLE", "primary", "client-only", "server", "server+aggregate"} {
		if !strings.Contains(err.Error(), want) {
			return fmt.Errorf("rejects: error %q does not mention %q", err, want)
		}
	}

	os.Setenv("NEXUSCORE_ROLE", "server")
	os.Setenv("NEXUSCORE_PEERS", "10.0.0.2:8080,10.0.0.2:8080")
	if _, err := config.Load(); err == nil {
		return errors.New("rejects: a peer listed twice was accepted")
	} else if !strings.Contains(err.Error(), "NEXUSCORE_PEERS") {
		return fmt.Errorf("rejects: duplicate-peer error %q does not name the variable", err)
	}

	fmt.Println("rejects      an unknown role and a repeated peer are both refused, by name")
	return nil
}

// The peer list splits like the CORS allowlist, and a peer arrives with what is
// actually known about it — which is its address and nothing else.
func checkPeers() error {
	os.Setenv("NEXUSCORE_ROLE", "server")
	os.Setenv("NEXUSCORE_PEERS", " 10.0.0.2:8080 ,,10.0.0.3:8080, ")

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("peers: config.Load: %w", err)
	}
	want := []string{"10.0.0.2:8080", "10.0.0.3:8080"}
	if !reflect.DeepEqual(cfg.Peers, want) {
		return fmt.Errorf("peers: %v, want %v (trimmed, blanks dropped, order kept)", cfg.Peers, want)
	}

	mgr, err := cluster.New(cluster.Config{Role: cfg.Role, Peers: cfg.Peers})
	if err != nil {
		return fmt.Errorf("peers: cluster.New: %w", err)
	}
	nodes := mgr.Peers()
	if len(nodes) != len(want) {
		return fmt.Errorf("peers: manager holds %d peers, want %d", len(nodes), len(want))
	}
	for i, n := range nodes {
		if n.Addr != want[i] {
			return fmt.Errorf("peers: peer %d is %q, want %q", i, n.Addr, want[i])
		}
		if n.ID != want[i] {
			return fmt.Errorf("peers: peer %q has id %q; with no handshake the address is the only identity there is", n.Addr, n.ID)
		}
		if n.Role != "" {
			return fmt.Errorf("peers: peer %q was given role %q; a peer's role is a fact about that machine, not about this configuration", n.Addr, n.Role)
		}
		if n.Seen() {
			return fmt.Errorf("peers: peer %q reports last-seen %v; nothing has contacted it", n.Addr, n.LastSeen)
		}
	}

	fmt.Println("peers        the static list parses in order, with each peer's role and last-seen unknown")
	return nil
}

// "Changing role requires a restart" is a decision, so it is checked as one:
// the peer list handed out is a copy, and the type has no mutator to reach for.
func checkReadOnly() error {
	mgr, err := cluster.New(cluster.Config{Role: cluster.RoleServer, Peers: []string{"a:1", "b:2"}})
	if err != nil {
		return fmt.Errorf("read-only: cluster.New: %w", err)
	}

	got := mgr.Peers()
	got[0] = cluster.Node{ID: "tampered", Addr: "tampered", Role: cluster.RoleServerAggregate, LastSeen: time.Now()}
	if after := mgr.Peers(); after[0].Addr != "a:1" || after[0].Role != "" || after[0].Seen() {
		return fmt.Errorf("read-only: mutating the returned slice changed the Manager: %+v", after[0])
	}
	addrs := mgr.PeerAddrs()
	addrs[0] = "tampered"
	if mgr.PeerAddrs()[0] != "a:1" {
		return fmt.Errorf("read-only: mutating the returned addresses changed the Manager: %v", mgr.PeerAddrs())
	}

	// No setter exists, and none should: a live role change is the thing this
	// part refuses to have. Asserting it on the method set is what keeps a
	// later "small" convenience from arriving without the argument being had.
	t := reflect.TypeOf(mgr)
	for i := 0; i < t.NumMethod(); i++ {
		name := t.Method(i).Name
		for _, prefix := range []string{"Set", "Add", "Remove", "Delete", "Update", "Promote", "Demote"} {
			if strings.HasPrefix(name, prefix) {
				return fmt.Errorf(
					"read-only: *cluster.Manager has method %q — role and membership are config-driven, "+
						"and a live change is what this part deliberately does not do", name)
			}
		}
	}

	fmt.Println("read-only    the peer list is a copy and the Manager has no mutator at all")
	return nil
}

// The two claims only the real program can make: it says what it is at
// startup, and it says it without talking to anybody.
func checkStartupLogsAndDialsNothing(coreBin string) error {
	// A peer address this harness owns, so "nothing connected" is observed
	// rather than assumed. The second peer is an address nothing can reach: a
	// Core that tried to dial its peers would hang or log a failure against it,
	// and either is a visible break in the constraint.
	peerLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("no-dial: listen for the watched peer: %w", err)
	}
	defer peerLn.Close()

	var accepted atomic.Int64
	go func() {
		for {
			conn, err := peerLn.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			conn.Close()
		}
	}()

	watched := peerLn.Addr().String()
	const unreachable = "10.255.255.1:9"

	addr, err := freeLoopbackAddr()
	if err != nil {
		return fmt.Errorf("startup: pick a listen address: %w", err)
	}

	out := &syncBuf{}
	cmd := exec.Command(coreBin)
	cmd.Env = coreEnv(map[string]string{
		"NEXUSCORE_LISTEN_ADDR": addr,
		"NEXUSCORE_ROLE":        "server+aggregate",
		"NEXUSCORE_PEERS":       watched + "," + unreachable,
	})
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("startup: start %s: %w", coreBin, err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	// The membership line, then the listener: waiting for the second is what
	// makes "a fully started Core" true rather than "a Core that had not got
	// there yet".
	line, err := waitForLine(out, "cluster membership", 30*time.Second)
	if err != nil {
		return fmt.Errorf("startup: %w\n%s", err, out.String())
	}
	for _, want := range []string{"server+aggregate", "peers=2", watched, unreachable} {
		if !strings.Contains(line, want) {
			return fmt.Errorf("startup: the membership log line does not mention %q: %s", want, line)
		}
	}
	if _, err := waitForLine(out, "nexuscore: listening", 30*time.Second); err != nil {
		return fmt.Errorf("startup: %w\n%s", err, out.String())
	}

	fmt.Println("startup      the running Core logs its role and its peers before it serves")

	// Give a Core that was going to reach out the time to do it. Everything
	// else in startup has already happened by now, which is the point: the
	// peers were parsed, held and logged, and still nothing was contacted.
	time.Sleep(2 * time.Second)
	if n := accepted.Load(); n != 0 {
		return fmt.Errorf("no-dial: the watched peer accepted %d connection(s); no networking in this part means none", n)
	}
	if body := out.String(); strings.Contains(body, watched+": ") || strings.Contains(strings.ToLower(body), "dial") {
		return fmt.Errorf("no-dial: the Core logged something that looks like peer contact:\n%s", body)
	}

	fmt.Println("no-dial      a fully started Core with two peers configured connected to neither")
	return nil
}

// A misspelt role stops the Core where it can still be fixed cheaply — before
// the port is open and before anything downstream believes it.
func checkBootRefusesBadRole(coreBin string) error {
	addr, err := freeLoopbackAddr()
	if err != nil {
		return fmt.Errorf("boot-refused: pick a listen address: %w", err)
	}

	out := &syncBuf{}
	cmd := exec.Command(coreBin)
	cmd.Env = coreEnv(map[string]string{
		"NEXUSCORE_LISTEN_ADDR": addr,
		"NEXUSCORE_ROLE":        "primary",
	})
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("boot-refused: start %s: %w", coreBin, err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return fmt.Errorf("boot-refused: the Core started with NEXUSCORE_ROLE=primary and exited 0:\n%s", out.String())
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		return fmt.Errorf("boot-refused: the Core did not exit with NEXUSCORE_ROLE=primary:\n%s", out.String())
	}

	body := out.String()
	for _, want := range []string{"NEXUSCORE_ROLE", "primary", "client-only", "server", "server+aggregate"} {
		if !strings.Contains(body, want) {
			return fmt.Errorf("boot-refused: the failure message does not mention %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "nexuscore: listening") {
		return fmt.Errorf("boot-refused: the Core opened its listener before refusing the role:\n%s", body)
	}

	fmt.Println("boot-refused an unknown role exits non-zero, names the variable and the three roles, and never listens")
	return nil
}

// ---------------------------------------------------------------- the plumbing

// coreEnv builds the child's environment from this process's, with every
// NEXUSCORE_* variable stripped first.
//
// The in-process checks above set NEXUSCORE_ROLE and NEXUSCORE_PEERS on this
// process, and inheriting those would make the spawned Core's configuration
// depend on which check ran last — a harness that passes for the wrong reason
// is worse than one that fails.
func coreEnv(extra map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra)+4)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "NEXUSCORE_") {
			continue
		}
		env = append(env, kv)
	}
	// Enough to boot: the two required secrets, no modules, and memstore.
	// NEXUSCORE_SECRETS_KEY keeps the file backend usable on a headless box, so
	// the run is the same with or without an OS keyring.
	base := map[string]string{
		"NEXUSCORE_WEBHOOK_SECRET": "clustercheck-secret",
		"NEXUSCORE_ADMIN_TOKEN":    "clustercheck-token",
		"NEXUSCORE_MODULES":        "none",
		"NEXUSCORE_SECRETS_KEY":    "Y2x1c3RlcmNoZWNrLXRlc3Qta2V5LTMyLWJ5dGVzISE=",
	}
	for k, v := range extra {
		base[k] = v
	}
	for k, v := range base {
		env = append(env, k+"="+v)
	}
	return env
}

// waitForLine returns the first captured line containing want, waiting up to
// timeout for it to appear.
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

// freeLoopbackAddr returns a currently-free 127.0.0.1 address, the same way
// main.go picks one for a module it spawns.
func freeLoopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}
