package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"nexuscore/proto/modulekit"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// settingFolderPath names where the watched folder is configured. It is
// non-secret configuration, so it arrives over the environment at spawn time
// rather than over gRPC — the convention proto/module.proto states — and
// modulekit turns it into NEXUSCORE_<THIS INSTANCE>_FOLDER_PATH, which does not
// collide with Core's own NEXUSCORE_MODULE_<NAME>_COMMAND/_ADDR.
const settingFolderPath = "folder_path"

// settingAnnounceExisting asks this instance to publish a census of what is
// already in the folder at Start: NEXUSCORE_<THIS INSTANCE>_ANNOUNCE_EXISTING.
const settingAnnounceExisting = "announce_existing"

// envFolderPath is the historical name, kept as the fallback so a deployment
// written before instances had their own settings keeps working unchanged. For
// a module running under its own name the two are the same string.
const envFolderPath = "NEXUSCORE_NOTEPADPP_FOLDER_PATH"

const (
	// maxHashBytes caps how much of a file is read to fingerprint it. The files
	// Notepad++ edits are kilobytes, but nothing stops something large from
	// being dropped into the same folder, and reading a 2 GB file on every
	// change to hash it would be worse than not knowing. Above the cap the
	// event carries no hash and the self-write guard falls back to its time
	// window.
	maxHashBytes = 8 << 20

	// tempPrefix and tempSuffix name the scratch file an atomic write goes
	// through. The leading dot is load-bearing: this module ignores hidden
	// entries, so the temp file never produces an event of its own.
	tempPrefix = ".nexuscore-notepadpp-"
	tempSuffix = ".tmp"

	// newFileMode is the permission a file gets when this module creates it.
	// An existing file keeps whatever mode it already had. Windows honours
	// only the write bit of this, which is the platform being what it is
	// rather than the module being careless: the same code has to be correct
	// when the folder is on a share read from elsewhere.
	newFileMode = 0o644
	// newDirMode is the permission a directory gets when a write request names
	// a folder that does not exist yet.
	newDirMode = 0o755
)

// folder is the one folder this module watches: an absolute root, plus every
// operation this module is allowed to perform inside it. Nothing else in the
// module touches the filesystem, so the containment rules below are enforced in
// one place rather than at each call site.
type folder struct {
	// root is absolute and cleaned. Symlinks (and Windows junctions) are
	// deliberately not resolved: fsnotify reports the paths it was given, so
	// keeping root exactly as the watcher sees it is what makes relative paths
	// come out right.
	root string
}

// openFolder reads the configured folder path and checks it is usable, so a
// misconfiguration is a clear Start failure rather than a module that comes up
// watching nothing.
func openFolder(getenv func(string) string) (*folder, error) {
	// Per *instance*, not per binary. Two instances of this template
	// (NEXUSCORE_MODULES=notes-a,notes-b) each read their own
	// NEXUSCORE_<ID>_FOLDER_PATH, falling back to the historical
	// NEXUSCORE_NOTEPADPP_FOLDER_PATH. Before this they both read the constant
	// and watched **the same folder**, so every save was published twice and
	// each instance saw the other's writes as external edits. KB-45 made
	// identity configuration; this is the settings half of the same rule.
	raw, from := modulekit.SettingFrom(getenv, moduleID, defaultModuleID, settingFolderPath)
	if raw == "" {
		return nil, fmt.Errorf("notepadpp: %s is not set; it must be the path to the "+
			"folder of files to watch", from)
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return nil, fmt.Errorf("notepadpp: %s %q is not a usable path: %w", from, raw, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("notepadpp: %s %q cannot be opened: %w", from, root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("notepadpp: %s %q is not a directory; it must be the folder itself, "+
			"not a file inside it", from, root)
	}
	return &folder{root: root}, nil
}

// walkExisting lists every file already in the folder at Start, as the events
// that would have announced them had they just appeared.
//
// It exists because a watcher only ever reports *changes*: after a restart,
// nothing in the system knows a file is there until somebody edits it. For a
// consumer that derives its whole behaviour from a file — the scenario engine
// reads its rules out of a note — that means a restarted Core knows nothing
// until every note is saved again. docs/ORDER_OF_WORK.md B3.
//
// The op is opExisting and deliberately **not** opCreated. A census is not a
// creation, and calling it one would make every rule written for "a new file
// appeared" fire for the entire folder on every restart — which for the
// folder-to-folder copy rule means rewriting every note on boot. A consumer
// that wants both says so with two rules; one that wants neither is unaffected,
// because an unknown op is additive exactly like an unknown field.
//
// Errors are skipped rather than returned: one unreadable file must not stop
// the census, for the reason the watch loop steps over its own errors.
func (f *folder) walkExisting() []fileChanged {
	var out []fileChanged
	_ = filepath.WalkDir(f.root, func(abs string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip it, keep walking
		}
		rel, ok := f.rel(abs)
		if !ok {
			return nil
		}
		if isHidden(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		change := fileChanged{Path: rel, Op: opExisting}
		if hash, size, ok := f.hashFile(rel); ok {
			change.Hash, change.Size = hash, size
		}
		out = append(out, change)
		return nil
	})
	return out
}

// accessible reports whether the watched folder is still there and still a
// folder. It is one stat, so HealthCheck can ask it live rather than trusting a
// flag set at Start — a folder on a removable drive or a mapped network drive
// can go away underneath a running module, and that is precisely the case a
// health probe exists to catch.
func (f *folder) accessible() bool {
	info, err := os.Stat(f.root)
	return err == nil && info.IsDir()
}

// rel converts an absolute path — which is what the watcher reports — into the
// folder-relative, forward-slash form this module publishes. It reports false
// for anything that is not inside the folder, which is also the containment
// check: a path that escapes never reaches an event.
func (f *folder) rel(abs string) (string, bool) {
	r, err := filepath.Rel(f.root, abs)
	if err != nil {
		return "", false
	}
	r = filepath.ToSlash(r)
	if r == "." || r == ".." || strings.HasPrefix(r, "../") {
		return "", false
	}
	return r, true
}

// resolve turns a validated folder-relative path into an absolute one inside
// the watched folder. cleanRelPath has already refused anything that could
// escape, and this re-checks the result rather than trusting it, because the
// cost of being wrong is writing to a path the user never named.
func (f *folder) resolve(rel string) (string, error) {
	clean, err := cleanRelPath(rel)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(f.root, filepath.FromSlash(clean))
	if _, ok := f.rel(abs); !ok {
		return "", fmt.Errorf("path %q resolves outside the watched folder", rel)
	}
	return abs, nil
}

// cleanRelPath validates one path that arrived in a payload and returns its
// canonical folder-relative form.
//
// Everything here is a refusal, and each one is a way a payload could name a
// file the publisher did not mean:
//
//   - an absolute path, a Windows drive letter or a UNC share would leave the
//     watched folder entirely;
//   - "..", anywhere, would climb out of it;
//   - a backslash is a separator on Windows and an ordinary filename character
//     on Linux, so accepting it would mean one payload naming two different
//     files depending on which Core is running. Payload paths are always
//     forward-slash. This module targets Windows, where a backslash would
//     read naturally — refusing it anyway is what keeps one spelling on the
//     bus for every module;
//   - a NUL byte truncates a path inside the OS;
//   - a hidden component (".git", ".vscode", and this module's own temp files)
//     is outside the surface this module deals in. It is not watched, so it is
//     not written either — one rule in both directions rather than two half-
//     rules.
func cleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path is required")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	if strings.Contains(p, `\`) {
		return "", fmt.Errorf("path %q contains a backslash; watched-folder paths are always forward-slash separated", p)
	}
	// Checked explicitly rather than via filepath.IsAbs, which does not
	// recognise a drive letter or a UNC share when Core is running on Linux.
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || hasVolumeName(p) {
		return "", fmt.Errorf("path %q is absolute; it must be relative to the watched folder", p)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes the watched folder", p)
	}
	for _, part := range strings.Split(clean, "/") {
		if strings.HasPrefix(part, ".") {
			return "", fmt.Errorf("path %q has a hidden component; this module does not watch or write hidden entries", p)
		}
	}
	return clean, nil
}

// hasVolumeName reports a Windows drive letter ("C:notes") or a UNC share
// ("//host/share"), on every platform. filepath.VolumeName only recognises
// them when GOOS is windows, and this module's unit tests run on Linux too —
// a path that escapes on one host is still a path the other must refuse.
func hasVolumeName(p string) bool {
	if strings.HasPrefix(p, "//") {
		return true
	}
	return len(p) >= 2 && p[1] == ':' &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

// isHidden reports whether a folder-relative path has any hidden component.
// Hidden entries are machine state rather than files somebody is editing —
// ".git", an editor's own dot-directories, and this module's temp files — and
// a dot-prefixed name is the one rule that catches all of them without this
// module having to know which tools are in use.
func isHidden(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// writeFile writes one file, and is the only place in this module that creates
// or replaces a file.
//
// It never writes to the target path directly. The content goes to a temp file
// in the same directory, which is then renamed over the target — one atomic
// operation on both Windows and Linux, so a reader (Notepad++ may have this
// very file open) sees either the whole old file or the whole new one, never a
// half-written one. A direct write would truncate the file first, and a crash
// in that instant would lose it.
//
// The temp file goes in the same directory rather than the OS temp dir because
// a rename is only atomic within one filesystem — and on Windows, only within
// one volume.
func (f *folder) writeFile(rel, content string) (string, error) {
	abs, err := f.resolve(rel)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, newDirMode); err != nil {
		return "", fmt.Errorf("create folder for %q: %w", rel, err)
	}

	tmp, err := os.CreateTemp(dir, tempPrefix+"*"+tempSuffix)
	if err != nil {
		return "", fmt.Errorf("create temp file for %q: %w", rel, err)
	}
	tmpName := tmp.Name()
	// From here every failure removes the temp file: a failed write must leave
	// the folder exactly as it was, including no litter.
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err = tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write %q: %w", rel, err)
	}
	// Flush to the device before the rename, so a power loss cannot leave the
	// file renamed into place but empty.
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("flush %q: %w", rel, err)
	}
	if err = tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp file for %q: %w", rel, err)
	}
	// A temp file is created 0600. Replacing a file must not silently change
	// its permissions, so it inherits the mode the file already had.
	if err = os.Chmod(tmpName, modeFor(abs)); err != nil {
		return "", fmt.Errorf("set mode on %q: %w", rel, err)
	}
	// On Windows this is MoveFileEx with MOVEFILE_REPLACE_EXISTING, which
	// fails rather than corrupts if another program holds the target open
	// without FILE_SHARE_DELETE. A failed rename leaves the old file exactly
	// as it was, which is the outcome to prefer.
	if err = os.Rename(tmpName, abs); err != nil {
		return "", fmt.Errorf("replace %q: %w", rel, err)
	}
	return abs, nil
}

// readFile returns the whole contents of one file in the watched folder.
//
// The size ceiling is maxHashBytes, the same one hashFile uses, and it refuses
// rather than truncates: a truncated file forwarded to another module's
// write_request would be a silent, partial overwrite of the user's data, which
// is the failure mode this whole change exists to remove. The caller reports
// the error on read_result.
func (f *folder) readFile(rel string) (string, error) {
	abs, err := f.resolve(rel)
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
	if info.Size() > maxHashBytes {
		return "", fmt.Errorf("%q is %d bytes, over the %d-byte limit for putting a file's "+
			"contents on the bus", rel, info.Size(), maxHashBytes)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// modeFor is the permission a written file ends up with: whatever the existing
// file had, or newFileMode when there is no existing file.
func modeFor(abs string) os.FileMode {
	if info, err := os.Stat(abs); err == nil && info.Mode().IsRegular() {
		return info.Mode().Perm()
	}
	return newFileMode
}

// hashFile fingerprints a file in the watched folder. ok is false when there is
// nothing to fingerprint — the file is gone, is a directory, cannot be read, or
// is larger than maxHashBytes — and the caller then publishes an event without
// a hash rather than not publishing at all.
func (f *folder) hashFile(rel string) (hash string, size int64, ok bool) {
	abs, err := f.resolve(rel)
	if err != nil {
		return "", 0, false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, false
	}
	if info.Size() > maxHashBytes {
		return "", info.Size(), false
	}
	file, err := os.Open(abs)
	if err != nil {
		return "", info.Size(), false
	}
	defer file.Close()

	sum := sha256.New()
	if _, err := io.Copy(sum, io.LimitReader(file, maxHashBytes)); err != nil {
		return "", info.Size(), false
	}
	return hex.EncodeToString(sum.Sum(nil)), info.Size(), true
}

// hashBytes fingerprints content this module is about to write, so the change
// event that write is about to cause can be recognised as ours. It has to
// agree with hashFile, which is why both are here.
func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// isDir reports whether a path is a directory right now. Used to tell a new
// folder (which has to be added to the watch) from a new file (which has to be
// published).
func isDir(abs string) bool {
	info, err := os.Stat(abs)
	return err == nil && info.IsDir()
}
