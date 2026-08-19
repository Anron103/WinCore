// Command defectcheck is the register in docs/KNOWN_BUGS.md, executed.
//
// Every entry in that file makes a factual claim about how this system
// behaves. Claims rot: some were written against an older Core, some were
// fixed in passing, and some were inherited from a superseded document that
// nobody re-checked. A register nobody re-runs is a list of rumours.
//
// So each check here provokes one defect on purpose and asserts what actually
// happens now. There are two kinds:
//
//   - FIXED   — the defect used to happen and must not any more. These are
//     regression tests: if one fails, a fix was undone.
//   - OPEN    — the defect still happens, and the check asserts that it does.
//     If one of these fails, the defect was fixed somewhere and
//     KNOWN_BUGS.md is now wrong in the good direction. That is a
//     failure worth reporting, because a register that overstates
//     what is broken is as misleading as one that understates it.
//
// Everything runs offline in one process. Defects that need a real Postgres,
// a real Windows box, or a real network are listed at the end as NOT CHECKED,
// with the reason — they are not silently omitted.
//
// It is a proof harness, not part of Core.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"nexuscore/core/internal/api"
	"nexuscore/core/internal/auth"
	"nexuscore/core/internal/config"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/instance"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/store/pgstore"
	"nexuscore/core/internal/workflows"
	"nexuscore/proto/modulekit/folderkit"
)

type check struct {
	ref   string // KNOWN_BUGS.md reference
	state string // FIXED or OPEN
	what  string
	run   func() error
}

func main() {
	// Resolve the repository before any check runs. Failing here — loudly,
	// once, with an exit status distinct from "a check did not hold" — is what
	// keeps a missing file from being reported as a regression. KB-35.
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "defectcheck: cannot determine the working directory: %v\n", err)
		os.Exit(2)
	}
	root, err := findRepoRoot(wd, os.Getenv("NEXUSCORE_REPO_ROOT"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "defectcheck: %v\n", err)
		os.Exit(2)
	}
	resolvedRoot = root

	checks := []check{
		{"KB-4", "FIXED", "starting a running module is refused, not wedged", checkStartGuard},
		{"KB-4", "FIXED", "stop acts on real state, not on the recorded status", checkStopAfterFailedStart},
		{"KB-18", "FIXED", "a module id that would redraw the topic namespace is refused", checkModuleIDValidation},
		{"KB-5", "FIXED", "echo is not in the default module list", checkEchoNotDefault},
		{"KB-5", "FIXED", `NEXUSCORE_MODULES="" means no modules, not the default`, checkEmptyModulesMeansNone},
		{"KB-5", "FIXED", "memstore is bounded", checkMemstoreBounded},
		{"KB-8", "FIXED", "a dropped event is counted and logged, not silent", checkDropObservable},
		{"KB-8", "OPEN", "the bus still drops past the buffer rather than blocking", checkBusStillDrops},
		{"KB-8", "FIXED", "the drop counters are readable over HTTP", checkBusStatsOverHTTP},
		{"KB-6", "FIXED", "an open SSE stream can be ended for shutdown", checkStreamsCloseable},
		{"KB-54", "FIXED", "the SSE stream opens its body before any event exists", checkStreamOpensBeforeAnyEvent},
		{"KB-56", "FIXED", "every rule and workflow body in the docs is one the API accepts", checkDocumentedBodiesAccepted},
		{"KB-58", "FIXED", "every documented command block parses and holds no placeholder", checkDocumentedCommandsAreRunnable},
		{"KB-13", "FIXED", "the start route uses a process-lifetime context", checkStartRouteContext},
		{"KB-3", "FIXED", "an unhealthy module is reported as unhealthy", checkHealthPolling},
		{"KB-1", "FIXED", "a rule can be created over HTTP and fires immediately", checkRulesAPI},
		{"KB-2", "FIXED", "the engine refuses actions past its rate limit", checkRateLimit},
		{"KB-2", "FIXED", "the engine refuses actions past its total ceiling", checkTotalCeiling},
		{"KB-21", "FIXED", "an oversized body is reported as oversized", checkOversizedBody},
		{"KB-21", "FIXED", "a config error is not prefixed twice", checkSinglePrefix},
		{"KB-9", "FIXED", "a second module cannot claim a folder another one is watching", checkOverlapRefused},
		{"KB-12", "OPEN", "the webhook route still requires the admin token", checkWebhookNeedsToken},
		{"KB-29", "FIXED", "autotest.sh gives each run its own output file", checkAutotestOutputPerRun},
		{"KB-30", "FIXED", "the rules API exists, so no active document may say otherwise", checkRulesAPIDocumented},
		{"KB-30", "FIXED", "every document has a row in README.md, and every link in one resolves", checkDocsIndexed},
		{"KB-30", "FIXED", "the suite counts the documents quote are the counts the suites produce", checkQuotedCountsAreCurrent},
		{"KB-30", "FIXED", "pgstore.Open touches no table, so a missing one is not a boot failure", checkOpenTouchesNoTable},
		{"KB-31", "OPEN", "a non-positive ?limit= silently becomes 100, not 'no limit'", checkLimitSilentlyDefaults},
		{"KB-33", "OPEN", "a workflow step is not counted by the rule engine's budget", checkWorkflowBypassesSpendLimit},
		{"KB-34", "OPEN", "a step against a module that answers nothing still succeeds", checkFireAndForgetAlwaysSucceeds},
		{"KB-49", "FIXED", "a write request with no content field is refused, not treated as empty", checkAbsentContentRefused},
		{"KB-50", "FIXED", "a module's settings are read per instance, not from a constant", checkInstanceSettingsAreConfiguration},
		{"KB-51", "FIXED", "a lock naming a recycled pid is reclaimed; a live holder still refuses", checkRecycledPIDReclaimed},
		{"KB-52", "FIXED", "the secrets file's location is configuration, not machine-wide only", checkSecretsPathConfigurable},
		{"KB-62", "FIXED", "an unreachable database is 'not checked'; one that answers and fails is a finding", checkUnreachableIsDialOnly},
		{"KB-62", "FIXED", "onecheck starts its Core with no ambient NEXUSCORE_ setting", checkOnecheckEnvHermetic},
		{"KB-63", "FIXED", "no documented command builds a module package as if it were a binary", checkNoDocumentBuildsAModule},
	}
	totalChecks = len(checks)

	var failed int
	for _, c := range checks {
		err := c.run()
		switch {
		case err == nil:
			fmt.Printf("%-5s %-5s ok    %s\n", c.ref, c.state, c.what)
		default:
			failed++
			fmt.Printf("%-5s %-5s FAIL  %s\n             %v\n", c.ref, c.state, c.what, err)
		}
	}

	fmt.Println()
	fmt.Println("NOT CHECKED here, and why:")
	for _, l := range notChecked {
		fmt.Printf("  %-6s %s\n", l.ref, l.why)
	}

	fmt.Println()
	if failed > 0 {
		fmt.Printf("FAIL: %d of %d checks did not hold\n", failed, len(checks))
		os.Exit(1)
	}
	fmt.Printf("PASS: all %d checks hold — the fixed defects stay fixed, the open ones are still real\n", len(checks))
}

var notChecked = []struct{ ref, why string }{
	{"KB-7", "the Windows job object needs a Windows host; the Unix process group is exercised by every module harness"},
	{"KB-10", "needs a module process and a Core restart mid-stream; the fix (resubscribe in a shared helper) is not built"},
	{"KB-11", "the readiness header is sent by Core, but proving the race needs a module that waits on it; no module does yet"},
	{"KB-14", "boot ordering is a property of main.go's shape, not something a unit can observe; smoke-test.sh covers the port answering"},
	{"KB-15", "supervised restart is not built"},
	{"KB-16", "needs a real PostgreSQL"},
	{"KB-17", "losing the secrets key is a property, not a defect"},
	{"KB-20", "duplication is a design finding, not a runtime behaviour"},
	{"KB-32", "needs Docker and a pre-existing postgres volume; the mechanism is the image's, and the fix was to the documentation and the compose file"},
}

// ------------------------------------------------------------ KB-29, KB-30

// checkAutotestOutputPerRun asserts that autotest.sh no longer sends every
// step's output to one fixed path.
//
// It is a grep rather than a run of the suite, because the defect is a property
// of the script's text: a fixed /tmp path is unsafe whether or not this
// particular machine happens to trip over it, and reproducing the trip needs a
// second user or a stale root-owned file. What can be asserted here is that the
// shared name is gone and that a per-run one replaced it.
func checkAutotestOutputPerRun() error {
	src, err := os.ReadFile(repoFile("autotest.sh"))
	if err != nil {
		return fmt.Errorf("read autotest.sh: %w", err)
	}
	body := string(src)

	// The old fixed path, anywhere outside the comment explaining its removal.
	for i, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.Contains(line, "/tmp/autotest.out") {
			return fmt.Errorf("autotest.sh:%d still redirects to the shared /tmp/autotest.out: %s",
				i+1, strings.TrimSpace(line))
		}
	}
	if !strings.Contains(body, `OUT="$(mktemp`) {
		return errors.New("autotest.sh no longer uses /tmp/autotest.out but does not create a per-run mktemp file either")
	}
	if !strings.Contains(body, `trap 'rm -f "$OUT"'`) {
		return errors.New("autotest.sh creates a per-run output file but never removes it")
	}
	return nil
}

// checkRulesAPIDocumented is KB-30's mechanism rather than one of its
// instances: OPERATIONS.md said "there is no rules API" for three plans after
// there was one. Nothing tests prose, which is why it rotted, so this asserts
// the two halves against each other — the routes exist, and the document does
// not deny it.
func checkRulesAPIDocumented() error {
	server := repoFile("core/internal/api/server.go")
	src, err := os.ReadFile(server)
	if err != nil {
		return fmt.Errorf("read server.go: %w", err)
	}
	if !strings.Contains(string(src), `mux.HandleFunc("POST /api/v1/rules"`) {
		// The claim would be true again; the register should say so.
		return errors.New("the rules API routes are gone, so KB-30's correction is now itself wrong")
	}

	// Every active document, not just the one that rotted first. OPERATIONS.md
	// was the instance this entry was opened for; TESTING.md and SETUP.md then
	// carried the same false sentence, unchecked, because the oracle named one
	// file instead of the class.
	//
	// The register is exempt for the reason runnableDocs exempts it: KB-30's own
	// body *quotes* the claim as the evidence that it was made. A check that
	// cannot tell an assertion from a citation of one would force the register
	// to stop showing its work.
	for _, doc := range activeDocs {
		if doc == "docs/KNOWN_BUGS.md" || doc == "docs/FIXED_BUGS.md" {
			continue
		}
		src, err := os.ReadFile(repoFile(doc))
		if err != nil {
			return fmt.Errorf("read %s: %w", doc, err)
		}
		for _, claim := range []string{"no rules API", "no rules CRUD API"} {
			if strings.Contains(string(src), claim) {
				return fmt.Errorf("%s still claims %q while core/internal/api registers the routes", doc, claim)
			}
		}
	}
	return nil
}

// checkOpenTouchesNoTable is the other half of KB-30 that can be checked
// without PostgreSQL: the claim was that a missing migration means Core "exits
// at boot", and the reason it does not is that pgstore.Open runs a connect and
// a ping and nothing else. Reading the source is the only way to assert that
// here — an actual boot needs a database — but it is the assertion that matters,
// because the claim was about what Open does, not about what Postgres says.
// checkUnreachableIsDialOnly holds the line pgstore.Unreachable draws: a dial
// that never completed means no database was reached and nothing about pgstore
// was checked, while a server that answers and then fails is a finding. Three
// callers skip or fail on that answer — the pgstore integration tests,
// synccheck's two-node half, and through them the verdict ./autotest.sh prints.
//
// The half that is easy to lose while tidying is the second one, and it has
// already been lost once: the predicate lived in synccheck first and accepted
// *any* *net.OpError, so a server that accepted the connection and then dropped
// it mid-handshake was announced as "nothing is listening there" — a false
// sentence, printed by a check that had quietly stopped checking. KB-62.
func checkUnreachableIsDialOnly() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Nothing listening. Take a port and give it straight back, so the
	//    address is one this machine has just proved it can bind and is not
	//    using — a hardcoded port could belong to something real.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("reserving a closed port: %w", err)
	}
	closed := probe.Addr().String()
	probe.Close()

	if _, err := pgstore.Open(ctx, "postgres://u:p@"+closed+"/db?sslmode=disable"); err == nil {
		return fmt.Errorf("something answered on %s in the moment after it was released, "+
			"so the refused-dial half of this check did not run", closed)
	} else if !pgstore.Unreachable(err) {
		return fmt.Errorf("a refused dial is no longer read as unreachable, so a database nobody started "+
			"is about to be reported as a pgstore defect again: %v", err)
	}

	// 2. A server that accepts and then hangs up. SetLinger(0) makes the close
	//    send RST, which is what a Postgres dying mid-handshake looks like from
	//    the client; the error is then a *net.OpError with Op "read", the exact
	//    shape the old predicate mistook for an empty address.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("starting the hangs-up listener: %w", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
			c.Close()
		}
	}()

	if _, err := pgstore.Open(ctx, "postgres://u:p@"+ln.Addr().String()+"/db?sslmode=disable"); err == nil {
		return errors.New("a listener that hangs up completed a Postgres handshake, which cannot happen")
	} else if pgstore.Unreachable(err) {
		return fmt.Errorf("a server that answered and then hung up is being read as unreachable, so a real "+
			"failure would be skipped and announced as 'nothing is listening there': %v", err)
	}
	return nil
}

// checkOnecheckEnvHermetic holds onecheck's environment closed.
//
// onecheck is the one harness that runs the shipping configuration, and it used
// to hand the Core it starts the whole of os.Environ(). That failed twice over:
// a NEXUSCORE_DATABASE_URL left in the shell by MANUAL_TESTS §6 stopped the boot
// and was reported as "Core never answered /healthz", naming nothing that leads
// back to the shell; and because the environment wins over the settings file by
// design (config.ApplyFile), any other exported NEXUSCORE_ variable silently
// supplied a setting the check's own file names — while the check went on
// printing that the file had supplied it. KB-62.
//
// This is a source check because the behaviour only shows itself when the
// operator's shell happens to carry the variable, which is exactly the condition
// a regression check cannot arrange for itself.
func checkOnecheckEnvHermetic() error {
	src, err := os.ReadFile(repoFile("core/cmd/onecheck/main.go"))
	if err != nil {
		return fmt.Errorf("read onecheck/main.go: %w", err)
	}
	body := string(src)
	if strings.Contains(body, "cmd.Env = append(os.Environ()") {
		return errors.New("onecheck hands its Core the ambient environment again: a NEXUSCORE_ variable " +
			"exported in the operator's shell now overrides the settings file this check exists to prove is read")
	}
	if !strings.Contains(body, "cmd.Env = append(hermeticEnv()") {
		return errors.New("onecheck no longer builds its Core's environment with hermeticEnv(); if that moved, " +
			"this check has to follow it rather than be deleted")
	}
	return nil
}

func checkOpenTouchesNoTable() error {
	src, err := os.ReadFile(repoFile("core/internal/store/pgstore/pgstore.go"))
	if err != nil {
		return fmt.Errorf("read pgstore.go: %w", err)
	}
	body := string(src)
	start := strings.Index(body, "func Open(")
	if start < 0 {
		return errors.New("pgstore.Open not found")
	}
	end := strings.Index(body[start:], "\n}\n")
	if end < 0 {
		return errors.New("could not delimit pgstore.Open")
	}
	open := body[start : start+end]

	if !strings.Contains(open, "PingContext") {
		return errors.New("pgstore.Open no longer pings, so the boot behaviour KB-30 describes has changed")
	}
	for _, q := range []string{"SELECT", "INSERT", "CREATE", "QueryContext", "ExecContext"} {
		if strings.Contains(open, q) {
			return fmt.Errorf("pgstore.Open now issues %s — a missing table may be a boot failure after all, "+
				"and KB-30's correction needs revisiting", q)
		}
	}
	return nil
}

// ------------------------------------------------------------------ KB-31

// checkLimitSilentlyDefaults asserts the defect is still real: a ?limit= that
// is not a positive integer is replaced by the default of 100 with no
// indication, while store.Store and proto/module.proto both define limit <= 0
// as "no limit".
//
// It seeds more than 100 events on purpose. Below that the two behaviours are
// indistinguishable, which is exactly why the manual procedure in TESTING.md
// §12.5 confirmed the wrong answer for as long as it did.
func checkLimitSilentlyDefaults() error {
	mgr := newManager()
	srv, st := testServer(mgr, context.Background())

	const total = 150
	for i := 0; i < total; i++ {
		if err := st.SaveEvent(context.Background(), eventbus.Event{
			ID: fmt.Sprintf("kb31-%d", i), Topic: "kb31.seed", CreatedAt: time.Now().UTC(),
		}); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
	}

	count := func(query string) (int, error) {
		body, code := doJSON(srv.Handler(), http.MethodGet, "/api/v1/events?"+query, "")
		if code != http.StatusOK {
			return 0, fmt.Errorf("GET ?%s -> %d", query, code)
		}
		var got []eventbus.Event
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			return 0, fmt.Errorf("GET ?%s: %w", query, err)
		}
		return len(got), nil
	}

	// The defect: each of these is documented as "no limit" somewhere and
	// answers 100.
	for _, q := range []string{"limit=0", "limit=-1", "limit=abc", "limit=99999999999999999999"} {
		n, err := count(q)
		if err != nil {
			return err
		}
		if n != 100 {
			return fmt.Errorf("?%s returned %d events; KB-31 says it silently returns 100. "+
				"If this is now %d because the limit is honoured, the defect is fixed and KB-31 needs updating",
				q, n, total)
		}
	}

	// And the workaround KB-31 and OPERATIONS.md tell an operator to use.
	n, err := count("limit=10000")
	if err != nil {
		return err
	}
	if n != total {
		return fmt.Errorf("?limit=10000 returned %d events, want %d — the documented workaround does not work", n, total)
	}
	return nil
}

// resolvedRoot is the repository root, resolved once in main before any check
// runs. Checks read it through repoFile rather than resolving per call, so
// either every file-reading check has a real path or none of them run.
var resolvedRoot string

// findRepoRoot locates the repository containing from, or returns an error
// explaining how to proceed. override, when non-empty, is used instead of the
// walk — but it is still verified, because an override pointing at the wrong
// place fails exactly like no override at all.
//
// It returns an error rather than falling back to a relative path, and that is
// the entire point of the function. The fallback is what KB-35 was: when the
// walk failed, `os.ReadFile("autotest.sh")` ran in whatever directory the
// process happened to start in, and its "no such file or directory" surfaced
// under the heading `KB-29 FIXED FAIL` — which reads as *a fix was undone*.
// Three checks that were passing appeared to be regressions. A harness that
// fails a green tree and blames the wrong thing is KB-29's own defect, so
// having it in the tool that adjudicates KB-29 was worse than a crash: a crash
// is not mistaken for evidence.
func findRepoRoot(from, override string) (string, error) {
	if override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			return "", fmt.Errorf("NEXUSCORE_REPO_ROOT=%q is not a usable path: %w", override, err)
		}
		if _, err := os.Stat(filepath.Join(abs, "go.work")); err != nil {
			return "", fmt.Errorf("NEXUSCORE_REPO_ROOT=%q does not contain go.work, so it is not the repository root", abs)
		}
		return abs, nil
	}

	dir, err := filepath.Abs(from)
	if err != nil {
		return "", fmt.Errorf("cannot resolve the working directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf(
		"no go.work in %s or any directory above it, so the repository root could not be found.\n"+
			"       Several checks read source files (autotest.sh, api/server.go, pgstore.go) and cannot run without it.\n"+
			"       Run defectcheck from the repository root, or set NEXUSCORE_REPO_ROOT to it.", from)
}

// repoFile resolves a repo-relative path against the root found at startup.
// It is always absolute: a relative result would mean the checks silently read
// whatever happened to be in the working directory, which is KB-35.
func repoFile(rel string) string {
	return filepath.Join(resolvedRoot, filepath.FromSlash(rel))
}

// ------------------------------------------------------------------ KB-4

// fakeModule is a Module whose Start/Stop behaviour a check can dictate. It
// stands in for a real out-of-process module in the cases that are about the
// Manager rather than about gRPC.
type fakeModule struct {
	name     string
	startErr error

	mu        sync.Mutex
	starts    int
	stops     int
	healthy   bool
	healthErr error
}

func (f *fakeModule) Name() string { return f.name }

func (f *fakeModule) Start(context.Context, module.Deps) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	return f.startErr
}

func (f *fakeModule) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	return nil
}

func (f *fakeModule) HealthCheck(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.healthy, f.healthErr
}

func (f *fakeModule) counts() (starts, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.stops
}

func newManager() *module.Manager {
	return module.NewManager(module.Deps{
		Bus:     eventbus.New(0),
		Store:   memstore.New(),
		Secrets: secrets.Unavailable(errors.New("defectcheck: no secrets")),
		Logger:  quiet(),
	})
}

// checkStartGuard: the second Start must be refused *without touching the
// module*. The wedge worked by letting the second Start run, stand up a second
// listener and a second process, overwrite the references to the first, then
// fail — so "the module was never asked to start again" is the property that
// matters, not merely "an error came back".
func checkStartGuard() error {
	mgr := newManager()
	mod := &fakeModule{name: "guarded", healthy: true}
	if err := mgr.Register(mod); err != nil {
		return err
	}
	ctx := context.Background()
	if err := mgr.Start(ctx, "guarded"); err != nil {
		return fmt.Errorf("first start: %w", err)
	}

	err := mgr.Start(ctx, "guarded")
	if err == nil {
		return errors.New("the second Start succeeded; it must be refused")
	}
	if !errors.Is(err, module.ErrAlreadyRunning) {
		return fmt.Errorf("second start error = %v, want module.ErrAlreadyRunning", err)
	}
	if starts, _ := mod.counts(); starts != 1 {
		return fmt.Errorf("the module was started %d times; the guard must refuse before touching it", starts)
	}
	// And the module is still running, not marked failed.
	for _, info := range mgr.List() {
		if info.Name == "guarded" && info.Status != module.StatusRunning {
			return fmt.Errorf("status = %s after a refused start, want running", info.Status)
		}
	}
	return nil
}

// checkStopAfterFailedStart: a module whose Start failed may still have left
// something running, so Stop must actually call the module rather than
// no-opping on the recorded status and answering {"status":"stopped"}.
func checkStopAfterFailedStart() error {
	mgr := newManager()
	mod := &fakeModule{name: "halfdead", startErr: errors.New("failed partway")}
	if err := mgr.Register(mod); err != nil {
		return err
	}
	ctx := context.Background()
	if err := mgr.Start(ctx, "halfdead"); err == nil {
		return errors.New("expected the start to fail")
	}
	if err := mgr.Stop(ctx, "halfdead"); err != nil {
		return fmt.Errorf("stop: %w", err)
	}
	if _, stops := mod.counts(); stops != 1 {
		return fmt.Errorf("Stop called the module %d times; a failed start must still be stoppable", stops)
	}
	// A module that was never started still stops as a no-op.
	mgr2 := newManager()
	never := &fakeModule{name: "never"}
	if err := mgr2.Register(never); err != nil {
		return err
	}
	if err := mgr2.Stop(ctx, "never"); err != nil {
		return fmt.Errorf("stopping a never-started module: %w", err)
	}
	if _, stops := never.counts(); stops != 0 {
		return fmt.Errorf("a never-started module was stopped %d times", stops)
	}
	return nil
}

// ------------------------------------------------------------------ KB-18

func checkModuleIDValidation() error {
	bad := []string{"a.b", ".leading", "UPPER", "", "has space", "trailing.", "1starts-with-digit"}
	for _, name := range bad {
		if err := module.ValidName(name); err == nil {
			return fmt.Errorf("module id %q was accepted; it would change what a topic or secret prefix means", name)
		}
		mgr := newManager()
		if err := mgr.Register(&fakeModule{name: name}); err == nil {
			return fmt.Errorf("Register accepted the module id %q", name)
		}
	}
	for _, name := range []string{"echo", "notepadpp", "ai", "some-module", "m2"} {
		if err := module.ValidName(name); err != nil {
			return fmt.Errorf("module id %q was refused but is legitimate: %w", name, err)
		}
	}
	return nil
}

// ------------------------------------------------------------------ KB-5

func checkEchoNotDefault() error {
	defer restoreEnv("NEXUSCORE_MODULES")()
	os.Unsetenv("NEXUSCORE_MODULES")

	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	for _, spec := range cfg.Modules {
		if spec.Name == "echo" {
			return errors.New("echo is still registered by default; it doubles every event in every deployment that never edited its config")
		}
	}
	if len(cfg.Modules) != 0 {
		return fmt.Errorf("the default module list is %d entries, want none", len(cfg.Modules))
	}
	return nil
}

func checkEmptyModulesMeansNone() error {
	defer restoreEnv("NEXUSCORE_MODULES")()

	for _, raw := range []string{"", " ", ",", "none", "NONE"} {
		os.Setenv("NEXUSCORE_MODULES", raw)
		cfg, err := loadConfig()
		if err != nil {
			return fmt.Errorf("NEXUSCORE_MODULES=%q: %w", raw, err)
		}
		if len(cfg.Modules) != 0 {
			return fmt.Errorf("NEXUSCORE_MODULES=%q registered %d modules, want none", raw, len(cfg.Modules))
		}
	}
	// And a real list still works.
	os.Setenv("NEXUSCORE_MODULES", "echo")
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if len(cfg.Modules) != 1 || cfg.Modules[0].Name != "echo" {
		return fmt.Errorf("NEXUSCORE_MODULES=echo gave %+v", cfg.Modules)
	}
	return nil
}

func checkMemstoreBounded() error {
	st := memstore.NewWithMaxEvents(100)
	ctx := context.Background()
	for i := 0; i < 500; i++ {
		if err := st.SaveEvent(ctx, eventbus.Event{
			ID: fmt.Sprintf("e-%d", i), Topic: "t", CreatedAt: time.Now().UTC().Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			return err
		}
	}
	got, err := st.ListEvents(ctx, 0)
	if err != nil {
		return err
	}
	if len(got) != 100 {
		return fmt.Errorf("memstore holds %d events with a cap of 100", len(got))
	}
	if st.Evicted() != 400 {
		return fmt.Errorf("Evicted() = %d, want 400", st.Evicted())
	}
	// The newest survive, which is what a history is for.
	if got[0].ID != "e-499" {
		return fmt.Errorf("newest event is %q, want e-499", got[0].ID)
	}
	// Unbounded is still available for anything that wants it.
	un := memstore.NewWithMaxEvents(0)
	for i := 0; i < 200; i++ {
		_ = un.SaveEvent(ctx, eventbus.Event{ID: fmt.Sprintf("u-%d", i), Topic: "t"})
	}
	if all, _ := un.ListEvents(ctx, 0); len(all) != 200 {
		return fmt.Errorf("unbounded memstore held %d of 200", len(all))
	}
	return nil
}

// ------------------------------------------------------------------ KB-8

// checkDropObservable: the drop itself is by design. Being unable to tell it
// happened was the defect.
func checkDropObservable() error {
	var logged bytes.Buffer
	bus := eventbus.New(4)
	bus.SetLogger(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelWarn})))

	sub := bus.Subscribe("*") // never drained
	defer bus.Unsubscribe(sub)

	for i := 0; i < 50; i++ {
		bus.Publish(context.Background(), eventbus.Event{ID: fmt.Sprintf("d-%d", i), Topic: "flood"})
	}

	if sub.Dropped() != 46 {
		return fmt.Errorf("Subscription.Dropped() = %d, want 46 (50 published, 4 buffered)", sub.Dropped())
	}
	if bus.Dropped() != 46 {
		return fmt.Errorf("Bus.Dropped() = %d, want 46", bus.Dropped())
	}
	stats := bus.Stats()
	if len(stats) != 1 || stats[0].Dropped != 46 || stats[0].Capacity != 4 {
		return fmt.Errorf("Stats() = %+v, want one subscriber with 46 dropped and capacity 4", stats)
	}
	if !strings.Contains(logged.String(), "dropped an event") {
		return errors.New("nothing was logged; the drop is still silent")
	}
	return nil
}

// checkBusStillDrops: the *policy* is unchanged and deliberately so. If this
// ever fails, someone made Publish block, and every publisher is now hostage
// to the slowest subscriber.
func checkBusStillDrops() error {
	bus := eventbus.New(4)
	sub := bus.Subscribe("*")
	defer bus.Unsubscribe(sub)

	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			bus.Publish(context.Background(), eventbus.Event{ID: "x", Topic: "flood"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		return errors.New("Publish blocked on a full subscriber — the bus now stalls publishers")
	}
	if sub.Dropped() == 0 {
		return errors.New("nothing was dropped into a 4-event buffer after 100 publishes; the policy changed")
	}
	return nil
}

// ------------------------------------------------------------------ KB-6

// checkStreamsCloseable: an SSE handler must return when the server says
// shutdown, rather than only when the client goes away. Before, it watched the
// request context alone, so http.Server.Shutdown waited for it and burned the
// whole budget.
func checkStreamsCloseable() error {
	srv, _ := testServer(nil, nil)
	handler := srv.Handler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events/stream", nil)

	returned := make(chan struct{})
	go func() {
		handler.ServeHTTP(rec, req)
		close(returned)
	}()

	// Wait until the stream has registered itself.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.OpenStreams() == 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if srv.OpenStreams() != 1 {
		return errors.New("the stream never registered itself for shutdown")
	}

	if n := srv.CloseStreams(); n != 1 {
		return fmt.Errorf("CloseStreams() = %d, want 1", n)
	}
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		return errors.New("the SSE handler did not return after CloseStreams; shutdown would still wait for it")
	}
	return nil
}

// ------------------------------------------------------------------ KB-54

// checkStreamOpensBeforeAnyEvent: the SSE stream must put bytes on the wire as
// soon as it is established, not only when the first event happens. Flushing
// the header is not enough — a proxy that pipes the response (Vite's dev proxy,
// nginx) holds the header block until a body byte arrives, so the dashboard's
// fetch() never resolves and the badge reads "connecting…" against a connected
// Core. This runs over a real listener rather than a recorder, because bytes
// reaching the client is the whole claim.
func checkStreamOpensBeforeAnyEvent() error {
	srv, _ := testServer(nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer srv.CloseStreams() // so ts.Close() is not waiting on an open stream

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events/stream", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("opening the stream: %w", err)
	}
	defer resp.Body.Close()

	// Nothing is ever published on this bus. A read that blocks here is the
	// defect: a real client would sit at "connecting…" for as long as the Core
	// stayed idle.
	got := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		n, err := resp.Body.Read(buf)
		switch {
		case err != nil:
			got <- fmt.Errorf("reading the opening frame: %w", err)
		case n == 0:
			got <- errors.New("the stream sent no bytes before the first event")
		default:
			got <- nil
		}
	}()

	select {
	case err := <-got:
		return err
	case <-time.After(2 * time.Second):
		return errors.New("the stream sent nothing for 2s on an idle Core: the header was flushed but " +
			"the body was not opened, so a proxy holds the response and the dashboard reads \"connecting…\"")
	}
}

// ------------------------------------------------------------------ KB-56

// docBodyRE finds every JSON body a documented curl posts: -d '{...}'.
var docBodyRE = regexp.MustCompile(`(?s)-d\s+'(\{.*?\})'`)

// docRouteRE finds the route a body is posted to, in the text that follows it.
var docRouteRE = regexp.MustCompile(`/api/v1/(rules|workflows)\b`)

// checkDocumentedBodiesAccepted: every rule and workflow body written in the
// documents must be one the API actually accepts.
//
// §8.4 shipped a workflow whose steps named a `topic`; steps name a module and
// an action, the decoder rejects unknown fields, and so the documented command
// created nothing and answered with a shape error. Nobody could have noticed
// without running it, because a JSON body in a markdown file is checked by
// nothing — it is source code that no compiler reads.
//
// This posts each one to a real Server and requires 201. It is deliberately not
// a copy of the decoding rules: a second implementation of the thing under test
// is how the web mock came to disagree with the Core (KB-43, KB-54).
func checkDocumentedBodiesAccepted() error {
	bus := eventbus.New(64)
	st := memstore.New()
	srv := api.New(bus, st, newManager(), secrets.Unavailable(errors.New("none")), api.Config{
		CORSOrigins: "*", Rules: st, Workflows: st,
	}, quiet())
	h := srv.Handler()

	posted := 0
	for _, doc := range []string{"docs/MANUAL_TESTS.md", "docs/SETUP.md", "docs/OPERATIONS.md"} {
		src, err := os.ReadFile(repoFile(doc))
		if err != nil {
			return fmt.Errorf("read %s: %w", doc, err)
		}
		text := string(src)
		for _, m := range docBodyRE.FindAllStringSubmatchIndex(text, -1) {
			body := text[m[2]:m[3]]
			// The route is named after the body in every documented curl.
			after := text[m[1]:min(m[1]+300, len(text))]
			route := docRouteRE.FindString(after)
			if route == "" {
				continue // a secrets PUT, a webhook, or prose — not this check's business
			}
			line := 1 + strings.Count(text[:m[0]], "\n")
			resp, code := doJSON(h, http.MethodPost, route, body)
			if code != http.StatusCreated {
				return fmt.Errorf("%s:%d posts a body to %s that the API refuses with %d: %s",
					doc, line, route, code, strings.TrimSpace(resp))
			}
			posted++
		}
	}
	// A check that silently matches nothing is not a check. The documents have
	// carried worked examples since §8 was written; zero means the extraction
	// broke, not that the docs got smaller.
	if posted < 4 {
		return fmt.Errorf("only %d documented rule/workflow bodies were found; the extraction "+
			"has stopped matching and this check is no longer checking anything", posted)
	}
	return nil
}

// ------------------------------------------------------------------ KB-58

// runnableDocs are the documents whose command blocks a reader is told to run.
//
// KNOWN_BUGS.md and FIXED_BUGS.md are deliberately absent. They are the
// register, and their fenced blocks are evidence — a three-line excerpt of a
// harness, a transcript with the middle elided. Those are supposed not to run.
var runnableDocs = []string{
	"README.md",
	"docs/MANUAL_TESTS.md", "docs/SETUP.md", "docs/OPERATIONS.md",
	"docs/TESTING.md", "docs/ORDER_OF_WORK.md", "docs/FIXING.md",
}

// activeDocs is every document that is maintained: the root README.md, which
// holds the index, plus everything in docs/. docs/history/ is deliberately
// absent: it holds records, it is gitignored, and nothing in the tree may cite
// it.
//
// This list is the register's copy of README.md's table, and checkDocsIndexed
// asserts the two agree — which is what stops a document being added without a
// stated purpose, or deleted while something still points at it. The index used
// to live in docs/README.md; it moved to the root README and the two files that
// move deleted took five checks with them, which is why the paths here are
// written out rather than derived from a directory.
var activeDocs = []string{
	"README.md", "docs/ORDER_OF_WORK.md", "docs/SETUP.md",
	"docs/OPERATIONS.md", "docs/FIXING.md", "docs/KNOWN_BUGS.md",
	"docs/FIXED_BUGS.md", "docs/TESTING.md", "docs/MANUAL_TESTS.md",
	"docs/ARCHITECTURE.md", "docs/SCENARIO_SPEC.md", "docs/SCENARIO_AUDIT.md",
	"docs/ROADMAP.md",
}

// checkDocsIndexed holds README.md's "one question each" rule to the
// filesystem, in both directions.
//
// Documents pile up because adding one costs nothing and nothing ever notices.
// The index was already wrong when this was written — it said "Eleven
// documents" over a directory holding fourteen, two of which nothing linked to.
// A count in prose cannot be checked; a table that must match `ls` can.
//
// The link is asserted as the whole `docs/NAME.md` path, not just the name: the
// index moved up a directory with its rows unchanged, so every one of its
// twelve links pointed at a sibling that is not there. A check on the basename
// alone passes on exactly that.
func checkDocsIndexed() error {
	readme, err := os.ReadFile(repoFile("README.md"))
	if err != nil {
		return fmt.Errorf("read README.md: %w", err)
	}
	known := map[string]bool{}
	for _, doc := range activeDocs {
		if doc == "README.md" {
			continue
		}
		if !strings.Contains(string(readme), "("+doc+")") {
			return fmt.Errorf("README.md does not link (%s): every active document needs a row saying which question it answers, and the link has to resolve from the repository root", doc)
		}
		known[path.Base(doc)] = true
	}

	onDisk, err := filepath.Glob(repoFile("docs/*.md"))
	if err != nil {
		return fmt.Errorf("list docs: %w", err)
	}
	for _, p := range onDisk {
		if name := filepath.Base(p); !known[name] {
			return fmt.Errorf("docs/%s is not in README.md's table: give it a row, or move it to docs/history/", name)
		}
	}

	// And every relative link in every maintained document resolves. The table
	// above is only the rows this register knows the names of; the file that
	// broke was broken in both directions at once — rows pointing at a sibling
	// that had moved into docs/, and a row for a document that had been
	// deleted. Four *other* documents were pointing at the index in its old
	// place at the same time, which the register had no row for either. A link
	// nobody clicks in a document nobody re-reads is how a repository stops
	// describing itself.
	for _, doc := range activeDocs {
		body, err := os.ReadFile(repoFile(doc))
		if err != nil {
			return fmt.Errorf("read %s: %w", doc, err)
		}
		// Relative, so it resolves against the document's own directory.
		dir := path.Dir(doc)
		for _, m := range relativeLinkRE.FindAllStringSubmatch(string(body), -1) {
			target := m[1]
			if _, err := os.Stat(repoFile(path.Join(dir, target))); err != nil {
				return fmt.Errorf("%s links (%s), which is not in the repository from there: "+
					"a link that does not resolve is how a document outlives the file it describes", doc, target)
			}
		}
	}
	return nil
}

// relativeLinkRE finds a Markdown link to a path inside the repository: not
// http(s), not a "#anchor", and not a `<name>` placeholder standing in for a
// real one. Anything left has to be a file that exists.
var relativeLinkRE = regexp.MustCompile(`\]\(([^)#:<>*` + "`" + ` ]+\.[A-Za-z0-9]+)\)`)

// totalChecks is len(checks), published so that a check can assert the number
// the documents quote is the number this binary prints. Set in main() before
// any check runs, for the same reason resolvedRoot is.
var totalChecks int

var (
	// quotedSteps finds a documented claim about how long autotest.sh is.
	quotedSteps = regexp.MustCompile(`(\d+) steps`)
	// quotedChecksHold finds a document quoting this binary's own PASS line.
	quotedChecksHold = regexp.MustCompile("all (\\d+) checks hold")
	// autotestStep matches the step lines autotest.sh announces.
	autotestStep = regexp.MustCompile(`(?m)^step "`)
)

// checkQuotedCountsAreCurrent asserts that the counts the documents quote for
// autotest.sh and for defectcheck are the counts those two actually produce.
//
// Both had rotted, in the direction that costs a session the most time. A
// quoted count is read as the expected result: someone told "all 24 checks
// hold" who sees 33, or "20 steps" who sees 21, has been handed evidence that a
// green tree is broken. That is KB-35's failure — a wrong verdict out of a
// wrong oracle — moved out of the harness and into the prose about it.
//
// The oracle is authoritative for both: autotest.sh's own step lines, and
// len(checks). Two limits, stated because they are why this check is not
// bigger:
//
//   - scenario-test.sh's count is deliberately not checked. It is knowable only
//     by running the script for ninety seconds, and comparing the two documents
//     that quote it would pass while both were stale. A check that can miss is
//     worse than none, because it gets believed.
//   - A "N steps" claim counts only near a mention of autotest.sh. A bare one
//     further off is invisible here; the sites that had gone stale were all
//     within the window, but that is an observation, not a guarantee.
func checkQuotedCountsAreCurrent() error {
	script, err := os.ReadFile(repoFile("autotest.sh"))
	if err != nil {
		return fmt.Errorf("read autotest.sh: %w", err)
	}
	steps := len(autotestStep.FindAllIndex(script, -1))
	if steps == 0 {
		return errors.New(`autotest.sh announces no steps ('step "…"'), so its length cannot be established here`)
	}

	quoted := 0
	for _, doc := range activeDocs {
		b, err := os.ReadFile(repoFile(doc))
		if err != nil {
			return fmt.Errorf("read %s: %w", doc, err)
		}
		lines := strings.Split(string(b), "\n")
		for i, line := range lines {
			if m := quotedSteps.FindStringSubmatch(line); m != nil && nearAutotestMention(lines, i) {
				if m[1] != strconv.Itoa(steps) {
					return fmt.Errorf("%s:%d says autotest.sh is %s steps; it announces %d. A quoted count is the reader's expected result, so a stale one reports a green suite as broken", doc, i+1, m[1], steps)
				}
			}
			if m := quotedChecksHold.FindStringSubmatch(line); m != nil {
				quoted++
				if m[1] != strconv.Itoa(totalChecks) {
					return fmt.Errorf("%s:%d quotes `all %s checks hold`; defectcheck prints %d", doc, i+1, m[1], totalChecks)
				}
			}
		}
	}
	if quoted == 0 {
		return errors.New("no active document quotes `all N checks hold` any more: FIXING.md §0.2 is what tells a session what a good defectcheck run looks like, and this check holds nothing once it goes")
	}
	return nil
}

// nearAutotestMention reports whether line i is close enough to a mention of
// autotest.sh to be a claim about it. The count is often a line or two below
// the command block rather than beside it — OPERATIONS.md quoted its own three
// lines under the fence — so a same-line test would miss most of the sites that
// had gone stale.
func nearAutotestMention(lines []string, i int) bool {
	const window = 6
	lo, hi := i-window, i+window
	if lo < 0 {
		lo = 0
	}
	if hi >= len(lines) {
		hi = len(lines) - 1
	}
	for j := lo; j <= hi; j++ {
		if strings.Contains(lines[j], "autotest.sh") {
			return true
		}
	}
	return false
}

// quotedPlaceholders are placeholders that a shell parses happily, so only
// reading them catches them. Each entry has to be *impossible* in a working
// command rather than merely suspicious: a check that fires on correct input is
// a warning people learn to scroll past, which is KB-57's whole lesson.
//
// Unquoted placeholders — `<repo root>`, `<name>`, `<id>` — are not listed,
// because bash itself catches those and does it better than any word list: they
// are a syntax error, and a redirect or a heredoc is not.
var quotedPlaceholders = []struct{ text, why string }{
	{"…", "a typographic ellipsis, which is never valid in a command. Pasted verbatim it " +
		"became a hostname (`lookup …: no such host`) and an admin token that 401s every request"},
	{"/c/Users/you", "someone else's home directory; $HOME is correct when pasted"},
	{"<bot token>", "a placeholder credential, stored as the literal string"},
	{"<api key>", "a placeholder credential, stored as the literal string"},
}

// unguardedPathWriteRE finds a documented command that writes, removes or
// creates something at a path built from a bare variable: `> "$DIR/file"`.
//
// If that variable is empty the target becomes "/file" — the filesystem root —
// and on Git Bash that is C:\. It is empty far more often than it looks:
// MANUAL_TESTS.md §0.2 rule 1 is that variables do not cross windows, and every
// one of these blocks runs in a different terminal from the one that exported
// the path. The observed failure was `bash: /door-2.txt: Permission denied`,
// which is the *lucky* outcome; with write access to the root it succeeds
// silently and the check that follows looks in the empty folder it meant to.
//
// ${DIR:?message} is the whole fix: the shell refuses instead of writing.
var unguardedPathWriteRE = regexp.MustCompile(
	`(?:>>?|\brm\b|\bmkdir\b|\bcp\b|\bmv\b|\btouch\b)[^|;]*?"?\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?/`)

// checkDocumentedCommandsAreRunnable: a command block a reader is told to paste
// must be one that works when pasted.
//
// Four defects in four sections were this one shape — `<id>` in §8.4,
// `/c/Users/you` in §9.1, `postgres://…` in §9.2, `<bot token>` in SETUP.md §6
// — and the third was walked past while the second was being fixed eight lines
// below it. Four fixes and no check is how a class survives being fixed.
//
// Two oracles, because there are two ways to write one:
//
//   - `bash -n` parses every block. An unquoted placeholder is a syntax error,
//     and this needs no word list and cannot be fooled by a redirect.
//   - a short list of strings that parse fine but cannot work, for the ones
//     inside quotes — where the shell has no opinion and only a reader does.
func checkDocumentedCommandsAreRunnable() error {
	bash, bashErr := exec.LookPath("bash")
	if bashErr != nil {
		notChecked = append(notChecked, struct{ ref, why string }{"KB-58",
			"the shell-parse half needs bash on PATH; the string half ran. autotest.sh is a bash " +
				"script, so a suite run always parses them"})
	}
	blocks := 0
	for _, doc := range runnableDocs {
		src, err := os.ReadFile(repoFile(doc))
		if err != nil {
			return fmt.Errorf("read %s: %w", doc, err)
		}
		for _, b := range bashBlocks(string(src)) {
			blocks++
			for _, p := range quotedPlaceholders {
				for i, line := range strings.Split(b.body, "\n") {
					// A comment is prose that happens to live in a fence, and
					// "# …and the rest" is a legitimate thing to write at the
					// end of a working command.
					if strings.Contains(stripComment(line), p.text) {
						return fmt.Errorf("%s:%d is a command a reader is told to paste and it contains %q — %s:\n             %s",
							doc, b.line+1+i, p.text, p.why, strings.TrimSpace(line))
					}
				}
			}
			for i, line := range strings.Split(b.body, "\n") {
				code := stripComment(line)
				if m := unguardedPathWriteRE.FindStringSubmatch(code); m != nil &&
					!strings.Contains(code, "${"+m[1]+":?") && !strings.Contains(code, "${"+m[1]+":-") {
					return fmt.Errorf("%s:%d writes to a path built from $%s with no guard, so an empty "+
						"%s makes the target the filesystem root. Use ${%s:?say what to set}:\n             %s",
						doc, b.line+1+i, m[1], m[1], m[1], strings.TrimSpace(line))
				}
			}
			if bashErr != nil {
				continue
			}
			cmd := exec.Command(bash, "-n")
			cmd.Stdin = strings.NewReader(b.body)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("%s:%d is a command block that does not parse, so it cannot work when "+
					"pasted (an unquoted <placeholder> reads as a redirect):\n             %s",
					doc, b.line, strings.TrimSpace(string(out)))
			}
		}
	}
	if blocks < 20 {
		return fmt.Errorf("only %d command blocks were found across %d documents; the extraction has "+
			"stopped matching and this check is no longer checking anything", blocks, len(runnableDocs))
	}
	return nil
}

// ------------------------------------------------------------------ KB-63

// buildsAModuleRE finds a command that builds one of the module packages.
//
// Both spellings, because the documents used both: the workspace path
// `nexuscore/modules/discord` and the relative `./modules/discord`.
var buildsAModuleRE = regexp.MustCompile(`go build[^\n]*(?:nexuscore/|\./|"|\s)modules/[a-z][a-z0-9]*`)

// checkNoDocumentBuildsAModule: `go build -o bin/discord ./modules/discord`
// **exits 0** and writes a Go archive under that name, because the module
// packages stopped being commands when the one binary arrived — Core imports
// them and spawns itself as `nexuscore module <id>`.
//
// Nothing catches it. `go build` succeeds, the file is there and is the right
// size, `bash -n` (KB-58) parses the line, and the failure arrives much later
// as a spawn error naming the operating system: *"This version of %1 is not
// compatible with the version of Windows you're running"*, or `exec format
// error`. Six documents and two scripts still said to do it, so following
// SETUP.md end to end produced a Core that started zero modules.
//
// The oracle is the command, not the package list: a module that becomes a
// command again would be a deliberate change, and this check would then be
// correctly failing rather than quietly wrong. Prose is exempt — SETUP.md's own
// warning quotes the bad command, and a check that cannot tell an instruction
// from a warning about it forces the warning out.
func checkNoDocumentBuildsAModule() error {
	sources := append([]string{}, runnableDocs...)
	scripts, err := filepath.Glob(repoFile("scripts/manual/*.sh"))
	if err != nil {
		return fmt.Errorf("list scripts: %w", err)
	}
	for _, p := range scripts {
		sources = append(sources, "scripts/manual/"+filepath.Base(p))
	}
	sources = append(sources, "autotest.sh", "scenario-test.sh", "smoke-test.sh")

	for _, src := range sources {
		body, err := os.ReadFile(repoFile(src))
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
		text := string(body)
		// A .md is instruction only inside a fence; a .sh is instruction
		// everywhere except its comments.
		var lines []string
		var offset int
		if strings.HasSuffix(src, ".md") {
			for _, b := range bashBlocks(text) {
				lines = append(lines, strings.Split(b.body, "\n")...)
			}
			offset = -1 // line numbers are per-block; name the file instead
		} else {
			lines = strings.Split(text, "\n")
			offset = 1
		}
		for i, line := range lines {
			code := stripComment(line)
			if !buildsAModuleRE.MatchString(code) {
				continue
			}
			where := src
			if offset > 0 {
				where = fmt.Sprintf("%s:%d", src, i+offset)
			}
			return fmt.Errorf("%s builds a module package as a binary:\n             %s\n"+
				"             That exits 0 and writes a Go archive: nexuscore/modules/* are libraries, and\n"+
				"             Core runs one by spawning itself as `nexuscore module <id>`. Build\n"+
				"             ./core/cmd/nexuscore and name the module in NEXUSCORE_MODULES instead",
				where, strings.TrimSpace(line))
		}
	}
	return nil
}

// stripComment removes a shell comment from a line, respecting quotes — a "#"
// inside '...' or "..." is data, not a comment, and a URL fragment or a colour
// literal would otherwise truncate the line being examined.
func stripComment(line string) string {
	var qs, qd bool
	for i, r := range line {
		switch {
		case r == '\'' && !qd:
			qs = !qs
		case r == '"' && !qs:
			qd = !qd
		case r == '#' && !qs && !qd:
			return line[:i]
		}
	}
	return line
}

// bashBlocks returns every ```bash fence in a markdown document, with the line
// the fence opened on. A leading "> " is stripped: several of these blocks live
// inside blockquotes, and the quote marker is markdown, not shell.
func bashBlocks(text string) []struct {
	body string
	line int
} {
	var out []struct {
		body string
		line int
	}
	var buf []string
	open, start := false, 0
	for n, raw := range strings.Split(text, "\n") {
		line := strings.TrimPrefix(strings.TrimPrefix(raw, ">"), " ")
		switch {
		case !open && strings.TrimSpace(line) == "```bash":
			open, start, buf = true, n+1, nil
		case open && strings.TrimSpace(line) == "```":
			out = append(out, struct {
				body string
				line int
			}{strings.Join(buf, "\n"), start})
			open = false
		case open:
			buf = append(buf, line)
		}
	}
	return out
}

// ------------------------------------------------------------------ KB-13

// checkStartRouteContext: the route must hand the module a context that
// outlives the HTTP response. The module records the ctx it was given; after
// the response is written, that ctx must still be live.
func checkStartRouteContext() error {
	base, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()

	mgr := newManager()
	rec := &ctxRecordingModule{name: "ctxmod"}
	if err := mgr.Register(rec); err != nil {
		return err
	}
	srv, _ := testServer(mgr, base)

	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/modules/ctxmod/start", nil))
	if w.Code != http.StatusOK {
		return fmt.Errorf("start route returned %d: %s", w.Code, w.Body.String())
	}

	got := rec.ctx()
	if got == nil {
		return errors.New("the module was never started")
	}
	// The response has been written. A request-scoped context would be done.
	select {
	case <-got.Done():
		return errors.New("the context handed to Module.Start is already cancelled after the response — " +
			"an in-process module deriving work from it would be dead on arrival")
	default:
	}
	// And it is the process-lifetime one, so shutdown still reaches the module.
	cancelBase()
	select {
	case <-got.Done():
	case <-time.After(time.Second):
		return errors.New("cancelling the base context did not reach the module; it is not the process-lifetime one")
	}
	return nil
}

type ctxRecordingModule struct {
	name string
	mu   sync.Mutex
	got  context.Context
}

func (c *ctxRecordingModule) Name() string { return c.name }
func (c *ctxRecordingModule) Start(ctx context.Context, _ module.Deps) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = ctx
	return nil
}
func (c *ctxRecordingModule) Stop(context.Context) error { return nil }
func (c *ctxRecordingModule) ctx() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got
}

// ------------------------------------------------------------------ KB-3

// checkHealthPolling: a module that is running but not working must stop being
// reported as "running". Before, status was set once when Start returned nil
// and never looked at again.
func checkHealthPolling() error {
	mgr := newManager()
	mod := &fakeModule{name: "watcher", healthy: true}
	if err := mgr.Register(mod); err != nil {
		return err
	}
	ctx := context.Background()
	if err := mgr.Start(ctx, "watcher"); err != nil {
		return err
	}

	if n := mgr.CheckHealth(ctx); n != 1 {
		return fmt.Errorf("CheckHealth asked %d modules, want 1", n)
	}
	if s := statusOf(mgr, "watcher"); s != module.StatusRunning {
		return fmt.Errorf("a healthy module is %s, want running", s)
	}

	// The folder goes away underneath it.
	mod.mu.Lock()
	mod.healthy = false
	mod.mu.Unlock()

	mgr.CheckHealth(ctx)
	if s := statusOf(mgr, "watcher"); s != module.StatusUnhealthy {
		return fmt.Errorf("an unhealthy module is reported %s, want unhealthy", s)
	}
	var reported string
	for _, info := range mgr.List() {
		if info.Name == "watcher" {
			reported = info.HealthCheckedAt
		}
	}
	if reported == "" {
		return errors.New("nothing records when health was last checked")
	}

	// And it comes back.
	mod.mu.Lock()
	mod.healthy = true
	mod.mu.Unlock()
	mgr.CheckHealth(ctx)
	if s := statusOf(mgr, "watcher"); s != module.StatusRunning {
		return fmt.Errorf("a recovered module is %s, want running", s)
	}

	// A module that does not answer health is left alone rather than guessed at.
	mgr2 := newManager()
	silent := &noHealthModule{name: "silent"}
	if err := mgr2.Register(silent); err != nil {
		return err
	}
	if err := mgr2.Start(ctx, "silent"); err != nil {
		return err
	}
	if n := mgr2.CheckHealth(ctx); n != 0 {
		return fmt.Errorf("CheckHealth asked %d modules that cannot answer", n)
	}
	if s := statusOf(mgr2, "silent"); s != module.StatusRunning {
		return fmt.Errorf("a module with no health check is %s, want running", s)
	}
	return nil
}

type noHealthModule struct{ name string }

func (n *noHealthModule) Name() string                             { return n.name }
func (n *noHealthModule) Start(context.Context, module.Deps) error { return nil }
func (n *noHealthModule) Stop(context.Context) error               { return nil }

func statusOf(mgr *module.Manager, name string) module.Status {
	for _, info := range mgr.List() {
		if info.Name == name {
			return info.Status
		}
	}
	return ""
}

// ------------------------------------------------------------------ KB-1

// checkRulesAPI: the whole point. A rule created over HTTP must be live
// immediately — no restart, no polling window — and must actually fire.
func checkRulesAPI() error {
	bus := eventbus.New(64)
	st := memstore.New()
	engine, err := rules.New(rules.Config{Bus: bus, Store: st, Events: st, Logger: quiet()})
	if err != nil {
		return err
	}
	defer engine.Close()

	srv := api.New(bus, st, newManager(), secrets.Unavailable(errors.New("none")), api.Config{
		CORSOrigins: "*", Rules: st, RuleEngine: engine,
	}, quiet())
	h := srv.Handler()

	seen := bus.Subscribe("module.ai.completion_request")
	defer bus.Unsubscribe(seen)

	// Empty to begin with.
	if body, code := doJSON(h, http.MethodGet, "/api/v1/rules", ""); code != 200 || strings.TrimSpace(body) != "[]" {
		return fmt.Errorf("GET /api/v1/rules = %d %s, want 200 []", code, body)
	}

	// Create.
	body, code := doJSON(h, http.MethodPost, "/api/v1/rules", `{
		"name":"from the api","topic":"webhook.github","field":"action","equals":"opened",
		"action":{"kind":"publish","topic":"module.ai.completion_request"}}`)
	if code != http.StatusCreated {
		return fmt.Errorf("POST /api/v1/rules = %d %s, want 201", code, body)
	}
	var created rules.Rule
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		return fmt.Errorf("decoding the created rule: %w", err)
	}
	if created.ID == "" || !created.Enabled {
		return fmt.Errorf("created rule is %+v; want an id and enabled by default", created)
	}

	// Live immediately — this is what Reload-on-write buys.
	bus.Publish(context.Background(), eventbus.Event{
		ID: "hook-1", Topic: "webhook.github", Payload: []byte(`{"action":"opened"}`),
	})
	if err := awaitEvent(seen, 2*time.Second); err != nil {
		return fmt.Errorf("a rule created over HTTP did not fire: %w", err)
	}

	// Invalid rules are refused with the reason, not accepted and ignored.
	if body, code := doJSON(h, http.MethodPost, "/api/v1/rules", `{"topic":"x"}`); code != http.StatusBadRequest {
		return fmt.Errorf("a rule with no action = %d %s, want 400", code, body)
	}
	if body, code := doJSON(h, http.MethodPost, "/api/v1/rules", `{"nonsense":true}`); code != http.StatusBadRequest {
		return fmt.Errorf("an unknown field = %d %s, want 400", code, body)
	}

	// Update: disabling through the API takes it out of the live set.
	body, code = doJSON(h, http.MethodPut, "/api/v1/rules/"+created.ID, `{
		"name":"paused","topic":"webhook.github","field":"action","equals":"opened","enabled":false,
		"action":{"kind":"publish","topic":"module.ai.completion_request"}}`)
	if code != http.StatusOK {
		return fmt.Errorf("PUT /api/v1/rules/{id} = %d %s, want 200", code, body)
	}
	drain(seen)
	bus.Publish(context.Background(), eventbus.Event{
		ID: "hook-2", Topic: "webhook.github", Payload: []byte(`{"action":"opened"}`),
	})
	if err := awaitEvent(seen, 200*time.Millisecond); err == nil {
		return errors.New("a rule disabled over HTTP still fired")
	}

	// Update of something absent is 404, not a silent insert.
	if _, code := doJSON(h, http.MethodPut, "/api/v1/rules/nope", `{
		"topic":"x","action":{"kind":"publish","topic":"y"}}`); code != http.StatusNotFound {
		return fmt.Errorf("PUT on a missing rule = %d, want 404", code)
	}

	// Delete, and it is gone from the live set and the store.
	if _, code := doJSON(h, http.MethodDelete, "/api/v1/rules/"+created.ID, ""); code != http.StatusNoContent {
		return fmt.Errorf("DELETE /api/v1/rules/{id} = %d, want 204", code)
	}
	if _, code := doJSON(h, http.MethodDelete, "/api/v1/rules/"+created.ID, ""); code != http.StatusNoContent {
		return errors.New("DELETE is not idempotent")
	}
	if body, _ := doJSON(h, http.MethodGet, "/api/v1/rules", ""); strings.Contains(body, created.ID) {
		return errors.New("the deleted rule is still listed")
	}
	if len(engine.Rules()) != 0 {
		return fmt.Errorf("the engine still holds %d rules after the delete", len(engine.Rules()))
	}

	// With the engine off, the routes say how to turn it on rather than 404.
	off := api.New(bus, st, newManager(), secrets.Unavailable(errors.New("none")), api.Config{CORSOrigins: "*"}, quiet())
	if body, code := doJSON(off.Handler(), http.MethodGet, "/api/v1/rules", ""); code != http.StatusServiceUnavailable ||
		!strings.Contains(body, "NEXUSCORE_RULES_ENABLED") {
		return fmt.Errorf("rules routes with the engine off = %d %s; want 503 naming NEXUSCORE_RULES_ENABLED", code, body)
	}
	return nil
}

// ------------------------------------------------------------------ KB-2

func checkRateLimit() error {
	bus := eventbus.New(256)
	st := memstore.New()
	if _, err := st.CreateRule(context.Background(), rules.Rule{
		Topic: "in.*", Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true,
	}); err != nil {
		return err
	}
	engine, err := rules.New(rules.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(), MaxActionsPerMinute: 5,
	})
	if err != nil {
		return err
	}
	defer engine.Close()

	out := bus.Subscribe("out.topic")
	defer bus.Unsubscribe(out)

	for i := 0; i < 40; i++ {
		bus.Publish(context.Background(), eventbus.Event{ID: fmt.Sprintf("r-%d", i), Topic: "in.thing"})
	}
	time.Sleep(300 * time.Millisecond)

	b := engine.Budget()
	if b.Actions != 5 {
		return fmt.Errorf("the engine took %d actions with a limit of 5/minute", b.Actions)
	}
	if b.Refused < 30 {
		return fmt.Errorf("Refused = %d; the rest of the burst should have been refused, not queued", b.Refused)
	}
	if got := countBuffered(out); got != 5 {
		return fmt.Errorf("%d events reached the action topic, want 5", got)
	}
	// A refused action is dropped, not deferred: nothing more arrives later.
	time.Sleep(300 * time.Millisecond)
	if got := countBuffered(out); got != 0 {
		return fmt.Errorf("%d more events arrived after the burst; refused actions are being queued", got)
	}
	return nil
}

func checkTotalCeiling() error {
	bus := eventbus.New(256)
	st := memstore.New()
	if _, err := st.CreateRule(context.Background(), rules.Rule{
		Topic: "in.*", Action: rules.Action{Kind: rules.ActionPublish, Topic: "out.topic"}, Enabled: true,
	}); err != nil {
		return err
	}
	// Per-minute unlimited, total capped: the case a folder restore produces.
	engine, err := rules.New(rules.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(),
		MaxActionsPerMinute: -1, MaxActionsTotal: 3,
	})
	if err != nil {
		return err
	}
	defer engine.Close()

	for i := 0; i < 50; i++ {
		bus.Publish(context.Background(), eventbus.Event{ID: fmt.Sprintf("t-%d", i), Topic: "in.thing"})
	}
	time.Sleep(300 * time.Millisecond)

	b := engine.Budget()
	if b.Actions != 3 {
		return fmt.Errorf("the engine took %d actions with a total ceiling of 3", b.Actions)
	}
	if b.MaxActionsPerMinute != 0 {
		return fmt.Errorf("MaxActionsPerMinute = %d, want 0 (explicitly unlimited)", b.MaxActionsPerMinute)
	}
	return nil
}

// ------------------------------------------------------------------ KB-21

func checkOversizedBody() error {
	srv, _ := testServer(nil, nil)
	big := `{"value":"` + strings.Repeat("x", 70<<10) + `"}`
	body, code := doJSON(srv.Handler(), http.MethodPut, "/api/v1/secrets/some.key", big)
	if code != http.StatusBadRequest {
		return fmt.Errorf("an oversized body = %d, want 400", code)
	}
	if !strings.Contains(body, "too large") {
		return fmt.Errorf("an oversized body is reported as %q; it should say it was too large", strings.TrimSpace(body))
	}
	// A genuinely malformed body still reports as malformed.
	body, code = doJSON(srv.Handler(), http.MethodPut, "/api/v1/secrets/some.key", `{"value":`)
	if code != http.StatusBadRequest || !strings.Contains(body, "invalid JSON") {
		return fmt.Errorf("a malformed body = %d %q, want 400 invalid JSON", code, strings.TrimSpace(body))
	}
	return nil
}

func checkSinglePrefix() error {
	defer restoreEnv("NEXUSCORE_ADMIN_TOKEN", "NEXUSCORE_WEBHOOK_SECRET")()
	os.Setenv("NEXUSCORE_WEBHOOK_SECRET", "s")
	os.Unsetenv("NEXUSCORE_ADMIN_TOKEN")

	_, err := config.Load()
	if err == nil {
		return errors.New("a missing admin token was accepted")
	}
	if strings.Count(err.Error(), "config: ") != 1 {
		return fmt.Errorf("the error is prefixed more than once: %q", err.Error())
	}
	return nil
}

// ------------------------------------------------------------------ still open

// checkOverlapUnchecked: nothing in Core compares module folder paths, so two
// watchers can be pointed at one folder and each will announce the other's
// writes. Asserted as still-true so the register does not claim otherwise.
func checkOverlapRefused() error {
	dir, err := os.MkdirTemp("", "defectcheck-folder")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	first, err := folderkit.Open(dir, "NEXUSCORE_NOTEPADPP_FOLDER_PATH",
		folderkit.Nouns{Item: "file", Place: "watched folder"})
	if err != nil {
		return err
	}
	if err := first.Claim("notepadpp"); err != nil {
		return fmt.Errorf("the first module could not claim a free folder: %w", err)
	}

	// The same folder, opened by the other module — which is what pointing both
	// at one folder looks like from inside.
	second, err := folderkit.Open(dir, "NEXUSCORE_OBSIDIAN_VAULT_PATH",
		folderkit.Nouns{Item: "note", Place: "vault"})
	if err != nil {
		return err
	}
	err = second.Claim("obsidian")
	if err == nil {
		return errors.New("a second module claimed a folder another module is already watching: " +
			"every save is published twice, each module announces the other's writes, and a rule " +
			"joining them is an unbounded loop the rule engine's chain bound cannot catch")
	}
	if !strings.Contains(err.Error(), "notepadpp") {
		return fmt.Errorf("the refusal does not name the holder, so nobody can act on it: %v", err)
	}
	// And the same module restarting is not a conflict, or a crash would leave
	// the folder unusable and teach people to delete the marker by hand.
	if err := first.Claim("notepadpp"); err != nil {
		return fmt.Errorf("a module could not reclaim its own folder: %w", err)
	}
	return nil
}

// checkBusStatsOverHTTP: KB-8's remaining half. The drop counters existed
// in-process and nothing exposed them, so "is this Core losing events" could
// only be answered by reading a log on a machine you may not be on.
func checkBusStatsOverHTTP() error {
	st := memstore.New()
	bus := eventbus.New(2) // tiny, so a drop is one publish away
	srv := api.New(bus, st, newManager(),
		secrets.Unavailable(errors.New("defectcheck: no secrets")),
		api.Config{CORSOrigins: "*"}, quiet())
	h := srv.Handler()

	sub := bus.Subscribe("check.*")
	defer bus.Unsubscribe(sub)
	for i := 0; i < 6; i++ {
		bus.Publish(context.Background(), eventbus.Event{ID: "e", Topic: "check.alive", Source: "defectcheck"})
	}

	body, status := doJSON(h, "GET", "/api/v1/bus", "")
	if status != http.StatusOK {
		return fmt.Errorf("GET /api/v1/bus returned %d: %s", status, body)
	}
	if !strings.Contains(body, `"dropped"`) {
		return fmt.Errorf("/api/v1/bus does not report drops: %s", body)
	}
	if strings.Contains(body, `"dropped":0,"subscribers"`) {
		return fmt.Errorf("the bus dropped deliveries and /api/v1/bus reports none: %s", body)
	}
	if !strings.Contains(body, `"pattern":"check.*"`) {
		return fmt.Errorf("/api/v1/bus does not say *who* is behind: %s", body)
	}
	return nil
}

// checkWebhookNeedsToken: the HMAC signature exists so an untrusted caller can
// prove a payload without holding an admin credential, and the route still
// requires both. Asserted as still-true; it is a decision, not an oversight,
// and until it is decided the register must not claim it is fixed.
func checkWebhookNeedsToken() error {
	mw := auth.Middleware("the-token", func(r *http.Request) bool {
		return r.Method == http.MethodOptions || r.URL.Path == "/healthz"
	})
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github", strings.NewReader("{}")))
	if rec.Code != http.StatusUnauthorized {
		return fmt.Errorf("an unauthenticated webhook now returns %d; if the route was deliberately "+
			"exempted, KB-12 is resolved and this check should say so", rec.Code)
	}
	return nil
}

// ------------------------------------------------------------------ helpers

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func loadConfig() (config.Config, error) {
	defer restoreEnv("NEXUSCORE_WEBHOOK_SECRET", "NEXUSCORE_ADMIN_TOKEN")()
	os.Setenv("NEXUSCORE_WEBHOOK_SECRET", "s")
	os.Setenv("NEXUSCORE_ADMIN_TOKEN", "t")
	return config.Load()
}

// testServer builds an api.Server over real infrastructure. mgr and baseCtx
// may be nil.
func testServer(mgr *module.Manager, baseCtx context.Context) (*api.Server, *memstore.Store) {
	if mgr == nil {
		mgr = newManager()
	}
	st := memstore.New()
	return api.New(eventbus.New(16), st, mgr, secrets.Unavailable(errors.New("defectcheck: no secrets")),
		api.Config{CORSOrigins: "*", BaseContext: baseCtx}, quiet()), st
}

func doJSON(h http.Handler, method, path, body string) (string, int) {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String(), rec.Code
}

func awaitEvent(sub eventbus.Subscription, within time.Duration) error {
	select {
	case evt, ok := <-sub.C():
		if !ok {
			return errors.New("subscription closed")
		}
		_ = evt
		return nil
	case <-time.After(within):
		return fmt.Errorf("no event within %s", within)
	}
}

func drain(sub eventbus.Subscription) {
	for {
		select {
		case <-sub.C():
		default:
			return
		}
	}
}

func countBuffered(sub eventbus.Subscription) int {
	n := 0
	for {
		select {
		case <-sub.C():
			n++
		default:
			return n
		}
	}
}

// restoreEnv snapshots the named variables and returns a function that puts
// them back, so one check's environment cannot leak into the next.
func restoreEnv(keys ...string) func() {
	type saved struct {
		val string
		set bool
	}
	old := make(map[string]saved, len(keys))
	for _, k := range keys {
		v, ok := os.LookupEnv(k)
		old[k] = saved{v, ok}
	}
	return func() {
		for k, s := range old {
			if s.set {
				os.Setenv(k, s.val)
			} else {
				os.Unsetenv(k)
			}
		}
	}
}

// -------------------------------------------------------------- KB-33, KB-34

// checkWorkflowBypassesSpendLimit asserts that the rule engine's budget does
// not see a workflow step, which is KB-33 and is still true.
//
// Both engines run on one bus with one store, exactly as main.go wires them,
// and the rule engine is given a limit of one action per minute. Twenty
// triggers then produce twenty module requests through the workflow engine
// while the rule engine's budget reports it took none — because it did take
// none, and because nothing asked it whether anyone else could.
func checkWorkflowBypassesSpendLimit() error {
	bus := eventbus.New(1024)
	st := memstore.New()

	ruleEngine, err := rules.New(rules.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(), MaxActionsPerMinute: 1,
	})
	if err != nil {
		return err
	}
	defer ruleEngine.Close()

	if _, err := st.CreateWorkflow(context.Background(), workflows.Workflow{
		Trigger: "in.*",
		Steps:   []workflows.Step{{ModuleID: "ai", Action: "completion"}},
		Enabled: true,
	}); err != nil {
		return err
	}
	// Concurrency explicitly unlimited, so the only limit that could refuse
	// anything here is the one under test. With the default of 16, a burst of
	// 20 triggers is partly refused by the *concurrency* cap and the check
	// would measure the wrong mechanism — which is itself the point KB-33
	// makes: MAX_CONCURRENT_RUNS is not a spend control, and a check that let
	// it stand in for one would be repeating the mistake in the register.
	maxRuns := -1
	wfEngine, err := workflows.New(workflows.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(), MaxConcurrentRuns: maxRuns,
	})
	if err != nil {
		return err
	}
	defer wfEngine.Close()

	out := bus.Subscribe("module.ai.completion_request")
	defer bus.Unsubscribe(out)

	const triggers = 20
	for i := 0; i < triggers; i++ {
		bus.Publish(context.Background(), eventbus.Event{
			ID: fmt.Sprintf("wf-%d", i), Topic: "in.thing", Source: "defectcheck",
		})
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && wfEngine.Stats().Completed < triggers {
		time.Sleep(5 * time.Millisecond)
	}
	if s := wfEngine.Stats(); s.Refused != 0 {
		return fmt.Errorf("the workflow engine refused %d runs with concurrency unlimited", s.Refused)
	}

	got := countBuffered(out)
	if got != triggers {
		return fmt.Errorf(
			"%d requests reached the paid module's topic, want %d — if this is now fewer, "+
				"something is limiting workflow steps and KB-33 is fixed", got, triggers)
	}
	if b := ruleEngine.Budget(); b.Actions != 0 || b.Refused != 0 {
		return fmt.Errorf(
			"the rule engine's budget reports actions=%d refused=%d; it now sees workflow "+
				"steps, so KB-33 is fixed and this file overstates what is broken",
			b.Actions, b.Refused)
	}
	return nil
}

// checkFireAndForgetAlwaysSucceeds asserts KB-34: a step against a module that
// publishes no result is recorded as successful whether or not anything is
// listening, so the next step runs and the run reads done.
//
// Nothing subscribes to the request topic here, which is what a stopped module
// looks like from the bus's side. If this ever fails because the run came back
// failed, a module grew a result topic or the engine learned to confirm — and
// KB-34's entry needs rewriting rather than this check deleting.
func checkFireAndForgetAlwaysSucceeds() error {
	bus := eventbus.New(256)
	st := memstore.New()

	if _, err := st.CreateWorkflow(context.Background(), workflows.Workflow{
		Trigger: "in.*",
		Steps: []workflows.Step{
			{ModuleID: "discord", Action: "send"},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}); err != nil {
		return err
	}
	engine, err := workflows.New(workflows.Config{
		Bus: bus, Store: st, Events: st, Logger: quiet(),
	})
	if err != nil {
		return err
	}
	defer engine.Close()

	bus.Publish(context.Background(), eventbus.Event{
		ID: "kb34", Topic: "in.thing", Source: "defectcheck",
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		done, err := st.ListRuns(context.Background(), workflows.RunFilter{Status: workflows.RunDone})
		if err != nil {
			return err
		}
		if len(done) == 1 {
			if done[0].Step != 2 {
				return fmt.Errorf("the run reached step %d, want 2 — the second step should have run", done[0].Step)
			}
			return nil
		}
		failed, err := st.ListRuns(context.Background(), workflows.RunFilter{Status: workflows.RunFailed})
		if err != nil {
			return err
		}
		if len(failed) > 0 {
			return fmt.Errorf(
				"the run failed (%q); a step against a silent module is now confirmed somehow, "+
					"so KB-34 is fixed and this file overstates what is broken", failed[0].Error)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("no run finished within the deadline")
}

// checkAbsentContentRefused: KB-49. A write request with no content *field* is
// refused, so a rule forwarding a change event straight into a write cannot
// blank a file.
//
// Checked by reading the parser rather than by running a module: the parsers
// live in proto/modulekit/folderkit, which this binary may import — but the
// property that matters is that **both** folder modules route through that one
// parser, and a copy reappearing in a module is the regression. So the check is
// that neither module declares its own.
func checkAbsentContentRefused() error {
	kit := filepath.Join(resolvedRoot, "proto", "modulekit", "folderkit", "parse.go")
	src, err := os.ReadFile(kit)
	if err != nil {
		return fmt.Errorf("read %s: %w", kit, err)
	}
	if !strings.Contains(string(src), "content is required") {
		return fmt.Errorf("%s no longer refuses a write request with no content field; a rule "+
			"forwarding file_changed into write_request would blank the file, silently", kit)
	}
	for _, mod := range []string{"notepadpp", "obsidian"} {
		p := filepath.Join(resolvedRoot, "modules", mod, "payload.go")
		b, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		if strings.Contains(string(b), "func parseWriteRequest") {
			return fmt.Errorf("%s declares its own parseWriteRequest again; the shared one in "+
				"folderkit is what keeps the two modules from drifting (KB-20)", p)
		}
	}
	return nil
}

// checkInstanceSettingsAreConfiguration: KB-50. A module's settings are read
// per *instance*, not from a compiled-in constant, or two instances of one
// template share one folder.
func checkInstanceSettingsAreConfiguration() error {
	// Read rather than run: defectcheck lives in core's module graph and
	// proto/modulekit lives in proto's, so this asserts the property at its
	// source — that the folder modules resolve their settings through
	// modulekit.SettingFrom and not from a constant of their own.
	for _, tc := range []struct{ mod, file, constant string }{
		{"notepadpp", "folder.go", "NEXUSCORE_NOTEPADPP_FOLDER_PATH"},
		{"obsidian", "vault.go", "NEXUSCORE_OBSIDIAN_VAULT_PATH"},
	} {
		p := filepath.Join(resolvedRoot, "modules", tc.mod, tc.file)
		b, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		src := string(b)
		if !strings.Contains(src, "modulekit.SettingFrom(") {
			return fmt.Errorf("%s no longer resolves its folder path per instance: two instances "+
				"of one template would read one variable and watch the same folder, publishing "+
				"every save twice and each seeing the other's writes as external edits", p)
		}
		if strings.Contains(src, "getenv("+strconv.Quote(tc.constant)+")") {
			return fmt.Errorf("%s reads %s directly again; that constant is the *fallback*, not "+
				"the setting", p, tc.constant)
		}
	}
	return nil
}

// checkRecycledPIDReclaimed: KB-51. A lock naming a pid that is alive but is a
// *different, newer* process is reclaimed. Otherwise a crash plus a reboot
// refuses every future boot, naming a pid that is not NexusCore.
func checkRecycledPIDReclaimed() error {
	dir, err := os.MkdirTemp("", "defectcheck-lock")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "recycled.lock")

	// This process stands in for the recycled pid: alive, and certainly not
	// started in 2020.
	rec := instance.Record{
		PID: os.Getpid(), NodeID: "crashed-core",
		StartedAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}

	lock, err := instance.Acquire(path, instance.Record{NodeID: "new-core"})
	if err != nil {
		return fmt.Errorf("a lock held by a recycled pid was not reclaimed: %w\n"+
			"             Core would refuse to start until somebody deleted the lock file, "+
			"which is the habit this guard must not teach", err)
	}
	defer lock.Release()

	// The other direction matters more: a genuinely live holder is still
	// refused, or two Cores run.
	live := instance.Record{PID: os.Getpid(), NodeID: "running-core", StartedAt: time.Now().UTC()}
	data, err = json.Marshal(live)
	if err != nil {
		return err
	}
	livePath := filepath.Join(dir, "live.lock")
	if err := os.WriteFile(livePath, data, 0o600); err != nil {
		return err
	}
	if l, err := instance.Acquire(livePath, instance.Record{NodeID: "second-core"}); err == nil {
		l.Release()
		return errors.New("a second Core took a lock held by a live process")
	}
	return nil
}

// checkSecretsPathConfigurable: KB-52. The encrypted secrets file's location is
// configuration, so a test harness or a second Core can keep out of the
// developer's machine-wide credential store.
func checkSecretsPathConfigurable() error {
	restore := restoreEnv("NEXUSCORE_SECRETS_PATH")
	defer restore()
	os.Setenv("NEXUSCORE_SECRETS_PATH", "/tmp/defectcheck-secrets.enc")

	cfg, err := loadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if cfg.SecretsPath != "/tmp/defectcheck-secrets.enc" {
		return fmt.Errorf("NEXUSCORE_SECRETS_PATH did not reach the config (got %q)", cfg.SecretsPath)
	}
	// Config carrying it is half the story; main.go has to hand it to the
	// secrets package. It passed an empty Config for the whole life of the
	// project while secrets.Config's own comment said config should set it.
	p := filepath.Join(resolvedRoot, "core", "cmd", "nexuscore", "main.go")
	src, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("read %s: %w", p, err)
	}
	if !strings.Contains(string(src), "FilePath:  cfg.SecretsPath") {
		return fmt.Errorf("%s does not pass cfg.SecretsPath to secrets.New; the setting exists "+
			"and does nothing, and every Core on the machine shares one credential file", p)
	}
	// The file path alone is half of it. On a desktop session secrets.New
	// prefers the OS keyring, so without ForceFile a harness still seeds the
	// machine's keyring with its throwaway credentials — the redirect covers a
	// backend that was not selected.
	restoreForce := restoreEnv("NEXUSCORE_SECRETS_FORCE_FILE")
	defer restoreForce()
	os.Setenv("NEXUSCORE_SECRETS_FORCE_FILE", "1")
	cfg, err = loadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if !cfg.SecretsForceFile {
		return errors.New("NEXUSCORE_SECRETS_FORCE_FILE did not reach the config")
	}
	if !strings.Contains(string(src), "ForceFile: cfg.SecretsForceFile") {
		return fmt.Errorf("%s does not pass cfg.SecretsForceFile to secrets.New; on a desktop "+
			"session the keyring is preferred, so a harness still writes into the machine's "+
			"keyring however the file path is set", p)
	}
	return nil
}
