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
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
//
// The claim itself is one syscall — O_CREATE|O_EXCL — and not a read followed
// by a write. Those were two operations with nothing atomic between them, so
// two Cores starting in the same moment both saw "no holder", both wrote, and
// both proceeded; the second write also erased the first PID, so the first
// Core's Release became a no-op and the file outlived both processes.
//
// Which is why reclaiming a stale lock is a *retry* rather than a special case:
// removing the file and creating it again exclusively keeps the guarantee for
// two Cores that both find the same crashed holder. Exactly one of them can win
// the second create; the other reads the winner's record and is refused, which
// is the correct answer.
func Acquire(path string, rec Record) (*Lock, error) {
	rec.PID = os.Getpid()
	rec.StartedAt = time.Now().UTC()
	if rec.Host == "" {
		rec.Host, _ = os.Hostname() // best effort; the PID is the identifying part
	}

	for range 2 {
		err := writeLockFile(path, rec, os.O_EXCL)
		if err == nil {
			return &Lock{path: path, rec: rec}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("instance: could not write the lock at %s: %w", path, err)
		}
		if holder, ok := liveHolder(path); ok {
			return nil, &ErrHeld{Path: path, Holder: holder}
		}
		// No holder to respect: a crash, a power loss, or a file nothing can
		// parse. Reclaim it and claim the path again.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("instance: could not reclaim the stale lock at %s: %w", path, err)
		}
	}
	// The second create found a file too, so somebody else reclaimed it first
	// and holds it now. Report that rather than looping.
	holder, _ := readLockFile(path)
	return nil, &ErrHeld{Path: path, Holder: holder}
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
	if procStart, ok := processStartedAt(rec.PID); ok && holderIsStale(rec.StartedAt, procStart) {
		return Record{}, false
	}
	return rec, true
}

// pidReuseTolerance is how much later than the lock record a process may have
// started and still be believed to be its writer.
//
// It exists because the two timestamps come from different clocks: the record's
// is Go's wall clock at the moment Acquire wrote the file, and the process's is
// the kernel's, reconstructed on Linux from boot time plus clock ticks. A
// genuine holder always starts *before* it writes its own lock, so any positive
// margin here is slack for that reconstruction rather than for real elapsed
// time.
//
// The asymmetry is deliberate. Being wrong towards "stale" starts a second
// Core, which is the failure this whole package exists to prevent; being wrong
// towards "held" refuses a boot that should have been allowed. So the tolerance
// is generous.
const pidReuseTolerance = 30 * time.Second

// holderIsStale reports whether the process currently holding a pid is too
// young to be the one that wrote the lock — which means the pid was recycled
// and the real holder is gone.
//
// # Why this is not paranoia
//
// Without it, `processAlive` answers one question: does *a* process with this
// pid exist. After a crash or a power loss the lock file survives on disk, and
// pids are not unique over time — Linux restarts numbering low after a reboot,
// so the pid a crashed Core held is very likely to belong to something ordinary
// by the time the machine comes back. Core then refuses to start, naming a pid
// that has nothing to do with NexusCore, and the only way out is deleting the
// lock file — the exact habit this guard's design notes say must not be taught.
//
// The (pid, start time) pair is what makes the answer sound, and it is not a
// new idea: it is what PostgreSQL's postmaster.pid records, for this reason.
// A pid can be reused; a pid that has existed continuously since before a given
// instant cannot be a different process.
//
// A zero record time means a lock written before this field existed. Those are
// left alone: an old lock is not evidence of reuse, and treating it as stale
// would reclaim a live holder.
func holderIsStale(recordedAt, processStartedAt time.Time) bool {
	if recordedAt.IsZero() || processStartedAt.IsZero() {
		return false
	}
	return processStartedAt.After(recordedAt.Add(pidReuseTolerance))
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

// writeLockFile writes the record under flag, which is os.O_EXCL for a claim
// and os.O_TRUNC to plant a file regardless.
//
// The write itself is not atomic and does not need to be: unlike the secrets
// file (KB-36) this holds no irreplaceable state, and a torn write is
// indistinguishable from a corrupt one, which Acquire already treats as "no
// holder". What has to be atomic is deciding whether the file may exist at all,
// and that is the flag's job.
func writeLockFile(path string, rec Record, flag int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// DefaultPath is where the lock lives when nothing says otherwise.
//
// It is keyed by node id **and listen address**. Keying on the node id alone
// was wrong: it defaults to the hostname, so two deliberately different Cores
// on one machine — different port, different database, different modules —
// both resolved to one path and the second was refused with "already running
// this configuration", which was not true. A false refusal is the expensive
// direction here, because the fix someone reaches for is deleting the lock
// file, and that habit defeats the guard permanently.
//
// The listen address is the right discriminator because two Cores that share
// one cannot both run anyway — the bind fails. Keying on it makes the lock
// exactly as strict as reality already is, and no stricter.
func DefaultPath(nodeID, listenAddr string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	name := "nexuscore"
	for _, part := range []string{nodeID, listenAddr} {
		if part != "" {
			// ":" and "/" appear in every listen address and in no legal
			// Windows filename.
			name += "-" + strings.NewReplacer(":", "_", "/", "_", `\`, "_").Replace(part)
		}
	}
	return filepath.Join(dir, "nexuscore", name+".lock")
}
