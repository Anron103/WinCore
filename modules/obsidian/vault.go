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

// settingVaultPath names where the vault folder is configured. It is non-secret
// configuration, so it arrives over the environment at spawn time rather than
// over gRPC — the convention proto/module.proto states — and modulekit turns it
// into NEXUSCORE_<THIS INSTANCE>_VAULT_PATH, which does not collide with Core's
// own NEXUSCORE_MODULE_<NAME>_COMMAND/_ADDR.
const settingVaultPath = "vault_path"

// settingAnnounceExisting asks this instance to publish a census of what is
// already in the vault at Start: NEXUSCORE_<THIS INSTANCE>_ANNOUNCE_EXISTING.
const settingAnnounceExisting = "announce_existing"

// envVaultPath is the historical name, kept as the fallback so a deployment
// written before instances had their own settings keeps working unchanged. For
// a module running under its own name the two are the same string.
const envVaultPath = "NEXUSCORE_OBSIDIAN_VAULT_PATH"

const (
	// maxHashBytes caps how much of a file is read to fingerprint it. A note is
	// kilobytes; a vault also holds attachments, and reading a 2 GB video on
	// every change to hash it would be worse than not knowing. Above the cap
	// the event carries no hash and the self-write guard falls back to its time
	// window.
	maxHashBytes = 8 << 20

	// tempPrefix and tempSuffix name the scratch file an atomic write goes
	// through. The leading dot is load-bearing twice over: this module ignores
	// hidden entries, so the temp file never produces an event of its own, and
	// Obsidian ignores dot-files, so a crash mid-write leaves something the
	// vault does not show as a note.
	tempPrefix = ".nexuscore-obsidian-"
	tempSuffix = ".tmp"

	// newNoteMode is the permission a note gets when this module creates it.
	// An existing note keeps whatever mode it already had.
	newNoteMode = 0o644
	// newDirMode is the permission a directory gets when a write request names
	// a folder that does not exist yet.
	newDirMode = 0o755
)

// vault is one Obsidian vault folder: an absolute root, plus every operation
// this module is allowed to perform inside it. Nothing else in the module
// touches the filesystem, so the containment rules below are enforced in one
// place rather than at each call site.
type vault struct {
	// root is absolute and cleaned. Symlinks are deliberately not resolved:
	// fsnotify reports the paths it was given, so keeping root exactly as the
	// watcher sees it is what makes relative paths come out right.
	root string
}

// openVault reads the configured vault path and checks it is usable, so a
// misconfiguration is a clear Start failure rather than a module that comes up
// watching nothing.
func openVault(getenv func(string) string) (*vault, error) {
	// Per *instance*, not per binary — see modules/notepadpp/folder.go for the
	// defect this fixes: two instances of one template used to read one
	// constant and watch the same folder.
	raw, from := modulekit.SettingFrom(getenv, moduleID, defaultModuleID, settingVaultPath)
	if raw == "" {
		return nil, fmt.Errorf("obsidian: %s is not set; it must be the path to the "+
			"Obsidian vault folder to watch", from)
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return nil, fmt.Errorf("obsidian: %s %q is not a usable path: %w", from, raw, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("obsidian: %s %q cannot be opened: %w", from, root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("obsidian: %s %q is not a directory; it must be the vault folder itself", from, root)
	}
	return &vault{root: root}, nil
}

// walkExisting lists every note already in the vault at Start, as the events
// that would have announced them had they just appeared.
//
// See modules/notepadpp/folder.go for the whole argument: a watcher reports
// only changes, so after a restart nothing knows a note is there until somebody
// edits it, and the scenario engine's rules live in a note. The op is
// opExisting and not opCreated because a census is not a creation — treating it
// as one would rewrite every note in the vault on every boot.
func (v *vault) walkExisting() []noteChanged {
	var out []noteChanged
	_ = filepath.WalkDir(v.root, func(abs string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip it, keep walking
		}
		rel, ok := v.rel(abs)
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
		change := noteChanged{Path: rel, Op: opExisting}
		if hash, size, ok := v.hashFile(rel); ok {
			change.Hash, change.Size = hash, size
		}
		out = append(out, change)
		return nil
	})
	return out
}

// accessible reports whether the vault folder is still there and still a
// folder. It is one stat, so HealthCheck can ask it live rather than trusting a
// flag set at Start — a vault on a removable drive or a network share can go
// away underneath a running module, and that is precisely the case a health
// probe exists to catch.
func (v *vault) accessible() bool {
	info, err := os.Stat(v.root)
	return err == nil && info.IsDir()
}

// rel converts an absolute path — which is what the watcher reports — into the
// vault-relative, forward-slash form this module publishes. It reports false
// for anything that is not inside the vault, which is also the containment
// check: a path that escapes never reaches an event.
func (v *vault) rel(abs string) (string, bool) {
	r, err := filepath.Rel(v.root, abs)
	if err != nil {
		return "", false
	}
	r = filepath.ToSlash(r)
	if r == "." || r == ".." || strings.HasPrefix(r, "../") {
		return "", false
	}
	return r, true
}

// resolve turns a validated vault-relative path into an absolute one inside
// the vault. cleanRelPath has already refused anything that could escape, and
// this re-checks the result rather than trusting it, because the cost of being
// wrong is writing to a path the user never named.
func (v *vault) resolve(rel string) (string, error) {
	clean, err := cleanRelPath(rel)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(v.root, filepath.FromSlash(clean))
	if _, ok := v.rel(abs); !ok {
		return "", fmt.Errorf("path %q resolves outside the vault", rel)
	}
	return abs, nil
}

// cleanRelPath validates one path that arrived in a payload and returns its
// canonical vault-relative form.
//
// Everything here is a refusal, and each one is a way a payload could name a
// file the publisher did not mean:
//
//   - an absolute path, a Windows drive letter or a UNC share would leave the
//     vault entirely;
//   - "..", anywhere, would climb out of it;
//   - a backslash is a separator on Windows and an ordinary filename character
//     on Linux, so accepting it would mean one payload naming two different
//     files depending on which Core is running. Payload paths are always
//     forward-slash;
//   - a NUL byte truncates a path inside the OS;
//   - a hidden component (".obsidian", ".git", ".trash") is outside the
//     surface this module deals in. It is not watched, so it is not written
//     either — one rule in both directions rather than two half-rules.
func cleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path is required")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	if strings.Contains(p, `\`) {
		return "", fmt.Errorf("path %q contains a backslash; vault paths are always forward-slash separated", p)
	}
	// Checked explicitly rather than via filepath.IsAbs, which does not
	// recognise a drive letter or a UNC share when Core is running on Linux.
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || hasVolumeName(p) {
		return "", fmt.Errorf("path %q is absolute; it must be relative to the vault root", p)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes the vault", p)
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
// them when GOOS is windows, and a path that escapes on the other Core is
// still a path this one must refuse.
func hasVolumeName(p string) bool {
	if strings.HasPrefix(p, "//") {
		return true
	}
	return len(p) >= 2 && p[1] == ':' &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

// isHidden reports whether a vault-relative path has any hidden component.
// Hidden entries are Obsidian's own ".obsidian" configuration and ".trash",
// plus ".git" and this module's own temp files — machine state, not notes, and
// Obsidian rewrites its workspace file constantly, so watching it would put a
// stream of noise on the bus.
func isHidden(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// writeNote writes one note, and is the only place in this module that creates
// or replaces a file.
//
// It never writes to the target path directly. The content goes to a temp file
// in the same directory, which is then renamed over the target — one atomic
// operation on both Linux and Windows, so a reader (Obsidian has the vault
// open, and may have this very file open) sees either the whole old note or
// the whole new one, never a half-written file. A direct write would truncate
// the note first, and a crash in that instant would lose it.
//
// The temp file goes in the same directory rather than the OS temp dir because
// a rename is only atomic within one filesystem.
func (v *vault) writeNote(rel, content string) (string, error) {
	abs, err := v.resolve(rel)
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
	// the vault exactly as it was, including no litter.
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
	// note renamed into place but empty.
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("flush %q: %w", rel, err)
	}
	if err = tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp file for %q: %w", rel, err)
	}
	// A temp file is created 0600. Replacing a note must not silently change
	// its permissions, so it inherits the mode the note already had.
	if err = os.Chmod(tmpName, modeFor(abs)); err != nil {
		return "", fmt.Errorf("set mode on %q: %w", rel, err)
	}
	if err = os.Rename(tmpName, abs); err != nil {
		return "", fmt.Errorf("replace %q: %w", rel, err)
	}
	return abs, nil
}

// readNote returns the whole contents of one note in the vault.
//
// The size ceiling is maxHashBytes, the same one hashFile uses, and it refuses
// rather than truncates: a truncated note forwarded to another module's
// write_request would be a silent, partial overwrite of the user's data, which
// is the failure mode this whole change exists to remove. The caller reports
// the error on read_result.
func (v *vault) readNote(rel string) (string, error) {
	abs, err := v.resolve(rel)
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
		return "", fmt.Errorf("%q is %d bytes, over the %d-byte limit for putting a note's "+
			"contents on the bus", rel, info.Size(), maxHashBytes)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// modeFor is the permission a written note ends up with: whatever the existing
// note had, or newNoteMode when there is no existing note.
func modeFor(abs string) os.FileMode {
	if info, err := os.Stat(abs); err == nil && info.Mode().IsRegular() {
		return info.Mode().Perm()
	}
	return newNoteMode
}

// hashFile fingerprints a note in the vault. ok is false when there is nothing
// to fingerprint — the file is gone, is a directory, cannot be read, or is
// larger than maxHashBytes — and the caller then publishes an event without a
// hash rather than not publishing at all.
func (v *vault) hashFile(rel string) (hash string, size int64, ok bool) {
	abs, err := v.resolve(rel)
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
	f, err := os.Open(abs)
	if err != nil {
		return "", info.Size(), false
	}
	defer f.Close()

	sum := sha256.New()
	if _, err := io.Copy(sum, io.LimitReader(f, maxHashBytes)); err != nil {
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
// folder (which has to be added to the watch) from a new note (which has to be
// published).
func isDir(abs string) bool {
	info, err := os.Stat(abs)
	return err == nil && info.IsDir()
}
