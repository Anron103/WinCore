package instance

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// deadPID returns a pid that is not running.
//
// It searches rather than hard-coding one, because "a big number is surely
// free" is how a test starts failing on a busy machine a year from now — and
// this particular test failing would say "stale locks are not reclaimed",
// which would send someone looking in entirely the wrong place.
//
// Searching downward from just under the usual pid ceiling finds a free slot
// immediately on an idle machine and still terminates on a busy one.
func deadPID(t *testing.T) int {
	t.Helper()
	for pid := 4_194_303; pid > 4_000_000; pid-- {
		if !processAlive(pid) {
			return pid
		}
	}
	t.Skip("no free pid found to stand in for a dead process; skipping rather than asserting on a wrong one")
	return 0
}

// A lock naming a pid that is alive but belongs to a *different, newer*
// process must be reclaimed, not respected.
//
// This is the case a crash plus a reboot produces: the lock file survives, pids
// restart low, and the pid the dead Core held now belongs to something
// ordinary. Before the (pid, start time) pair was checked, Core refused to
// start — naming a pid that was not NexusCore — and the only way out was
// deleting the lock file, which is the habit this guard must not teach.
//
// The current test process stands in for the recycled pid: it is genuinely
// alive, and it certainly did not start in 2020.
func TestALockNamingARecycledPIDIsReclaimed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recycled.lock")
	if err := writeLockFile(path, Record{
		PID:        os.Getpid(),
		NodeID:     "crashed-core",
		Host:       "somewhere",
		ListenAddr: "127.0.0.1:8080",
		StartedAt:  time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
	}, os.O_TRUNC); err != nil {
		t.Fatal(err)
	}

	lock, err := Acquire(path, Record{NodeID: "new-core"})
	if err != nil {
		t.Fatalf("a lock held by a recycled pid was not reclaimed: %v\n"+
			"Core would refuse to start until somebody deleted the file by hand.", err)
	}
	defer lock.Release()
	if lock.Record().NodeID != "new-core" {
		t.Errorf("the lock was not taken over: %+v", lock.Record())
	}
}

// And the other direction, which matters more: a genuinely live holder must
// still be refused. Being wrong here runs two Cores, which is what this whole
// package exists to prevent.
func TestALockNamingALiveHolderIsStillRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "live.lock")
	// Our own pid, recorded as of now: exactly what a running Core's lock
	// looks like.
	if err := writeLockFile(path, Record{
		PID: os.Getpid(), NodeID: "running-core", StartedAt: time.Now().UTC(),
	}, os.O_TRUNC); err != nil {
		t.Fatal(err)
	}
	if lock, err := Acquire(path, Record{NodeID: "second-core"}); err == nil {
		lock.Release()
		t.Fatal("a second Core took a lock held by a live process")
	}
}

// The pure decision, at its edges. A holder always starts before it writes its
// own lock, so only a clearly *later* start means reuse.
func TestHolderIsStale(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name      string
		recorded  time.Time
		procStart time.Time
		wantStale bool
	}{
		{"process started long after the record", now.Add(-time.Hour), now, true},
		{"process started just before the record", now, now.Add(-time.Second), false},
		{"same instant", now, now, false},
		{"inside the tolerance", now, now.Add(pidReuseTolerance - time.Second), false},
		{"just outside the tolerance", now, now.Add(pidReuseTolerance + time.Second), true},
		{"record predates the field", time.Time{}, now, false},
		{"process time unknown", now.Add(-time.Hour), time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := holderIsStale(tc.recorded, tc.procStart); got != tc.wantStale {
				t.Errorf("holderIsStale = %v, want %v", got, tc.wantStale)
			}
		})
	}
}

// processStartedAt has to actually answer for a live process, or the check
// above is dead code that never fires. This is the platform half.
func TestProcessStartedAtAnswersForThisProcess(t *testing.T) {
	got, ok := processStartedAt(os.Getpid())
	if !ok {
		t.Skip("this platform cannot report a process start time; the pid check stands alone")
	}
	if got.IsZero() || got.After(time.Now()) {
		t.Errorf("processStartedAt = %v, which is not a time this process could have started", got)
	}
	// Sanity: within this machine's uptime rather than in 1970 or next year.
	if time.Since(got) > 365*24*time.Hour {
		t.Errorf("processStartedAt = %v, over a year ago — the clock conversion is wrong", got)
	}
}
