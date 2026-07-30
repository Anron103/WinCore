package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testVault is a throwaway vault folder for one test.
func testVault(t *testing.T) *vault {
	t.Helper()
	root := t.TempDir()
	v, err := openVault(envMap(map[string]string{envVaultPath: root}))
	if err != nil {
		t.Fatalf("openVault: %v", err)
	}
	return v
}

// envMap turns a map into the getenv function the module reads configuration
// through, so a test never mutates the process environment.
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// A misconfigured module must fail before it costs anyone anything, with an
// error that names what is wrong — the operator reads that error and nothing
// else.
func TestOpenVaultRejectsBadConfiguration(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "not-a-folder.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path, want string
	}{
		{"unset", "", envVaultPath},
		{"blank", "   ", envVaultPath},
		{"missing folder", filepath.Join(dir, "nope"), "cannot be opened"},
		{"a file, not a folder", file, "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := openVault(envMap(map[string]string{envVaultPath: tc.path}))
			if err == nil {
				t.Fatal("openVault accepted it")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

// The vault path is stored absolute, so relative paths published on the bus do
// not depend on the module's working directory.
func TestOpenVaultMakesTheRootAbsolute(t *testing.T) {
	v := testVault(t)
	if !filepath.IsAbs(v.root) {
		t.Errorf("root = %q, want an absolute path", v.root)
	}
	if !v.accessible() {
		t.Error("a freshly opened vault reports inaccessible")
	}
}

// accessible is what HealthCheck asks, live: a vault on a removable drive or a
// network share can go away underneath a running module.
func TestAccessibleFollowsTheFolder(t *testing.T) {
	root := t.TempDir()
	v := &vault{root: root}
	if !v.accessible() {
		t.Fatal("accessible = false for an existing folder")
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if v.accessible() {
		t.Error("accessible = true after the vault folder was removed")
	}
}

// rel is the containment check on the way out: a path the watcher reports that
// is not inside the vault never reaches an event.
func TestRelRejectsAnythingOutsideTheVault(t *testing.T) {
	v := testVault(t)
	if got, ok := v.rel(filepath.Join(v.root, "notes", "a.md")); !ok || got != "notes/a.md" {
		t.Errorf("rel(inside) = %q, %v; want notes/a.md, true", got, ok)
	}
	// Always forward slashes, whichever OS the watcher reported.
	if got, _ := v.rel(filepath.Join(v.root, "a", "b", "c.md")); strings.Contains(got, `\`) {
		t.Errorf("rel = %q, want forward slashes on every platform", got)
	}
	if _, ok := v.rel(filepath.Dir(v.root)); ok {
		t.Error("rel accepted the vault's parent")
	}
	if _, ok := v.rel(v.root); ok {
		t.Error("rel accepted the vault root itself; it is not a note")
	}
}

// A write goes through a temp file and a rename, never straight at the target,
// so a reader with the note open sees the whole old file or the whole new one.
func TestWriteNoteIsAtomicAndLeavesNoLitter(t *testing.T) {
	v := testVault(t)

	abs, err := v.writeNote("inbox/first.md", "# hello\n")
	if err != nil {
		t.Fatalf("writeNote: %v", err)
	}
	if got := readFile(t, abs); got != "# hello\n" {
		t.Errorf("contents = %q", got)
	}
	// A folder named by the request but not present yet is created — creating
	// is allowed, deleting never is.
	if !isDir(filepath.Join(v.root, "inbox")) {
		t.Error("the missing parent folder was not created")
	}

	// Replacing an existing note keeps its path and replaces its contents
	// wholesale.
	if _, err := v.writeNote("inbox/first.md", "# replaced\n"); err != nil {
		t.Fatalf("second writeNote: %v", err)
	}
	if got := readFile(t, abs); got != "# replaced\n" {
		t.Errorf("contents after replace = %q", got)
	}

	// And nothing is left behind: a temp file that survived would show up in
	// the vault, and would be synced to every other device.
	assertNoTempFiles(t, v.root)
}

// Replacing a note must not quietly change its permissions — the temp file a
// write goes through is created 0600, and inheriting that would lock other
// users out of a shared vault.
func TestWriteNotePreservesAnExistingNotesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	v := testVault(t)
	abs := filepath.Join(v.root, "shared.md")
	if err := os.WriteFile(abs, []byte("old"), 0o664); err != nil {
		t.Fatal(err)
	}
	// Explicitly, because the process umask would otherwise decide what the
	// "existing" mode is and there would be nothing to preserve.
	if err := os.Chmod(abs, 0o664); err != nil {
		t.Fatal(err)
	}
	if _, err := v.writeNote("shared.md", "new"); err != nil {
		t.Fatalf("writeNote: %v", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o664 {
		t.Errorf("mode = %o, want the note's existing 664", got)
	}

	// A note this module creates gets the ordinary default.
	if _, err := v.writeNote("fresh.md", "x"); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(filepath.Join(v.root, "fresh.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != newNoteMode {
		t.Errorf("new note mode = %o, want %o", got, newNoteMode)
	}
}

// The constraint, at the filesystem boundary: a request that names a path
// outside the vault writes nothing, anywhere.
func TestWriteNoteRefusesToLeaveTheVault(t *testing.T) {
	v := testVault(t)
	outside := filepath.Join(filepath.Dir(v.root), "escaped.md")

	for _, p := range []string{"../escaped.md", "notes/../../escaped.md", "/tmp/escaped.md", `..\escaped.md`} {
		if _, err := v.writeNote(p, "should not exist"); err == nil {
			t.Errorf("writeNote(%q) succeeded", p)
		}
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a file was written outside the vault")
	}
	assertNoTempFiles(t, v.root)
}

// The fingerprint is both what a consumer reads and what the self-write guard
// compares, so the two ways of computing it have to agree.
func TestHashFileAgreesWithHashBytes(t *testing.T) {
	v := testVault(t)
	const content = "# note\n\nwith a body\n"
	if _, err := v.writeNote("a.md", content); err != nil {
		t.Fatal(err)
	}

	hash, size, ok := v.hashFile("a.md")
	if !ok {
		t.Fatal("hashFile reported nothing to hash")
	}
	if size != int64(len(content)) {
		t.Errorf("size = %d, want %d", size, len(content))
	}
	if hash != hashBytes([]byte(content)) {
		t.Errorf("hashFile = %q, hashBytes = %q; they must agree", hash, hashBytes([]byte(content)))
	}

	// Nothing to hash is reported as such rather than as an empty file, so the
	// caller publishes an event without a hash instead of a wrong one.
	if _, _, ok := v.hashFile("missing.md"); ok {
		t.Error("hashFile reported ok for a file that does not exist")
	}
	if err := os.Mkdir(filepath.Join(v.root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := v.hashFile("folder"); ok {
		t.Error("hashFile reported ok for a directory")
	}
}

// Hidden entries are machine state, not notes: Obsidian rewrites .obsidian
// constantly, and publishing that would be a stream of noise on the bus.
func TestIsHidden(t *testing.T) {
	for _, tc := range []struct {
		rel  string
		want bool
	}{
		{"note.md", false},
		{"notes/deep/note.md", false},
		{"notes/a.b.md", false},
		{".obsidian/workspace.json", true},
		{"notes/.trash/old.md", true},
		{"notes/.hidden.md", true},
		{".nexuscore-obsidian-123.tmp", true},
	} {
		if got := isHidden(tc.rel); got != tc.want {
			t.Errorf("isHidden(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// assertNoTempFiles fails if an atomic write left its scratch file behind
// anywhere in the vault.
func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(filepath.Base(p), tempPrefix) {
			t.Errorf("temp file left behind: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}
