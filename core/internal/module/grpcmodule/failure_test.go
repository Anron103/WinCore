package grpcmodule

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
)

// testDeps is the real Core infrastructure a Proxy is started against, with a
// deliberately unusable secrets backend — none of these tests get far enough
// to need one.
func testDeps() module.Deps {
	return module.Deps{
		Bus:     eventbus.New(0),
		Store:   memstore.New(),
		Secrets: secrets.Unavailable(errors.New("test: no secrets")),
		Logger:  slog.Default(),
	}
}

// A module binary that cannot be spawned must fail Start with an error and
// nothing else.
//
// Regression test. Start used to launch `go func() { p.srv.Serve(lis) }()`
// reading the field rather than a local: when the spawn failed, Start's
// deferred unwind ran teardown and set p.srv to nil, and if that happened
// before the goroutine was scheduled it called Serve on a nil *grpc.Server
// and panicked — on its own goroutine, where no recover in Start or Manager
// could contain it, taking the whole Core process down.
//
// The panic is a scheduling race, so one attempt is not enough to see it: a
// single Start reproduced it maybe one run in ten. The loop is what makes
// this test reliable — with the bug reintroduced it panics well within these
// iterations at every GOMAXPROCS tried (1, 2 and 4). Do not reduce it to a
// single attempt.
func TestStartWithUnspawnableCommandDoesNotPanic(t *testing.T) {
	const attempts = 30

	for i := 0; i < attempts; i++ {
		proxy := New(Config{
			Name:        "brokenmodule",
			ModuleAddr:  freeAddr(t),
			Command:     []string{"/nonexistent/nexuscore-module-binary"},
			DialTimeout: time.Second,
		})

		err := proxy.Start(context.Background(), testDeps())
		if err == nil {
			t.Fatal("Start = nil error for a command that cannot be spawned")
		}
		if !strings.Contains(err.Error(), "spawn module") {
			t.Fatalf("error = %v, want it to name the spawn failure", err)
		}

		// A failed Start left nothing behind, so Stop is a clean no-op.
		if err := proxy.Stop(context.Background()); err != nil {
			t.Fatalf("Stop after a failed Start: %v", err)
		}
	}

	// Give any straggling serve goroutine time to run and panic if the bug
	// is back.
	time.Sleep(100 * time.Millisecond)
}

// A module that is never reachable must fail Start within DialTimeout rather
// than block Core's startup indefinitely.
func TestStartWithUnreachableModuleTimesOut(t *testing.T) {
	proxy := New(Config{
		Name: "unreachable",
		// Port 1 on loopback: reserved, nothing listens there.
		ModuleAddr:  "127.0.0.1:1",
		DialTimeout: 500 * time.Millisecond,
	})

	start := time.Now()
	err := proxy.Start(context.Background(), testDeps())
	elapsed := time.Since(start)

	if err == nil {
		_ = proxy.Stop(context.Background())
		t.Fatal("Start = nil error against an address nothing is listening on")
	}
	if elapsed > 5*time.Second {
		t.Errorf("Start took %s; DialTimeout was 500ms and must bound it", elapsed)
	}
	if err := proxy.Stop(context.Background()); err != nil {
		t.Errorf("Stop after a failed Start: %v", err)
	}
}

// Config validation happens before anything is acquired, so an incomplete
// Config fails cleanly and Stop stays safe.
func TestStartRejectsIncompleteConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no name": {ModuleAddr: "127.0.0.1:1"},
		"no addr": {Name: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			proxy := New(cfg)
			if err := proxy.Start(context.Background(), testDeps()); err == nil {
				t.Fatal("Start = nil error for an incomplete Config")
			}
			if err := proxy.Stop(context.Background()); err != nil {
				t.Errorf("Stop: %v", err)
			}
		})
	}
}

// One module failing to start must not stop the Manager from starting the
// others — the isolation StartAll documents, and what lets Core keep serving
// with a module reported "failed". main.go depends on this.
func TestManagerIsolatesOneFailingModule(t *testing.T) {
	deps := testDeps()
	mgr := module.NewManager(deps)

	if err := mgr.Register(&okModule{name: "first"}); err != nil {
		t.Fatalf("register first: %v", err)
	}
	broken := New(Config{
		Name:        "broken",
		ModuleAddr:  freeAddr(t),
		Command:     []string{"/nonexistent/nexuscore-module-binary"},
		DialTimeout: time.Second,
	})
	if err := mgr.Register(broken); err != nil {
		t.Fatalf("register broken: %v", err)
	}
	if err := mgr.Register(&okModule{name: "last"}); err != nil {
		t.Fatalf("register last: %v", err)
	}

	if err := mgr.StartAll(context.Background()); err == nil {
		t.Fatal("StartAll = nil error with one module failing")
	}

	statuses := map[string]module.Status{}
	for _, info := range mgr.List() {
		statuses[info.Name] = info.Status
	}
	// The module registered *after* the broken one must still have started:
	// that is the difference between isolating a failure and aborting on it.
	for _, name := range []string{"first", "last"} {
		if statuses[name] != module.StatusRunning {
			t.Errorf("module %q status = %s, want running", name, statuses[name])
		}
	}
	if statuses["broken"] != module.StatusFailed {
		t.Errorf("module \"broken\" status = %s, want failed", statuses["broken"])
	}

	if err := mgr.StopAll(context.Background()); err != nil {
		t.Errorf("StopAll: %v", err)
	}
}

// okModule is a trivial in-process module that always starts and stops.
type okModule struct{ name string }

func (m *okModule) Name() string                             { return m.name }
func (m *okModule) Start(context.Context, module.Deps) error { return nil }
func (m *okModule) Stop(context.Context) error               { return nil }
