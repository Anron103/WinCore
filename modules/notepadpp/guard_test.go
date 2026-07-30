package main

import (
	"testing"
	"time"
)

// testGuard is a guard whose clock the test moves, so TTL behaviour is checked
// without sleeping.
func testGuard(ttl time.Duration) (*writeGuard, func(time.Duration)) {
	now := time.Now()
	g := newWriteGuard(ttl)
	g.now = func() time.Time { return now }
	return g, func(d time.Duration) { now = now.Add(d) }
}

// The loop this exists to prevent: we write a file, the watcher sees it
// change, and we announce a change we caused ourselves.
func TestGuardSuppressesOurOwnWrite(t *testing.T) {
	g, _ := testGuard(selfWriteTTL)
	hash := hashBytes([]byte("what we wrote"))
	g.record("notes/todo.txt", hash)

	if !g.isOwnWrite("notes/todo.txt", hash) {
		t.Fatal("a change matching what we just wrote was not recognised as ours")
	}
	// A path we never wrote is never ours, however recently anything else was.
	if g.isOwnWrite("other.txt", hash) {
		t.Error("a change to an unrelated path was claimed as ours")
	}
}

// The fingerprint is what keeps the guard from swallowing a real edit: if the
// content is not what we wrote, the change is somebody else's however soon it
// arrives — someone saving from Notepad++, for instance.
func TestGuardPublishesAChangeWithDifferentContent(t *testing.T) {
	g, _ := testGuard(selfWriteTTL)
	g.record("todo.txt", hashBytes([]byte("ours")))

	if g.isOwnWrite("todo.txt", hashBytes([]byte("edited in Notepad++"))) {
		t.Fatal("a change with different content was suppressed")
	}
	// And the entry is gone: everything after someone else's edit is theirs
	// too, so the *next* change must not be suppressed either.
	if g.isOwnWrite("todo.txt", hashBytes([]byte("ours"))) {
		t.Error("the guard entry survived a change it did not match")
	}
}

// The window is what bounds the memory: a change arriving long after our write
// is not ours, whatever it contains.
func TestGuardForgetsAfterTheWindow(t *testing.T) {
	g, advance := testGuard(selfWriteTTL)
	hash := hashBytes([]byte("ours"))
	g.record("todo.txt", hash)

	advance(selfWriteTTL / 2)
	if !g.isOwnWrite("todo.txt", hash) {
		t.Fatal("suppressed nothing while still inside the window")
	}
	advance(selfWriteTTL * 2)
	if g.isOwnWrite("todo.txt", hash) {
		t.Error("a change long after our write was still claimed as ours")
	}
}

// A file that cannot be fingerprinted — already changed again, or too large —
// is treated as ours inside the window. Republishing a change we caused is the
// failure that matters; missing one is not.
func TestGuardTreatsAnUnfingerprintableChangeAsOursInsideTheWindow(t *testing.T) {
	g, advance := testGuard(selfWriteTTL)
	g.record("big.log", hashBytes([]byte("ours")))

	if !g.isOwnWrite("big.log", "") {
		t.Fatal("an unfingerprintable change inside the window was published")
	}
	advance(selfWriteTTL * 2)
	if g.isOwnWrite("big.log", "") {
		t.Error("an unfingerprintable change outside the window was suppressed")
	}
}

// One write can produce more than one change event; a second announcement of
// content we wrote is worth no more than the first.
func TestGuardSuppressesRepeatedEventsForOneWrite(t *testing.T) {
	g, _ := testGuard(selfWriteTTL)
	hash := hashBytes([]byte("ours"))
	g.record("todo.txt", hash)

	for i := 0; i < 3; i++ {
		if !g.isOwnWrite("todo.txt", hash) {
			t.Fatalf("event %d for one write was not suppressed", i+1)
		}
	}
}

// sweep is what keeps the map holding the last few seconds of writes rather
// than every write of the whole run.
func TestGuardSweepDropsExpiredEntries(t *testing.T) {
	g, advance := testGuard(selfWriteTTL)
	g.record("old.txt", "a")
	advance(selfWriteTTL * 2)
	g.record("new.txt", "b")

	g.sweep()
	if got := g.size(); got != 1 {
		t.Fatalf("guard holds %d entries after a sweep, want 1", got)
	}
	if !g.isOwnWrite("new.txt", "b") {
		t.Error("sweep dropped an entry that was still inside its window")
	}
}
