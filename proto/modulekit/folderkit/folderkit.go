// Package folderkit is the second half of docs/KNOWN_BUGS.md KB-20: watch a
// folder, write into it safely, and do not echo yourself.
//
// `modules/notepadpp` was `modules/obsidian` with different nouns. Measured
// rather than asserted, with comments and nouns normalised away:
// `guard.go` and `payload.go` were **identical** — 148 code lines carried twice
// — and the filesystem half differed only in wording. Every cross-cutting fix
// therefore had to be made twice and drifted: B1's read_request/read_result and
// B3's census were each written out twice within a week of each other.
//
// It lives under `proto/` because that is the one place both Core and a module
// may import (docs/ARCHITECTURE.md, "Why modules are separate processes"), and
// as its own package beside `modulekit` because the two answer different
// questions: `modulekit` is every module's contract with Core, this is one
// *kind* of module's contract with a filesystem.
//
// # What stays in the module
//
// The topics, the module id, the lifecycle, and the fsnotify watch loop. A
// topic name is the module's public contract — "file_changed" and
// "note_changed" are different strings that different rules are written
// against — and folding them in here would mean one module choosing the
// other's vocabulary.
//
// # Nouns
//
// Every error a user reads names the thing they are looking at: a *file* in a
// *watched folder*, or a *note* in a *vault*. Those two words are the entire
// difference, so they are a value (Nouns) rather than a fork of the code.
package folderkit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Nouns is how one folder module names what it holds, so that an error reads
// the way that module's user thinks.
//
//	folderkit.Nouns{Item: "file", Place: "watched folder"}
//	folderkit.Nouns{Item: "note", Place: "vault"}
type Nouns struct {
	// Item is the singular thing inside: "file", "note".
	Item string
	// Place is where it lives: "watched folder", "vault".
	Place string
}

// The kinds of change a folder module reports. They are the filesystem's
// vocabulary, not the editor's: this watches a folder and has no idea what the
// program that owns it is doing, or whether it is even open.
const (
	OpCreated  = "created"
	OpModified = "modified"
	OpDeleted  = "deleted"
	OpRenamed  = "renamed"

	// OpExisting is not a change. It is how something that was *already there*
	// at Start is announced, so a consumer whose behaviour comes out of a file
	// knows about it after a restart without somebody re-saving it.
	// docs/ORDER_OF_WORK.md B3.
	OpExisting = "existing"
)

// MaxHashBytes caps how much of a file is read to fingerprint it, and is also
// the ceiling on putting a file's contents on the bus.
//
// The files these modules watch are kilobytes, but nothing stops something
// large from being dropped into the same folder, and reading a 2 GB file on
// every change to hash it would be worse than not knowing. Above the cap the
// event carries no hash and the self-write guard falls back to its time window.
const MaxHashBytes = 8 << 20

const (
	// newFileMode is the permission a file gets when this creates it. An
	// existing file keeps whatever mode it already had. Windows honours only
	// the write bit, which is the platform being what it is rather than this
	// being careless: the same code has to be correct when the folder is on a
	// share read from elsewhere.
	newFileMode = 0o644
	// newDirMode is the permission a directory gets when a write request names
	// a folder that does not exist yet.
	newDirMode = 0o755
)

// Changed is the JSON payload of a <module>.file_changed / note_changed event.
//
//	{"path": "src/main.c", "op": "modified", "size": 1183, "hash": "9f86d0…"}
//	{"path": "old/scratch.txt", "op": "deleted"}
//
// Path is the one field always present and is what a consumer keys on. The rest
// are additive, mirroring the rule the proto contract states, so fields can be
// added later without breaking an existing consumer.
type Changed struct {
	// Path is the location relative to the folder root, always with forward
	// slashes whatever the host OS — a Windows Core and a Linux Core watching
	// one folder put the same string on the bus.
	Path string `json:"path"`

	// Op is what happened: created, modified, deleted, renamed — or existing,
	// for the boot-time census. A rename is reported against the path the file
	// left; its arrival at the new path is a separate created event, because
	// that is all the OS tells us.
	Op string `json:"op"`

	// Size is the size in bytes. Omitted for a deletion, and for something that
	// could no longer be read when the event was published.
	Size int64 `json:"size,omitempty"`

	// Hash is the SHA-256 of the contents, hex-encoded. It lets a consumer tell
	// a real edit from a save that changed nothing, and it is what the module
	// itself compares against to avoid announcing its own writes. Omitted for a
	// deletion, for an unreadable file, and for one larger than MaxHashBytes.
	Hash string `json:"hash,omitempty"`
}

// WriteRequest is the JSON payload of a <module>.write_request event.
//
//	{"path": "notes/from-telegram.txt", "content": "line one\nline two\n"}
//
// Both fields must be *present*; Content may be the empty string, because
// creating an empty file is a legitimate thing to ask for. Unknown fields are
// ignored, so fields can be added later without breaking an existing publisher.
type WriteRequest struct {
	// Path is where to write, relative to the folder root, forward-slash
	// separated — the same form Changed publishes, so a consumer can feed one
	// straight back. It is validated before anything touches the disk: see
	// CleanRelPath for exactly what is refused and why.
	Path string `json:"path"`

	// Content is the new contents. By default this is a whole-file write, not a
	// patch: whatever is at Path is replaced. With Append set it is added to the
	// end of what is already there instead.
	Content string `json:"content"`

	// Append adds Content to the end of the file rather than replacing it.
	//
	// It exists because the one caller that needs it — the scenario engine
	// writing a capture back into the note that asked for it — does not have the
	// file's contents and must not have to guess them. A whole-file write would
	// mean Core keeping a copy of every note and replaying it, which goes stale
	// the moment somebody edits the file in the editor that is sitting open on
	// it; appending asks the module that owns the folder to read what is
	// actually there, one instant before it writes.
	//
	// Absent is false, so every existing producer keeps replacing.
	Append bool `json:"append,omitempty"`
}

// ReadRequest is the JSON payload of a <module>.read_request event.
//
//	{"path": "notes/handoff.txt"}
//
// Unknown fields are ignored, which is what lets a Changed payload be forwarded
// here unchanged — it carries path plus op, size and hash, and this needs only
// the path. That is deliberate: it makes the announce-then-read chain two plain
// republishes, with nothing in between that has to build a payload.
type ReadRequest struct {
	Path string `json:"path"`
}

// ReadResult is the JSON payload of a <module>.read_result event.
//
//	{"path": "notes/handoff.txt", "content": "hello\n", "event_id": "9f8…"}
//	{"path": "gone.txt", "event_id": "9f8…", "error": "open …: no such file"}
//
// **The field names are WriteRequest's on purpose.** A ReadResult forwarded
// unchanged *is* a valid WriteRequest, so copying from one folder module to
// another is two plain republishes with no payload building anywhere — which is
// what keeps the rule engine free of a template language. scenario-test.sh step
// 9 is the check that notices if either half is renamed. Now that both live in
// one file, renaming one without the other is harder still.
type ReadResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// EventID echoes the id of the read_request this answers, the correlation
	// convention proto/README.md states and workflows.Step expects.
	EventID string `json:"event_id,omitempty"`
	// Error is non-empty when it could not be read; Content is then empty. It is
	// reported rather than swallowed so a consumer can tell "empty file" from
	// "no file", and it is a field rather than a silence because silence is what
	// made the original defect invisible.
	Error string `json:"error,omitempty"`
}

// ErrEmptyPayload reports an event that carried no JSON at all, which is worth
// distinguishing from a well-formed but invalid one.
var ErrEmptyPayload = errors.New("payload is empty")

// MergeOp folds a newly-observed op into the one already pending for the same
// path within the debounce window, so that one save reported by the OS as a
// burst of events becomes one event on the bus.
//
// The rule is "what finally happened to this file": a removal or a rename wins,
// because it is the last word on where the file is; a creation survives the
// writes that follow it, because a file written the instant it appears was
// created, not modified.
func MergeOp(prev, next string) string {
	switch {
	case prev == "":
		return next
	case next == OpDeleted || next == OpRenamed:
		return next
	case prev == OpDeleted || prev == OpRenamed:
		// The path came back inside the same window — a delete-and-rewrite,
		// which is one of the ways an editor saves a file. It is a creation, not
		// a deletion, and reporting the deletion would be actively misleading.
		return OpCreated
	case prev == OpCreated:
		return OpCreated
	default:
		return next
	}
}

// SelfWriteTTL is how long a path this module wrote stays recognisable as its
// own. It only has to outlive the gap between the rename and the change event
// the OS delivers for it — milliseconds — so this is generous by three orders
// of magnitude, and short enough that a real edit made moments later is still
// announced.
const SelfWriteTTL = 5 * time.Second

// WriteGuard is what stops a folder module from announcing its own writes.
//
// Without it the loop is immediate and obvious: a write_request writes a file,
// the watcher sees the file change, the module publishes file_changed, and any
// rule that answers a file_changed with a write_request now runs forever.
//
// It uses both defences the design allows, because each one covers the other's
// gap: a short time window (a change arriving long after our write is not ours)
// and a content fingerprint (a change whose content is not what we wrote is not
// ours, however soon it arrives). The window alone would swallow a user's edit
// that raced our write; the fingerprint alone would need an entry kept forever.
type WriteGuard struct {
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

// NewWriteGuard builds a guard whose entries expire after ttl.
func NewWriteGuard(ttl time.Duration) *WriteGuard {
	return &WriteGuard{ttl: ttl, now: time.Now, recent: map[string]guardEntry{}}
}

// Record notes that this module has just written rel with the given content
// fingerprint. It is called *before* the rename that publishes the content, so
// the entry cannot lose the race against the change event it exists to
// suppress.
func (g *WriteGuard) Record(rel, hash string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.recent[rel] = guardEntry{hash: hash, at: g.now()}
}

// IsOwnWrite reports whether a change just observed at rel is this module's own
// write coming back to it, given the file's current fingerprint.
//
// An empty hash means the file could not be fingerprinted (it is already gone
// again, or it is too large). Inside the window that is treated as ours: the
// alternative is republishing a change we caused, which is the loop this whole
// type exists to prevent.
//
// A fingerprint that does not match drops the entry as well as returning false.
// The file has been changed by someone else since our write, so nothing after
// that is ours either, and keeping the entry would suppress the next change too.
func (g *WriteGuard) IsOwnWrite(rel, hash string) bool {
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
		// filesystem event, and dropping the entry on the first would let the
		// second through.
		return true
	}
	delete(g.recent, rel)
	return false
}

// Sweep drops entries past their TTL. The watch loop calls it on its own tick,
// so the map cannot grow without bound in a process that writes a great many
// files and is never restarted.
func (g *WriteGuard) Sweep() {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := g.now().Add(-g.ttl)
	for rel, entry := range g.recent {
		if entry.at.Before(cutoff) {
			delete(g.recent, rel)
		}
	}
}

// Size reports how many entries are held. For tests and for a health surface
// that wants to say the guard is not leaking.
func (g *WriteGuard) Size() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.recent)
}

// Dir is one folder a module watches: an absolute root, plus every operation
// the module is allowed to perform inside it.
//
// Nothing else in a folder module touches the filesystem, so the containment
// rules are enforced in one place rather than at each call site — and now in
// one place for every folder module rather than one per module.
type Dir struct {
	// root is absolute and cleaned. Symlinks (and Windows junctions) are
	// deliberately not resolved: fsnotify reports the paths it was given, so
	// keeping root exactly as the watcher sees it is what makes relative paths
	// come out right.
	root  string
	nouns Nouns
}

// Root is the absolute path being watched.
func (d *Dir) Root() string { return d.root }

// Open checks a configured path is usable and returns the Dir for it, so a
// misconfiguration is a clear Start failure rather than a module that comes up
// watching nothing.
//
// envName is the variable the path came from, named in every error: "X is not
// set" is useless when the reader cannot tell which X was looked for.
func Open(rawPath, envName string, nouns Nouns) (*Dir, error) {
	if strings.TrimSpace(rawPath) == "" {
		return nil, fmt.Errorf("%s is not set; it must be the path to the %s",
			envName, nouns.Place)
	}
	root, err := filepath.Abs(strings.TrimSpace(rawPath))
	if err != nil {
		return nil, fmt.Errorf("%s %q is not a usable path: %w", envName, rawPath, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("%s %q cannot be opened: %w", envName, root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s %q is not a directory; it must be the %s itself, "+
			"not something inside it", envName, root, nouns.Place)
	}
	return &Dir{root: root, nouns: nouns}, nil
}

// Accessible reports whether the folder is still there and still a folder. It
// is one stat, so HealthCheck can ask it live rather than trusting a flag set
// at Start — a folder on a removable drive or a mapped network drive can go
// away underneath a running module, and that is precisely the case a health
// probe exists to catch.
func (d *Dir) Accessible() bool {
	info, err := os.Stat(d.root)
	return err == nil && info.IsDir()
}

// Rel converts an absolute path — which is what the watcher reports — into the
// folder-relative, forward-slash form the module publishes. It reports false
// for anything not inside the folder, which is also the containment check: a
// path that escapes never reaches an event.
func (d *Dir) Rel(abs string) (string, bool) {
	r, err := filepath.Rel(d.root, abs)
	if err != nil {
		return "", false
	}
	r = filepath.ToSlash(r)
	if r == "." || r == ".." || strings.HasPrefix(r, "../") {
		return "", false
	}
	return r, true
}

// Resolve turns a validated folder-relative path into an absolute one inside
// the folder. CleanRelPath has already refused anything that could escape, and
// this re-checks the result rather than trusting it, because the cost of being
// wrong is writing to a path the user never named.
func (d *Dir) Resolve(rel string) (string, error) {
	clean, err := d.CleanRelPath(rel)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(d.root, filepath.FromSlash(clean))
	if _, ok := d.Rel(abs); !ok {
		return "", fmt.Errorf("path %q resolves outside the %s", rel, d.nouns.Place)
	}
	return abs, nil
}

// CleanRelPath validates one path that arrived in a payload and returns its
// canonical folder-relative form.
//
// Everything here is a refusal, and each one is a way a payload could name
// something the publisher did not mean:
//
//   - an absolute path, a Windows drive letter or a UNC share would leave the
//     folder entirely;
//   - "..", anywhere, would climb out of it;
//   - a backslash is a separator on Windows and an ordinary filename character
//     on Linux, so accepting it would mean one payload naming two different
//     files depending on which Core is running. Payload paths are always
//     forward-slash. Notepad++ is a Windows program where a backslash would
//     read naturally — refusing it anyway is what keeps one spelling on the bus
//     for every module;
//   - a NUL byte truncates a path inside the OS;
//   - a hidden component (".obsidian", ".git", ".trash", and the temp files
//     these modules write) is outside the surface they deal in. It is not
//     watched, so it is not written either — one rule in both directions rather
//     than two half-rules.
func (d *Dir) CleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path is required")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	if strings.Contains(p, `\`) {
		return "", fmt.Errorf("path %q contains a backslash; %s paths are always "+
			"forward-slash separated", p, d.nouns.Place)
	}
	// Checked explicitly rather than via filepath.IsAbs, which does not
	// recognise a drive letter or a UNC share when Core is running on Linux. A
	// path that escapes on the other Core is still a path this one must refuse.
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || hasVolumeName(p) {
		return "", fmt.Errorf("path %q is absolute; it must be relative to the %s",
			p, d.nouns.Place)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes the %s", p, d.nouns.Place)
	}
	if IsHidden(clean) {
		return "", fmt.Errorf("path %q has a hidden component; this module does not "+
			"watch or write hidden entries", p)
	}
	return clean, nil
}

// hasVolumeName reports a Windows drive letter ("C:notes") or a UNC share
// ("//host/share"), on every platform. filepath.VolumeName only recognises them
// when GOOS is windows.
func hasVolumeName(p string) bool {
	if strings.HasPrefix(p, "//") {
		return true
	}
	return len(p) >= 2 && p[1] == ':' &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

// IsHidden reports whether a folder-relative path has any hidden component.
func IsHidden(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// Write writes one file, and is the only place a folder module creates or
// replaces one.
//
// It never writes to the target path directly. The content goes to a temp file
// in the same directory, which is then renamed over the target — one atomic
// operation on both Windows and Linux, so a reader either sees the old contents
// or the new ones and never a half-written file. Same directory because a
// rename across filesystems is not atomic and may not be a rename at all.
//
// tempPrefix must begin with a dot: these modules ignore hidden entries, so the
// temp file never produces an event of its own.
//
// It returns the absolute path written, for the caller's log line.
func (d *Dir) Write(rel, content, tempPrefix, tempSuffix string) (string, error) {
	abs, err := d.Resolve(rel)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(abs), newDirMode); err != nil {
		return "", fmt.Errorf("create the folder for %q: %w", rel, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(abs), tempPrefix+"*"+tempSuffix)
	if err != nil {
		return "", fmt.Errorf("create a temporary file for %q: %w", rel, err)
	}
	tmpName := tmp.Name()
	// Every failure from here removes the temp file: a crash mid-write must not
	// leave scratch files accumulating in a user's folder.
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err = tmp.WriteString(content); err != nil {
		tmp.Close()
		return "", fmt.Errorf("write %q: %w", rel, err)
	}
	// Sync before rename: the rename is atomic with respect to the directory,
	// but that says nothing about the data reaching the disk. Without this a
	// power loss can leave the name in place over empty contents.
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("flush %q: %w", rel, err)
	}
	if err = tmp.Close(); err != nil {
		return "", fmt.Errorf("close the temporary file for %q: %w", rel, err)
	}
	if err = os.Chmod(tmpName, modeFor(abs)); err != nil {
		return "", fmt.Errorf("set permissions on %q: %w", rel, err)
	}
	// On Windows this is MoveFileEx with MOVEFILE_REPLACE_EXISTING, which fails
	// rather than corrupts if another program holds the target open without
	// FILE_SHARE_DELETE. A failed rename leaves the old file exactly as it was,
	// which is the outcome to prefer.
	if err = os.Rename(tmpName, abs); err != nil {
		return "", fmt.Errorf("replace %q: %w", rel, err)
	}
	return abs, nil
}

// ContentFor is what req actually writes: req.Content, or the file's current
// contents with req.Content added when req.Append is set.
//
// It is here and not in each module because both folder modules would otherwise
// carry the same read-modify-write, which is the duplication this package
// exists to stop (docs/KNOWN_BUGS.md KB-20) — and it is the kind worth stopping,
// because the result feeds the self-write guard. The guard is given the hash of
// the content *about to be written*, before the write, so it cannot lose the
// race against the change event; an append that computed its content anywhere
// else would hand the guard a fingerprint for the wrong bytes and the module
// would announce its own write.
//
// **An append to a file that is not there is refused, not turned into a
// create.** Every append has a file it is adding to — the scenario engine's
// capture line goes into the note that was read to compile the scenario — so a
// missing one means it was deleted while Core was running. Creating it would put
// back a file somebody removed, containing only the additions and none of the
// directives that were in it, and nothing would ever notice: the write guard
// suppresses the change, so the stale scenario keeps matching and the resurrected
// file grows for as long as Core runs. Refusing costs a log line per matched
// message, which is how the operator finds out the note is gone.
func (d *Dir) ContentFor(req WriteRequest) (string, error) {
	if !req.Append {
		return req.Content, nil
	}
	existing, err := d.Read(req.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("cannot append to %q: there is no such %s. It was deleted "+
				"while this module was running; creating it would restore a %s you removed, "+
				"holding only what was appended", req.Path, d.nouns.Item, d.nouns.Item)
		}
		return "", fmt.Errorf("append to %q: %w", req.Path, err)
	}
	// Exactly one newline between what was there and what is added, so a note
	// that did not end in one does not get its last line joined to ours.
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	return existing + req.Content, nil
}

// modeFor is the permission a written file ends up with: whatever the existing
// file had, or newFileMode when there is none.
func modeFor(abs string) os.FileMode {
	if info, err := os.Stat(abs); err == nil && info.Mode().IsRegular() {
		return info.Mode().Perm()
	}
	return newFileMode
}

// Read returns the whole contents of one file in the folder.
//
// The size ceiling is MaxHashBytes, the same one Hash uses, and it refuses
// rather than truncates: truncated contents forwarded to another module's
// write_request would be a silent, partial overwrite of the user's data, which
// is the failure mode the read topics exist to remove.
func (d *Dir) Read(rel string) (string, error) {
	abs, err := d.Resolve(rel)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", rel)
	}
	if info.Size() > MaxHashBytes {
		return "", fmt.Errorf("%q is %d bytes, over the %d-byte limit for putting a "+
			"%s's contents on the bus", rel, info.Size(), MaxHashBytes, d.nouns.Item)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Hash fingerprints one file. ok is false when there is nothing to fingerprint
// — it is gone, is a directory, cannot be read, or is larger than MaxHashBytes
// — and the caller then publishes an event without a hash rather than not
// publishing at all.
func (d *Dir) Hash(rel string) (hash string, size int64, ok bool) {
	abs, err := d.Resolve(rel)
	if err != nil {
		return "", 0, false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, false
	}
	if info.Size() > MaxHashBytes {
		return "", info.Size(), false
	}
	file, err := os.Open(abs)
	if err != nil {
		return "", info.Size(), false
	}
	defer file.Close()

	sum := sha256.New()
	if _, err := io.Copy(sum, io.LimitReader(file, MaxHashBytes)); err != nil {
		return "", info.Size(), false
	}
	return hex.EncodeToString(sum.Sum(nil)), info.Size(), true
}

// HashBytes fingerprints content about to be written, so the change event that
// write is about to cause can be recognised as ours. It has to agree with Hash,
// which is why both are here.
func HashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// IsDir reports whether a path is a directory right now. Used to tell a new
// folder (which has to be added to the watch) from a new file (which has to be
// published).
func IsDir(abs string) bool {
	info, err := os.Stat(abs)
	return err == nil && info.IsDir()
}

// WalkExisting lists everything already in the folder at Start, as the events
// that would have announced them had they just appeared.
//
// It exists because a watcher only ever reports *changes*: after a restart,
// nothing in the system knows a file is there until somebody edits it. For a
// consumer that derives its whole behaviour from a file — the scenario engine
// reads its rules out of a note — that means a restarted Core knows nothing
// until every note is saved again. docs/ORDER_OF_WORK.md B3.
//
// The op is OpExisting and deliberately **not** OpCreated. A census is not a
// creation, and calling it one would make every rule written for "a new file
// appeared" fire for the entire folder on every restart — which for the
// folder-to-folder copy rule means rewriting every note on boot.
//
// Errors are skipped rather than returned: one unreadable file must not stop
// the census, for the reason the watch loop steps over its own errors.
func (d *Dir) WalkExisting() []Changed {
	var out []Changed
	_ = filepath.WalkDir(d.root, func(abs string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip it, keep walking
		}
		rel, ok := d.Rel(abs)
		if !ok {
			return nil
		}
		if IsHidden(rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		change := Changed{Path: rel, Op: OpExisting}
		if hash, size, ok := d.Hash(rel); ok {
			change.Hash, change.Size = hash, size
		}
		out = append(out, change)
		return nil
	})
	return out
}
