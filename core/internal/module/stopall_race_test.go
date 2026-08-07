package module

import (
	"context"
	"sync"
	"testing"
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
