package main

import (
	"sync"
	"time"
)

// selfWriteTTL is how long a path this module wrote stays recognisable as its
// own. It only has to outlive the gap between the rename and the change event
// the OS delivers for it — milliseconds — so this is generous by three orders
// of magnitude, and short enough that a real edit made moments later is still
// announced.
const selfWriteTTL = 5 * time.Second

// writeGuard is what stops this module from announcing its own writes.
//
// Without it the loop is immediate and obvious: a write_request writes a note,
// the watcher sees the file change, the module publishes note_changed, and any
// rule that answers a note_changed with a write_request now runs forever.
//
// It uses both defences the design allows, because each one covers the other's
// gap: a short time window (a change arriving long after our write is not
// ours) and a content fingerprint (a change whose content is not what we wrote
// is not ours, however soon it arrives). The window alone would swallow a
// user's edit that raced our write; the fingerprint alone would need an entry
// kept forever.
type writeGuard struct {
	ttl time.Duration
	// now is a field so tests can move time without sleeping.
	now func() time.Time

	mu     sync.Mutex
	recent map[string]guardEntry
}

type guardEntry struct {
	hash string
	at   time.Time
}

func newWriteGuard(ttl time.Duration) *writeGuard {
	return &writeGuard{ttl: ttl, now: time.Now, recent: map[string]guardEntry{}}
}

// record notes that this module has just written rel with the given content
// fingerprint. It is called *before* the rename that publishes the content, so
// the entry cannot lose the race against the change event it exists to
// suppress.
func (g *writeGuard) record(rel, hash string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.recent[rel] = guardEntry{hash: hash, at: g.now()}
}

// isOwnWrite reports whether a change just observed at rel is this module's own
// write coming back to it, given the file's current fingerprint.
//
// An empty hash means the file could not be fingerprinted (it is already gone
// again, or it is too large). Inside the window that is treated as ours: the
// alternative is republishing a change we caused, which is the loop this whole
// type exists to prevent.
//
// A fingerprint that does not match drops the entry as well as returning
// false. The file has been changed by someone else since our write, so nothing
// after that is ours either, and keeping the entry would suppress the next
// change too.
func (g *writeGuard) isOwnWrite(rel, hash string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.recent[rel]
	if !ok {
		return false
	}
	if g.now().Sub(entry.at) > g.ttl {
		delete(g.recent, rel)
		return false
	}
	if hash == "" || hash == entry.hash {
		// Deliberately kept, not deleted: one write can produce more than one
		// change event, and a second announcement of content we wrote is worth
		// no more than the first. The entry expires on its own.
		return true
	}
	delete(g.recent, rel)
	return false
}

// sweep drops expired entries. Called on the watch loop's tick, so the map
// tracks the writes of the last few seconds rather than of the whole run.
func (g *writeGuard) sweep() {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := g.now().Add(-g.ttl)
	for rel, entry := range g.recent {
		if entry.at.Before(cutoff) {
			delete(g.recent, rel)
		}
	}
}

// size reports how many writes are currently being tracked. Only sweep's tests
// need it.
func (g *writeGuard) size() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.recent)
}
