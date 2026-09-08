package module

import (
	"context"
	"sync"
	"testing"
	"time"
)

func statusOf(t *testing.T, m *Manager, name string) Status {
	t.Helper()
	for _, info := range m.List() {
		if info.Name == name {
			return info.Status
		}
	}
	t.Fatalf("%q is not registered", name)
	return ""
}

func waitForStatus(t *testing.T, m *Manager, name string, want Status) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if statusOf(t, m, name) == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%q never reached %q (it is %q)", name, want, statusOf(t, m, name))
}

// Start refuses a module that is already starting; Stop did not, and the two
// have to agree or the window between them is a hole.
//
// Stop guarded only on `started`, which Start sets *before* doing the slow
// work — a gRPC spawn-and-dial, seconds on Windows. So a Stop that arrived
// mid-start ran the module's Stop against a module still coming up, and then
// Start's tail wrote StatusRunning over the result. List() reported running
// while `started` was false, which is the worst pair: StopAll skips it at
// shutdown, and the spawned process outlives Core. KB-7's symptom by a route
// the job object only covers when Core's own process dies.
func TestStopRefusesAModuleThatIsStillStarting(t *testing.T) {
	mgr := NewManager(Deps{})
	mod := &slowStartModule{name: "slow", release: make(chan struct{})}
	if err := mgr.Register(mod); err != nil {
		t.Fatal(err)
	}

	startErr := make(chan error, 1)
	go func() { startErr <- mgr.Start(context.Background(), "slow") }()
	waitForStatus(t, mgr, "slow", StatusStarting)

	if err := mgr.Stop(context.Background(), "slow"); err == nil {
		t.Fatal("Stop accepted a module that was still starting")
	}
	if mod.wasStopped() {
		t.Fatal("the module's own Stop ran while its Start was still in flight")
	}

	close(mod.release)
	if err := <-startErr; err != nil {
		t.Fatalf("Start: %v", err)
	}

	// And once it is up, Stop works normally — the guard is a window, not a
	// wall.
	if got := statusOf(t, mgr, "slow"); got != StatusRunning {
		t.Fatalf("status = %q after a clean start, want %q", got, StatusRunning)
	}
	if err := mgr.Stop(context.Background(), "slow"); err != nil {
		t.Fatalf("Stop after the start finished: %v", err)
	}
	if !mod.wasStopped() {
		t.Fatal("Stop did not reach the module")
	}
}

// The other half. StopAll acts on `started` deliberately — stopping a module
// that is mid-start is the right thing to do at shutdown — so Start's tail has
// to notice that the module was torn down underneath it. Writing StatusRunning
// there leaves `started` false and the status "running", which is the pair that
// makes the next StopAll walk straight past a live process.
func TestAStartThatFinishesAfterStopAllIsNotReportedRunning(t *testing.T) {
	mgr := NewManager(Deps{})
	mod := &slowStartModule{name: "slow", release: make(chan struct{})}
	if err := mgr.Register(mod); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- mgr.Start(context.Background(), "slow") }()
	waitForStatus(t, mgr, "slow", StatusStarting)

	if err := mgr.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll: %v", err)
	}
	close(mod.release)
	<-done

	if got := statusOf(t, mgr, "slow"); got == StatusRunning {
		t.Fatalf("status = %q after StopAll stopped it mid-start; "+
			"a module reported running that StopAll will now skip is a process left behind", got)
	}
}

// StopHealthPolling is deferred on every exit path in main.go, and polling
// starts later — and not at all when HealthInterval < 0. Its doc comment
// promised it was "safe to call when polling was never started"; what it
// actually did was close a channel nothing was reading and then wait out
// healthTimeout + 1s. Every early return paid six seconds, including the "HTTP
// port already taken" exit, where Core looked wedged while reporting a bind
// error.
func TestStopHealthPollingReturnsAtOnceWhenPollingNeverStarted(t *testing.T) {
	mgr := NewManager(Deps{})
	start := time.Now()
	mgr.StopHealthPolling()
	if d := time.Since(start); d > 250*time.Millisecond {
		t.Fatalf("StopHealthPolling took %s with no poll loop running", d)
	}
}

// The select/default-then-close was check-then-act: two callers could both see
// the channel open and both close it, which panics. A panic here takes the
// process out, so this test fails by crashing — which is the honest report.
func TestStopHealthPollingIsSafeFromSeveralGoroutines(t *testing.T) {
	mgr := NewManager(Deps{})
	mgr.StartHealthPolling(context.Background(), 10*time.Millisecond)

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() { defer wg.Done(); mgr.StopHealthPolling() }()
	}
	wg.Wait()
}
