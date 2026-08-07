package folderkit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// owner.go answers docs/KNOWN_BUGS.md KB-9: two folder watchers pointed at one
// folder.
//
// # What goes wrong without it
//
// `modules/obsidian` and `modules/notepadpp` are the same watcher under two
// names, and each self-write guard is per-process — it suppresses that module's
// own writes and knows nothing about its twin's. Point both at one folder and
// every save produces two events on two topics, each module announces the
// other's writes, and a rule answering one with a write into the other is an
// unbounded loop. The rule engine's chain bound does not catch it: the chain
// *leaves* the engine on every pass, so each change arrives as a fresh depth-0
// event.
//
// # Why a marker in the folder, and not a path comparison
//
// KB-9 proposed a startup check comparing resolved paths, and named two things
// that defeat it: symlinks, bind mounts, case-insensitive filesystems and
// network paths spelled two ways; and two *Cores* on one synced folder, where
// "no per-process check ever sees the other".
//
// Both fall away if the check is not about paths at all. A marker file **in the
// folder** is reached by every spelling of that folder, because it is the same
// directory — there is nothing to normalise. And a synced folder syncs the
// marker, so the Core on the other machine sees it. The medium that made the
// second case impossible for a path check is the medium that makes it work
// here.
//
// It is the shape `core/internal/instance` uses for one Core per configuration
// (KB-46, KB-51): a record naming the holder, a liveness check, and a dead
// holder reclaimed rather than left to be deleted by hand. This cannot import
// that package — a module may not import core/internal — so the shape is
// repeated, deliberately and once, here.
//
// The file name starts with a dot, so the watchers ignore it: claiming a folder
// produces no event of its own.

// ownerFile is the marker's name inside the watched folder.
const ownerFile = ".nexuscore-folder-owner"

// OwnerRecord is what a holder writes about itself. Every field exists to be
// read by a person deciding what to do about it, which is why it is JSON and
// not a pid on a line by itself.
type OwnerRecord struct {
	ModuleID  string    `json:"module_id"`
	Host      string    `json:"host"`
	PID       int       `json:"pid"`
	ClaimedAt time.Time `json:"claimed_at"`
}

// ErrFolderOwned reports that another module is already watching this folder.
type ErrFolderOwned struct {
	Path   string
	Holder OwnerRecord
}

func (e *ErrFolderOwned) Error() string {
	return fmt.Sprintf(
		"the folder %q is already being watched by module %q (pid %d on %s, since %s).\n"+
			"       Two watchers on one folder publish every save twice, each announces the "+
			"other's writes, and a rule joining them is an unbounded loop.\n"+
			"       Point this module at its own folder, or stop that one. If it is gone, "+
			"the claim is at %s and can be removed.",
		e.Path, e.Holder.ModuleID, e.Holder.PID, e.Holder.Host,
		e.Holder.ClaimedAt.Format(time.RFC3339), filepath.Join(e.Path, ownerFile))
}

// Claim takes ownership of the folder for moduleID, or reports who holds it.
//
// A claim held by a *different* module that is still running is refused. One
// held by the same module id is taken over: that is a restart, and the same
// module watching the same folder again is the ordinary case, not a conflict. A
// claim whose process is gone **on this host** — genuinely exited, or with its
// pid since recycled by something ordinary — is reclaimed, for the reason
// instance.Acquire reclaims a dead holder — a module that cannot restart
// unattended after a crash teaches people to delete the marker reflexively, and
// that habit defeats the guard permanently.
//
// A claim from **another host** is refused whatever its pid says, because a pid
// on another machine means nothing here. That is the synced-folder case KB-9
// said no check could reach, and refusing is the right answer: two Cores
// watching one synced folder is the defect, not a deployment.
func (d *Dir) Claim(moduleID string) error {
	path := filepath.Join(d.root, ownerFile)

	if holder, held := liveOwner(path, moduleID); held {
		return &ErrFolderOwned{Path: d.root, Holder: holder}
	}

	host, _ := os.Hostname() // best effort; the pid is the identifying part
	rec := OwnerRecord{
		ModuleID:  moduleID,
		Host:      host,
		PID:       os.Getpid(),
		ClaimedAt: time.Now().UTC(),
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("could not claim %q: %w", d.root, err)
	}
	return nil
}

// Release removes this module's claim, if it is still ours.
//
// The ownership check matters after a reclaim: two processes can each believe
// they held this folder, and the one exiting must not remove the record of the
// one still running.
func (d *Dir) Release(moduleID string) {
	path := filepath.Join(d.root, ownerFile)
	rec, err := readOwner(path)
	if err != nil {
		return // gone, or unreadable: nothing of ours to remove
	}
	if rec.ModuleID != moduleID || rec.PID != os.Getpid() {
		return
	}
	_ = os.Remove(path)
}

// liveOwner reports the current holder if there is one, it is not us, and it is
// still running.
func liveOwner(path, moduleID string) (OwnerRecord, bool) {
	rec, err := readOwner(path)
	if err != nil {
		return OwnerRecord{}, false // absent, unreadable or corrupt: no holder to respect
	}
	if rec.ModuleID == moduleID {
		// Us, restarting. Taking our own claim over is the ordinary case.
		return OwnerRecord{}, false
	}
	host, _ := os.Hostname()
	if rec.Host != "" && rec.Host != host {
		// Another machine. Its pid means nothing here, so the claim stands —
		// this is the synced-folder case, and it is exactly the one worth
		// refusing.
		return rec, true
	}
	if !processAlive(rec.PID) {
		return OwnerRecord{}, false
	}
	if procStart, ok := processStartedAt(rec.PID); ok && holderIsStale(rec.ClaimedAt, procStart) {
		return OwnerRecord{}, false
	}
	return rec, true
}

// pidReuseTolerance is how much later than the claim a process may have started
// and still be believed to be its writer.
//
// It exists because the two timestamps come from different clocks: the claim's
// is Go's wall clock at the moment Claim wrote the marker, and the process's is
// the kernel's, reconstructed on Linux from boot time plus clock ticks. A
// genuine holder always starts *before* it writes its own claim, so any
// positive margin here is slack for that reconstruction rather than for real
// elapsed time.
//
// The asymmetry is deliberate, and it points the other way from
// core/internal/instance's. Being wrong towards "stale" here starts a second
// watcher on one folder, which is the defect this file exists to prevent; being
// wrong towards "held" refuses a module that should have started. So the
// tolerance is generous, and the same 30s instance uses.
const pidReuseTolerance = 30 * time.Second

// holderIsStale reports whether the process currently holding a pid is too
// young to be the one that wrote the claim — which means the pid was recycled
// and the real holder is gone.
//
// Without it, processAlive answers one question: does *a* process with this pid
// exist. The marker survives a crash or a power loss, and pids are not unique
// over time — Linux restarts numbering low after a reboot, Windows reuses
// freely — so the pid a crashed module held very likely belongs to something
// ordinary by the time the machine comes back. The module then refuses to
// start, naming a pid that has nothing to do with NexusCore, and the only way
// out is deleting the marker by hand: the exact habit Claim's own comment says
// must not be taught.
//
// This is docs/KNOWN_BUGS.md KB-51's reasoning applied one layer down, and the
// half that was missing when this file first claimed instance's shape. The
// (pid, start time) pair is what makes the answer sound, and it is not a new
// idea: it is what PostgreSQL's postmaster.pid records, for this reason.
//
// A zero claim time means a marker written before this field was trusted.
// Those are left alone: an old claim is not evidence of reuse, and treating it
// as stale would reclaim a live holder.
func holderIsStale(claimedAt, processStartedAt time.Time) bool {
	if claimedAt.IsZero() || processStartedAt.IsZero() {
		return false
	}
	return processStartedAt.After(claimedAt.Add(pidReuseTolerance))
}

func readOwner(path string) (OwnerRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return OwnerRecord{}, err
	}
	var rec OwnerRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return OwnerRecord{}, err
	}
	if rec.ModuleID == "" {
		return OwnerRecord{}, fmt.Errorf("claim at %s names no module", path)
	}
	return rec, nil
}
