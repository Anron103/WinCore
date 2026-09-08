// Tests for the local instance lock — KB-46.
//
// The lock answers one question at boot: is another Core already running this
// configuration on this machine? Getting the answer wrong is expensive in both
// directions, which is why the cases below come in pairs.
//
//	Wrongly saying "yes"  — a Core that crashed leaves a file behind and the
//	                        next start refuses forever. Unattended recovery
//	                        stops working, which is worse than the problem.
//	Wrongly saying "no"   — two Cores run the same modules. Two Telegram bots
//	                        with one token both answer every message, and two
//	                        AI modules both bill for every completion. Nothing
//	                        errors; it just costs twice and looks haunted.
//
// So a live holder must be refused and a dead one must be reclaimed, and the
// difference has to be decided by something more reliable than the file
// existing.
package instance

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func lockPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "nexuscore.lock")
}

func TestAcquireOnAFreshPathSucceeds(t *testing.T) {
	l, err := Acquire(lockPath(t), Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})
	if err != nil {
		t.Fatalf("Acquire on a fresh path: %v", err)
	}
	defer l.Release()

	if l.Record().PID != os.Getpid() {
		t.Errorf("recorded PID %d, want this process %d", l.Record().PID, os.Getpid())
	}
	if l.Record().StartedAt.IsZero() {
		t.Error("StartedAt is zero; a holder with no start time cannot be reasoned about")
	}
}

func TestAcquireWritesAReadableRecord(t *testing.T) {
	// The file has to be legible to a person debugging at 3am with no tools
	// but `cat`, because that is when it will be read.
	p := lockPath(t)
	l, err := Acquire(p, Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	defer l.Release()

	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read lock file: %v", err)
	}
	for _, want := range []string{"node-a", "127.0.0.1:8080", "pid"} {
		if !strings.Contains(strings.ToLower(string(raw)), strings.ToLower(want)) {
			t.Errorf("lock file does not mention %q; contents:\n%s", want, raw)
		}
	}
}

// TestSecondAcquireIsRefusedWhileTheFirstLives is the whole point.
func TestSecondAcquireIsRefusedWhileTheFirstLives(t *testing.T) {
	p := lockPath(t)
	first, err := Acquire(p, Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	defer first.Release()

	_, err = Acquire(p, Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})
	if err == nil {
		t.Fatal("a second Acquire succeeded while the first was held; " +
			"two Cores would run the same modules with the same credentials")
	}

	var held *ErrHeld
	if !errors.As(err, &held) {
		t.Fatalf("error is %T, want *ErrHeld so the caller can report the holder", err)
	}
	if held.Holder.PID != os.Getpid() {
		t.Errorf("reported holder PID %d, want %d", held.Holder.PID, os.Getpid())
	}
	// The message is the whole user experience of this feature: it is printed
	// by a process that is about to exit, to someone who does not yet know why.
	msg := err.Error()
	for _, want := range []string{"node-a", "already"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not mention %q", msg, want)
		}
	}
	if !strings.Contains(msg, "pid") && !strings.Contains(msg, "PID") {
		t.Errorf("message %q does not name the PID holding the lock", msg)
	}
}

// TestStaleLockFromADeadProcessIsReclaimed is the other half. Without it, a
// machine that lost power never starts again without manual cleanup — and the
// person doing that cleanup learns to delete lock files reflexively, which
// destroys the protection the live case provides.
func TestStaleLockFromADeadProcessIsReclaimed(t *testing.T) {
	p := lockPath(t)
	// A PID that cannot be running: written by a process that is long gone.
	writeRecord(t, p, Record{PID: deadPID(t), NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})

	l, err := Acquire(p, Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})
	if err != nil {
		t.Fatalf("Acquire over a stale lock was refused: %v\n"+
			"A crashed Core must not block the next start, or unattended recovery stops working", err)
	}
	defer l.Release()

	if l.Record().PID != os.Getpid() {
		t.Errorf("after reclaiming, PID is %d, want %d", l.Record().PID, os.Getpid())
	}
}

// TestCorruptLockIsReclaimedNotFatal — a half-written or hand-edited file must
// not be permanently fatal. It cannot name a holder, so there is no holder to
// respect.
func TestCorruptLockIsReclaimedNotFatal(t *testing.T) {
	p := lockPath(t)
	if err := os.WriteFile(p, []byte("{not json at all"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	l, err := Acquire(p, Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"})
	if err != nil {
		t.Fatalf("a corrupt lock file was treated as a live holder: %v", err)
	}
	defer l.Release()
}

func TestReleaseRemovesTheFile(t *testing.T) {
	p := lockPath(t)
	l, err := Acquire(p, Record{NodeID: "node-a"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("the lock file outlived Release; the next start would see a stale holder")
	}
}

func TestReleaseIsIdempotent(t *testing.T) {
	// main.go defers Release and may also call it on a shutdown path.
	l, err := Acquire(lockPath(t), Record{NodeID: "node-a"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("first Release: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Errorf("second Release: %v — a doubled Release must not be an error", err)
	}
}

// TestReleaseDoesNotRemoveSomeoneElsesLock. After a stale reclaim there can be
// two Cores that both believe they held this path; the loser must not delete
// the winner's file on its way out.
func TestReleaseDoesNotRemoveSomeoneElsesLock(t *testing.T) {
	p := lockPath(t)
	mine, err := Acquire(p, Record{NodeID: "node-a"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	// Someone else takes the path over.
	writeRecord(t, p, Record{PID: deadPID(t), NodeID: "node-b"})

	if err := mine.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("the other holder's lock file was deleted by our Release: %v", err)
	}
	if !strings.Contains(string(raw), "node-b") {
		t.Errorf("lock file no longer holds the other node's record: %s", raw)
	}
}

func TestDifferentPathsDoNotCollide(t *testing.T) {
	// Two Cores on one machine with different configurations are legitimate —
	// different ports, different databases. Only the same identity collides.
	dir := t.TempDir()
	a, err := Acquire(filepath.Join(dir, "a.lock"), Record{NodeID: "a"})
	if err != nil {
		t.Fatalf("Acquire a: %v", err)
	}
	defer a.Release()
	b, err := Acquire(filepath.Join(dir, "b.lock"), Record{NodeID: "b"})
	if err != nil {
		t.Fatalf("Acquire b was refused; two differently-configured Cores must coexist: %v", err)
	}
	defer b.Release()
}

func TestAcquireCreatesTheDirectory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nested", "deeper", "nexuscore.lock")
	l, err := Acquire(p, Record{NodeID: "node-a"})
	if err != nil {
		t.Fatalf("Acquire into a missing directory: %v", err)
	}
	defer l.Release()
}

// TestProcessAliveOnSelf pins the liveness check on the one process we can be
// certain about. Everything else in this file depends on it being right.
func TestProcessAliveOnSelf(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Error("processAlive says this process is not running")
	}
	if processAlive(deadPID(t)) {
		t.Error("processAlive claims a non-existent PID is running; " +
			"every stale lock would then be treated as live and Core would never restart")
	}
	if processAlive(0) {
		t.Error("processAlive(0) must be false; 0 is not a real PID and appears in zeroed records")
	}
	if processAlive(-1) {
		t.Error("processAlive(-1) must be false")
	}
}

// ------------------------------------------------------------------ helpers

func writeRecord(t *testing.T, path string, r Record) {
	t.Helper()
	if err := writeLockFile(path, r, os.O_TRUNC); err != nil {
		t.Fatalf("seed lock file: %v", err)
	}
}

// TestDefaultPathSeparatesCoresOnOneMachine is the regression check for the
// false refusal. The node id defaults to the hostname, so keying the lock on it
// alone made two deliberately different Cores — different port, different
// database — collide and refuse each other with "already running this
// configuration", which was not true.
func TestDefaultPathSeparatesCoresOnOneMachine(t *testing.T) {
	same := DefaultPath("host", "127.0.0.1:8080")
	other := DefaultPath("host", "127.0.0.1:9090")
	if same == other {
		t.Fatalf("two Cores on different ports share the lock path %q; "+
			"the second would be refused although nothing is shared", same)
	}
	if DefaultPath("host", "127.0.0.1:8080") != same {
		t.Error("DefaultPath is not deterministic")
	}
	// The address must not leak characters no filesystem accepts.
	for _, bad := range []string{":", "/", `\`} {
		if strings.Contains(filepath.Base(same), bad) {
			t.Errorf("lock filename %q contains %q", filepath.Base(same), bad)
		}
	}
}

// TestOnlyOneOfManyConcurrentAcquiresWins is the guarantee the eight sequential
// tests above could not see.
//
// Acquire read the holder and then wrote the file, with nothing atomic in
// between. Two Cores started in the same moment — a service manager restarting
// while a tray copy is up, Restart=always racing, two `docker compose up` —
// both saw "no holder", both wrote, and both proceeded. That is the
// double-Telegram-bot outcome the package comment exists to prevent, and the
// second write also erased the first PID, so the first Core's Release became a
// no-op and the lock file outlived both processes.
//
// Rounds, because a race that is lost is invisible: one round can happen to
// serialise.
func TestOnlyOneOfManyConcurrentAcquiresWins(t *testing.T) {
	const rounds, racers = 8, 16

	for round := range rounds {
		p := lockPath(t)
		var start, done sync.WaitGroup
		start.Add(1)
		won := make(chan *Lock, racers)
		for range racers {
			done.Add(1)
			go func() {
				defer done.Done()
				start.Wait()
				if l, err := Acquire(p, Record{NodeID: "node-a", ListenAddr: "127.0.0.1:8080"}); err == nil {
					won <- l
				}
			}()
		}
		start.Done()
		done.Wait()
		close(won)

		n := 0
		for l := range won {
			n++
			l.Release()
		}
		if n != 1 {
			t.Fatalf("round %d: %d of %d concurrent Acquires succeeded, want exactly 1", round, n, racers)
		}
	}
}
