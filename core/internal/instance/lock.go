// Package instance answers one question at boot: is another Core already
// running this configuration?
//
// Nothing used to ask it. Two Cores started from the same configuration would
// both register the same modules, spawn the same binaries and read the same
// credentials, and neither would notice. The result is not an error — it is a
// system that works twice: two Telegram bots sharing one token both answer
// every message, two AI modules both bill for every completion, and two folder
// watchers race each other to write the same file. Nothing in a log says why.
//
// A lock is the cheap half of the answer and covers the cases that actually
// happen: a second copy started by hand, a service manager restarting one that
// had not finished exiting, and — the case that motivated this — a Core that
// was closed to the tray rather than stopped, still holding its modules.
//
// It is deliberately *local*. A file cannot see a second Core on another
// machine sharing one database; that is the registry in store.go's territory,
// and the two exist together because neither covers the other's blind spot.
//
// # Why a PID and not an OS lock
//
// An advisory lock (flock, LockFileEx) releases automatically when the holder
// dies, which sounds strictly better. It is not, for this job: it tells you
// *that* the path is held and nothing about by whom, so the message a refused
// Core prints could not name the process to stop. That message is the entire
// user experience of this feature — someone sees a Core refuse to start and
// needs to know which of the things on their machine to close. A PID plus a
// liveness check gives a worse guarantee and a far better error, and the
// guarantee it gives is enough: the failure mode of a wrongly-reclaimed lock
// is the same as having no lock, which is where this started.
package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Record is what a holder writes about itself. Every field exists to be read
// by a person deciding what to do about it, so it is JSON rather than a PID on
// a line by itself.
type Record struct {
	PID        int       `json:"pid"`
	NodeID     string    `json:"node_id"`
	Host       string    `json:"host"`
	ListenAddr string    `json:"listen_addr"`
	StartedAt  time.Time `json:"started_at"`
}

// ErrHeld reports that another live process holds the lock. It carries the
// holder so a caller can decide what to print rather than parsing a string.
type ErrHeld struct {
	Path   string
	Holder Record
}

func (e *ErrHeld) Error() string {
	held := ""
	if !e.Holder.StartedAt.IsZero() {
		held = fmt.Sprintf(", running since %s", e.Holder.StartedAt.Format(time.RFC3339))
	}
	where := e.Holder.Host
	if e.Holder.ListenAddr != "" {
		where = fmt.Sprintf("%s listening on %s", where, e.Holder.ListenAddr)
	}
	return fmt.Sprintf(
		"another NexusCore is already running this configuration: node %q, pid %d on %s%s.\n"+
			"       Stop it, or run this one with a different NEXUSCORE_NODE_ID and NEXUSCORE_LISTEN_ADDR.\n"+
			"       If that process is gone, the record is at %s and can be removed.",
		e.Holder.NodeID, e.Holder.PID, where, held, e.Path)
}

// asHeld is errors.As for *ErrHeld, kept here so callers and tests agree on
// the shape without repeating the type assertion.
func asHeld(err error, target **ErrHeld) bool { return errors.As(err, target) }

// Lock is a held instance lock. Release it when the process is done.
type Lock struct {
	path     string
	rec      Record
	released bool
}

// Record returns what this lock recorded about its holder.
func (l *Lock) Record() Record { return l.rec }

// Acquire takes the lock at path, or reports who holds it.
//
// A lock whose recorded process is still running is refused. One whose process
// is gone — a crash, a power loss, a kill -9 — is reclaimed, because a Core
// that cannot restart unattended after a crash is a worse outcome than the one
// this guards against, and because a lock that must be deleted by hand teaches
// people to delete lock files reflexively.
//
// A lock file that cannot be parsed is also reclaimed: it names no holder, so
// there is no holder to respect. That covers a half-written file and one
// someone edited.
func Acquire(path string, rec Record) (*Lock, error) {
	if holder, ok := liveHolder(path); ok {
		return nil, &ErrHeld{Path: path, Holder: holder}
	}

	rec.PID = os.Getpid()
	rec.StartedAt = time.Now().UTC()
	if rec.Host == "" {
		rec.Host, _ = os.Hostname() // best effort; the PID is the identifying part
	}
	if err := writeLockFile(path, rec); err != nil {
		return nil, fmt.Errorf("instance: could not write the lock at %s: %w", path, err)
	}
	return &Lock{path: path, rec: rec}, nil
}

// Release removes the lock, if it is still ours.
//
// The ownership check matters after a stale reclaim: two processes can each
// believe they held this path, and the one exiting must not delete the record
// of the one still running. Calling Release twice is not an error — main.go
// defers it and may also call it on an explicit shutdown path.
func (l *Lock) Release() error {
	if l == nil || l.released {
		return nil
	}
	l.released = true

	current, err := readLockFile(l.path)
	if err != nil {
		// Already gone, or unreadable. Either way there is nothing of ours to
		// remove, and failing here would turn a clean shutdown into an error.
		return nil
	}
	if current.PID != l.rec.PID {
		return nil // someone else's now; leave it alone
	}
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("instance: could not remove the lock at %s: %w", l.path, err)
	}
	return nil
}

// liveHolder reports the current holder if there is one and it is running.
func liveHolder(path string) (Record, bool) {
	rec, err := readLockFile(path)
	if err != nil {
		return Record{}, false // absent, unreadable, or corrupt — no holder to respect
	}
	if !processAlive(rec.PID) {
		return Record{}, false
	}
	return rec, true
}

func readLockFile(path string) (Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Record{}, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return Record{}, fmt.Errorf("instance: corrupt lock file %s: %w", path, err)
	}
	return rec, nil
}

// writeLockFile writes the record. It is not atomic and does not need to be:
// unlike the secrets file (KB-36) this holds no irreplaceable state, and a
// torn write is indistinguishable from a corrupt one, which Acquire already
// treats as "no holder".
func writeLockFile(path string, rec Record) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// DefaultPath is where the lock lives when nothing says otherwise: beside the
// other per-installation state, keyed by node id so two deliberately different
// Cores on one machine do not collide.
func DefaultPath(nodeID string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	name := "nexuscore"
	if nodeID != "" {
		name += "-" + nodeID
	}
	return filepath.Join(dir, "nexuscore", name+".lock")
}
