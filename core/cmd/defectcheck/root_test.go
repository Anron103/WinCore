// Tests for repository-root resolution — KB-35.
//
// These exist because the failure they cover is not a crash but a *lie*: when
// defectcheck could not find the repository, it used to fall back to a bare
// relative path, and the resulting "no such file or directory" was printed
// under the heading `KB-29 FIXED FAIL`, which reads as "a fix was undone".
// Three green fixes appeared broken and the tree looked like it had regressed.
//
// That is the same class of defect as KB-29 itself — a harness that fails a
// green tree and blames the wrong thing — occurring in the one tool that
// adjudicates every other entry, which is why it is worth its own checks.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFindRepoRootWalksUp asserts the ordinary case: run from a subdirectory,
// find the repository by its go.work marker.
func TestFindRepoRootWalksUp(t *testing.T) {
	root := t.TempDir()
	// t.TempDir can hand back a symlinked path (/tmp -> /private/tmp on
	// macOS); resolve it so the comparison below is against the same spelling
	// findRepoRoot will produce.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.22\n"), 0o644); err != nil {
		t.Fatalf("write go.work: %v", err)
	}
	deep := filepath.Join(root, "core", "internal", "api")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	got, err := findRepoRoot(deep, "")
	if err != nil {
		t.Fatalf("findRepoRoot from a subdirectory: %v", err)
	}
	if got != root {
		t.Errorf("findRepoRoot(%q) = %q, want %q", deep, got, root)
	}
}

// TestFindRepoRootFailsLoudly is the regression check for KB-35 proper. The
// old code returned a bare relative path here and let every file-reading check
// fail one at a time with a misleading verdict. It must now return an error.
func TestFindRepoRootFailsLoudly(t *testing.T) {
	orphan := t.TempDir() // no go.work above it, all the way to /

	got, err := findRepoRoot(orphan, "")
	if err == nil {
		t.Fatalf("findRepoRoot from a directory with no repository above it returned %q and no error; "+
			"the silent fallback is what made a missing file look like a regression", got)
	}
	// The message has to name the fix, because the person reading it is
	// looking at what appears to be three broken fixes.
	for _, want := range []string{"go.work", "NEXUSCORE_REPO_ROOT"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q — it must say how to proceed", err, want)
		}
	}
}

// TestFindRepoRootHonoursOverride covers the escape hatch: a caller that knows
// where the repository is should not have to chdir into it.
func TestFindRepoRootHonoursOverride(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.22\n"), 0o644); err != nil {
		t.Fatalf("write go.work: %v", err)
	}
	orphan := t.TempDir()

	got, err := findRepoRoot(orphan, root)
	if err != nil {
		t.Fatalf("findRepoRoot with an explicit root: %v", err)
	}
	if got != root {
		t.Errorf("findRepoRoot(_, %q) = %q, want %q", root, got, root)
	}
}

// TestFindRepoRootRejectsBadOverride asserts the override is validated rather
// than trusted. An override pointing somewhere without a go.work would push
// the same misleading failure one step further along, which is the whole thing
// this entry is about.
func TestFindRepoRootRejectsBadOverride(t *testing.T) {
	orphan := t.TempDir()

	_, err := findRepoRoot(orphan, orphan)
	if err == nil {
		t.Fatal("findRepoRoot accepted an override with no go.work in it; " +
			"a wrong override must be reported, not silently used")
	}
	if !strings.Contains(err.Error(), "NEXUSCORE_REPO_ROOT") {
		t.Errorf("error %q does not name the variable that is wrong", err)
	}
}

// TestRepoFileJoinsAgainstResolvedRoot checks the accessor the checks actually
// call, so a future refactor cannot reintroduce a relative-path fallback
// without failing here.
func TestRepoFileJoinsAgainstResolvedRoot(t *testing.T) {
	prev := resolvedRoot
	t.Cleanup(func() { resolvedRoot = prev })

	// The root has to be absolute on the host this runs on, and "/somewhere"
	// is not absolute on Windows: filepath.IsAbs wants a volume, so
	// `\somewhere\nexuscore` is rooted but relative and this test failed on a
	// correct repoFile. Take the volume from the working directory.
	resolvedRoot = absoluteTestRoot(t)
	got := repoFile("core/internal/api/server.go")
	want := filepath.Join(resolvedRoot, "core/internal/api/server.go")
	if got != want {
		t.Errorf("repoFile = %q, want %q", got, want)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("repoFile returned a relative path %q; that is the fallback KB-35 removed", got)
	}
}

// absoluteTestRoot builds a root that is absolute on this platform without
// touching the disk — it names a directory that does not exist, because
// repoFile only joins and must not care.
func absoluteTestRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	// "" on Unix, "C:" or similar on Windows.
	root := filepath.VolumeName(wd) + string(filepath.Separator)
	return filepath.Join(root, "somewhere", "nexuscore")
}
