package notepadpp

import (
	"nexuscore/proto/modulekit/folderkit"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// newTestWatcher opens a real fsnotify watch on a throwaway folder. The
// filesystem notification API is the whole point of this file, so it is
// exercised rather than faked; what is faked is time, so nothing here waits on
// a debounce interval it could simply pass.
func newTestWatcher(t *testing.T) (*folderWatcher, *folderkit.Dir) {
	t.Helper()
	f := testDir(t)
	fw, err := newFolderWatcher(f)
	if err != nil {
		t.Skipf("cannot watch a folder here (%v); the OS notification API is unavailable", err)
	}
	t.Cleanup(func() { _ = fw.close() })
	return fw, f
}

// settle pumps whatever the OS has to say for a short while, then flushes
// everything regardless of its quiet period by asking for what is due far in
// the future.
func settle(t *testing.T, fw *folderWatcher) []fileChange {
	t.Helper()
	deadline := time.After(600 * time.Millisecond)
	for {
		select {
		case evt, ok := <-fw.w.Events:
			if !ok {
				t.Fatal("the watcher closed unexpectedly")
			}
			fw.handle(evt, time.Now())
		case err, ok := <-fw.w.Errors:
			if ok {
				t.Logf("watcher error: %v", err)
			}
		case <-deadline:
			return fw.due(time.Now().Add(time.Hour))
		}
	}
}

func write(t *testing.T, f *folderkit.Dir, rel, content string) {
	t.Helper()
	p := filepath.Join(f.Root(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The whole outbound half in one pass: a file appearing, changing and going
// away are each one change, with the path relative to the watched folder.
func TestWatcherReportsTheLifeOfAFile(t *testing.T) {
	fw, f := newTestWatcher(t)

	write(t, f, "todo.txt", "first")
	if got := settle(t, fw); len(got) != 1 || got[0].Path != "todo.txt" || got[0].Op != opCreated {
		t.Fatalf("after create: %+v, want one created todo.txt", got)
	}

	write(t, f, "todo.txt", "second")
	if got := settle(t, fw); len(got) != 1 || got[0].Path != "todo.txt" || got[0].Op != opModified {
		t.Fatalf("after write: %+v, want one modified todo.txt", got)
	}

	if err := os.Remove(filepath.Join(f.Root(), "todo.txt")); err != nil {
		t.Fatal(err)
	}
	if got := settle(t, fw); len(got) != 1 || got[0].Path != "todo.txt" || got[0].Op != opDeleted {
		t.Fatalf("after remove: %+v, want one deleted todo.txt", got)
	}
}

// fsnotify watches one directory at a time. The watched folder is a tree, and
// folders appear in it while the module is running.
func TestWatcherFollowsNewFolders(t *testing.T) {
	fw, f := newTestWatcher(t)

	if err := os.MkdirAll(filepath.Join(f.Root(), "projects", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A folder is not a file: creating one publishes nothing.
	if got := settle(t, fw); len(got) != 0 {
		t.Fatalf("creating folders published %+v, want nothing", got)
	}

	write(t, f, "projects/alpha/plan.txt", "deep")
	got := settle(t, fw)
	if len(got) != 1 || got[0].Path != "projects/alpha/plan.txt" {
		t.Fatalf("after a write two levels down: %+v, want projects/alpha/plan.txt", got)
	}
}

// Hidden entries are machine state — and this module's temp files, which is
// why they are named with a leading dot.
func TestWatcherIgnoresHiddenEntries(t *testing.T) {
	fw, f := newTestWatcher(t)

	write(t, f, ".git/HEAD", "ref: refs/heads/main\n")
	write(t, f, ".hidden.txt", "x")
	write(t, f, "visible.txt", "x")

	got := settle(t, fw)
	if len(got) != 1 || got[0].Path != "visible.txt" {
		t.Fatalf("changes = %+v, want only visible.txt", got)
	}
}

// An atomic write — this module's own, and what an editor saving with a backup
// does — arrives as a rename over the target. The temp file must not show up as
// a file of its own.
func TestWatcherSeesAnAtomicWriteAsOneChangeToTheTarget(t *testing.T) {
	fw, f := newTestWatcher(t)

	if _, err := f.Write("atomic.txt", "written atomically", tempPrefix, tempSuffix); err != nil {
		t.Fatal(err)
	}
	got := settle(t, fw)
	if len(got) != 1 || got[0].Path != "atomic.txt" {
		t.Fatalf("changes = %+v, want exactly one, for atomic.txt", got)
	}
}

// Saving a file is not one filesystem event. Coalescing is what keeps a burst
// against one path from becoming a burst on a bus that buffers 64 events per
// subscriber.
func TestWatcherCoalescesABurstIntoOneChange(t *testing.T) {
	fw, f := newTestWatcher(t)

	for i := 0; i < 20; i++ {
		write(t, f, "busy.txt", "revision")
	}
	got := settle(t, fw)
	if len(got) != 1 || got[0].Path != "busy.txt" {
		t.Fatalf("20 writes produced %+v, want one change", got)
	}
	// Written the instant it appeared: that is a creation, not a modification.
	if got[0].Op != opCreated {
		t.Errorf("op = %q, want %q", got[0].Op, opCreated)
	}
}

// due is the quiet-period rule itself, checked without the filesystem: nothing
// is reported until the path has been quiet, and nothing waits forever.
func TestDueHonoursTheQuietPeriodAndItsLimit(t *testing.T) {
	fw, _ := newTestWatcher(t)
	start := time.Now()

	fw.pending["a.txt"] = &pendingChange{op: opModified, first: start, ready: start.Add(debounceInterval)}
	if got := fw.due(start.Add(debounceInterval / 2)); len(got) != 0 {
		t.Fatalf("due inside the quiet period = %+v, want nothing", got)
	}
	if got := fw.due(start.Add(debounceInterval)); len(got) != 1 || got[0].Path != "a.txt" {
		t.Fatalf("due at the end of the quiet period = %+v, want a.txt", got)
	}
	if got := fw.due(start.Add(time.Hour)); len(got) != 0 {
		t.Errorf("a change was reported twice: %+v", got)
	}

	// A file being appended to continuously — a log being written into the
	// watched folder — keeps extending its quiet period. The extension stops at
	// maxDebounce, or the change would never be reported at all: 300 events
	// spread over three seconds would otherwise keep pushing it out.
	for i := 0; i < 300; i++ {
		fw.handle(fakeEvent(fw, "b.txt"), start.Add(time.Duration(i)*10*time.Millisecond))
	}
	if got := fw.due(start.Add(maxDebounce)); len(got) != 1 || got[0].Path != "b.txt" {
		t.Errorf("due at maxDebounce = %+v, want b.txt reported anyway", got)
	}
}

// fakeEvent is a filesystem event for a path in the watched folder, built by
// hand so a timing rule can be tested without waiting on a real editor.
func fakeEvent(fw *folderWatcher, rel string) fsnotify.Event {
	return fsnotify.Event{Name: filepath.Join(fw.f.Root(), filepath.FromSlash(rel)), Op: fsnotify.Write}
}

// testDir opens a throwaway folder for the watch tests. It replaces the
// per-module helper that lived in folder_test.go before that file's contents
// moved to proto/modulekit/folderkit (KB-20).
func testDir(t *testing.T) *folderkit.Dir {
	t.Helper()
	d, err := folderkit.Open(t.TempDir(), "NEXUSCORE_TEST_PATH", nouns)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
