package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testFolder is a throwaway watched folder for one test.
func testFolder(t *testing.T) *folder {
	t.Helper()
	root := t.TempDir()
	f, err := openFolder(envMap(map[string]string{envFolderPath: root}))
	if err != nil {
		t.Fatalf("openFolder: %v", err)
	}
	return f
}

// envMap turns a map into the getenv function the module reads configuration
// through, so a test never mutates the process environment.
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// A misconfigured module must fail before it costs anyone anything, with an
// error that names what is wrong — the operator reads that error and nothing
// else.
func TestOpenFolderRejectsBadConfiguration(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "not-a-folder.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path, want string
	}{
		{"unset", "", envFolderPath},
		{"blank", "   ", envFolderPath},
		{"missing folder", filepath.Join(dir, "nope"), "cannot be opened"},
		{"a file, not a folder", file, "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := openFolder(envMap(map[string]string{envFolderPath: tc.path}))
			if err == nil {
				t.Fatal("openFolder accepted it")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

// The folder path is stored absolute, so relative paths published on the bus do
// not depend on the module's working directory.
func TestOpenFolderMakesTheRootAbsolute(t *testing.T) {
	f := testFolder(t)
	if !filepath.IsAbs(f.root) {
		t.Errorf("root = %q, want an absolute path", f.root)
	}
	if !f.accessible() {
		t.Error("a freshly opened folder reports inaccessible")
	}
}

// accessible is what HealthCheck asks, live: a folder on a removable drive or a
// mapped network drive can go away underneath a running module.
func TestAccessibleFollowsTheFolder(t *testing.T) {
	root := t.TempDir()
	f := &folder{root: root}
	if !f.accessible() {
		t.Fatal("accessible = false for an existing folder")
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if f.accessible() {
		t.Error("accessible = true after the watched folder was removed")
	}
}

// rel is the containment check on the way out: a path the watcher reports that
// is not inside the watched folder never reaches an event.
func TestRelRejectsAnythingOutsideTheFolder(t *testing.T) {
	f := testFolder(t)
	if got, ok := f.rel(filepath.Join(f.root, "notes", "a.txt")); !ok || got != "notes/a.txt" {
		t.Errorf("rel(inside) = %q, %v; want notes/a.txt, true", got, ok)
	}
	// Always forward slashes, which on this module's target platform means
	// converting the separator the watcher actually reported.
	if got, _ := f.rel(filepath.Join(f.root, "a", "b", "c.txt")); strings.Contains(got, `\`) {
		t.Errorf("rel = %q, want forward slashes on every platform", got)
	}
	if _, ok := f.rel(filepath.Dir(f.root)); ok {
		t.Error("rel accepted the watched folder's parent")
	}
	if _, ok := f.rel(f.root); ok {
		t.Error("rel accepted the watched folder itself; it is not a file")
	}
}

// A write goes through a temp file and a rename, never straight at the target,
// so a reader with the file open sees the whole old file or the whole new one.
func TestWriteFileIsAtomicAndLeavesNoLitter(t *testing.T) {
	f := testFolder(t)

	abs, err := f.writeFile("notes/first.txt", "# hello\n")
	if err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	if got := readFile(t, abs); got != "# hello\n" {
		t.Errorf("contents = %q", got)
	}
	// A folder named by the request but not present yet is created — creating
	// is allowed, deleting never is.
	if !isDir(filepath.Join(f.root, "notes")) {
		t.Error("the missing parent folder was not created")
	}

	// Replacing an existing file keeps its path and replaces its contents
	// wholesale.
	if _, err := f.writeFile("notes/first.txt", "# replaced\n"); err != nil {
		t.Fatalf("second writeFile: %v", err)
	}
	if got := readFile(t, abs); got != "# replaced\n" {
		t.Errorf("contents after replace = %q", got)
	}

	// And nothing is left behind: a temp file that survived would show up in
	// the folder as a file, and Notepad++'s open dialog would list it.
	assertNoTempFiles(t, f.root)
}

// Replacing a file must not quietly change its permissions — the temp file a
// write goes through is created 0600, and inheriting that would lock other
// users out of a shared folder. Windows honours only the write bit, so this is
// checked where the modes are real.
func TestWriteFilePreservesAnExistingFilesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	f := testFolder(t)
	abs := filepath.Join(f.root, "shared.txt")
	if err := os.WriteFile(abs, []byte("old"), 0o664); err != nil {
		t.Fatal(err)
	}
	// Explicitly, because the process umask would otherwise decide what the
	// "existing" mode is and there would be nothing to preserve.
	if err := os.Chmod(abs, 0o664); err != nil {
		t.Fatal(err)
	}
	if _, err := f.writeFile("shared.txt", "new"); err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o664 {
		t.Errorf("mode = %o, want the file's existing 664", got)
	}

	// A file this module creates gets the ordinary default.
	if _, err := f.writeFile("fresh.txt", "x"); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(filepath.Join(f.root, "fresh.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != newFileMode {
		t.Errorf("new file mode = %o, want %o", got, newFileMode)
	}
}

// The constraint, at the filesystem boundary: a request that names a path
// outside the watched folder writes nothing, anywhere.
func TestWriteFileRefusesToLeaveTheFolder(t *testing.T) {
	f := testFolder(t)
	outside := filepath.Join(filepath.Dir(f.root), "escaped.txt")

	for _, p := range []string{"../escaped.txt", "notes/../../escaped.txt", "/tmp/escaped.txt", `..\escaped.txt`, `C:/escaped.txt`} {
		if _, err := f.writeFile(p, "should not exist"); err == nil {
			t.Errorf("writeFile(%q) succeeded", p)
		}
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a file was written outside the watched folder")
	}
	assertNoTempFiles(t, f.root)
}

// The fingerprint is both what a consumer reads and what the self-write guard
// compares, so the two ways of computing it have to agree.
func TestHashFileAgreesWithHashBytes(t *testing.T) {
	f := testFolder(t)
	const content = "line one\nline two\n"
	if _, err := f.writeFile("a.txt", content); err != nil {
		t.Fatal(err)
	}

	hash, size, ok := f.hashFile("a.txt")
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
	if _, _, ok := f.hashFile("missing.txt"); ok {
		t.Error("hashFile reported ok for a file that does not exist")
	}
	if err := os.Mkdir(filepath.Join(f.root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := f.hashFile("folder"); ok {
		t.Error("hashFile reported ok for a directory")
	}
}

// Hidden entries are machine state, not files anyone is editing — and this
// module's own temp files, which is why they are named with a leading dot.
func TestIsHidden(t *testing.T) {
	for _, tc := range []struct {
		rel  string
		want bool
	}{
		{"todo.txt", false},
		{"notes/deep/todo.txt", false},
		{"notes/a.b.txt", false},
		{".git/config", true},
		{"notes/.vscode/settings.json", true},
		{"notes/.hidden.txt", true},
		{".nexuscore-notepadpp-123.tmp", true},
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
// anywhere in the watched folder.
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
