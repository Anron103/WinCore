package module

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The first test in this package. docs/ORDER_OF_WORK.md's open observations
// recorded that `core/internal/module` — the process supervisor for every
// module in the scenario — had none at all, which is why the race below
// survived: `go test -race ./...` runs green on a package nothing exercises.
//
// # What is being caught
//
// StopAll used to read `e.started` *after* releasing m.mu, while Start writes
// it under m.mu. The interesting outcome is not a torn bool — it is a **skipped
// stop**. StopAll reads a stale `false` for a module whose Start has just
// finished, walks past it, and Core exits leaving that module's process
// running: KB-7's symptom by a route KB-7's job object cannot cover, because
// the job is only closed when Core exits and this is Core deciding not to stop
// something on the way there.
//
// Stop already copied the flag inside the lock. The fix was to make StopAll do
// what its neighbour does.

// slowStartModule blocks in Start until released, which is what widens the
// window Start leaves open: status claimed, m.mu dropped, real work in flight.
type slowStartModule struct {
	name    string
	release chan struct{}

	mu      sync.Mutex
	stopped bool
}

func (m *slowStartModule) Name() string { return m.name }

func (m *slowStartModule) Start(ctx context.Context, _ Deps) error {
	select {
	case <-m.release:
	case <-ctx.Done():
	}
	return nil
}

func (m *slowStartModule) Stop(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
	return nil
}

func (m *slowStartModule) wasStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

// Run with -race.
//
// # Why this hammers instead of orchestrating one interleaving
//
// The obvious version — start a slow module, sleep, then call StopAll — does
// **not** catch it, and that is worth knowing rather than rediscovering. The
// sleep lets Start finish its locked section first, so StopAll's later RLock
// establishes a happens-before edge and the detector correctly reports no race
// even against the unsynchronised read. Verified by writing that test, putting
// the defect back, and watching it pass.
//
// The window that is actually racy is narrow: StopAll must release m.mu, then
// Start must acquire it and write `started`, then StopAll must read `started`.
// Nothing makes that ordering happen on demand, so the check hits it by volume
// — several modules, many rounds, both operations running at once.
func TestStopAllDoesNotRaceWithStart(t *testing.T) {
	mgr := NewManager(Deps{})
	const modules, rounds = 6, 300

	for i := range [modules]struct{}{} {
		m := &slowStartModule{name: "mod" + string(rune('a'+i)), release: make(chan struct{})}
		close(m.release) // Start returns at once: the point is throughput, not delay
		if err := mgr.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	names := make([]string, 0, modules)
	for _, info := range mgr.List() {
		names = append(names, info.Name)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			for _, n := range names {
				_ = mgr.Start(context.Background(), n) // ErrAlreadyRunning is fine
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			_ = mgr.StopAll(context.Background())
		}
	}()
	wg.Wait()
}

// Two concurrent Starts must not both reach the module.
//
// Start's comment has always said it "claims the start before releasing the
// lock, so two concurrent Starts cannot both get past the guard" — but the
// claim it wrote was StatusRegistered, which is the status every module begins
// life in, and the guard refuses only running and unhealthy. So the claim
// claimed nothing: both callers passed, both spawned a process, and each
// overwrote the other's references. That is KB-4's failure mode, which the file
// itself records as having no recovery short of restarting Core, and it is
// reachable from two POST /api/v1/modules/{name}/start requests.
//
// StatusStarting is a claim the guard refuses, which is what makes the comment
// true. Verified by putting StatusRegistered back and watching starts == 2.
func TestTwoConcurrentStartsOnlyOneWins(t *testing.T) {
	mgr := NewManager(Deps{})
	mod := &countingModule{release: make(chan struct{})}
	if err := mgr.Register(mod); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = mgr.Start(context.Background(), mod.Name())
		}(i)
	}
	// Both goroutines are now inside or about to enter Start. Releasing only
	// after a beat means the loser meets the claim rather than a finished start.
	time.Sleep(50 * time.Millisecond)
	close(mod.release)
	wg.Wait()

	if n := mod.starts.Load(); n != 1 {
		t.Errorf("the module was started %d times, want 1; each start spawns a process "+
			"and overwrites the other's references (KB-4)", n)
	}
	refused := 0
	for _, err := range errs {
		if errors.Is(err, ErrAlreadyRunning) {
			refused++
		}
	}
	if refused != 1 {
		t.Errorf("%d of 2 Starts were refused with ErrAlreadyRunning, want 1: %v", refused, errs)
	}
}

// countingModule records how many times Start actually reached the module,
// which is the number the guard is supposed to hold at one.
type countingModule struct {
	release chan struct{}
	starts  atomic.Int32
}

func (m *countingModule) Name() string { return "counted" }

func (m *countingModule) Start(ctx context.Context, _ Deps) error {
	m.starts.Add(1)
	select {
	case <-m.release:
	case <-ctx.Done():
	}
	return nil
}

func (m *countingModule) Stop(context.Context) error { return nil }

// And the consequence, stated as its own check: a module that was started must
// be stopped. This is the assertion that fails if the flag is ever read from a
// stale copy again, whether or not the race detector is switched on.
func TestStopAllStopsAModuleThatWasStarted(t *testing.T) {
	mgr := NewManager(Deps{})
	mod := &slowStartModule{name: "started", release: make(chan struct{})}
	if err := mgr.Register(mod); err != nil {
		t.Fatal(err)
	}
	close(mod.release) // Start returns immediately

	if err := mgr.Start(context.Background(), mod.name); err != nil {
		t.Fatal(err)
	}
	if err := mgr.StopAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !mod.wasStopped() {
		t.Error("StopAll walked past a started module; its process would outlive Core")
	}
}
