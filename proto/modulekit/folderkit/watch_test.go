package folderkit

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// newTestWatcher opens a real fsnotify watch on a throwaway vault. The
// filesystem notification API is the whole point of this file, so it is
// exercised rather than faked; what is faked is time, so nothing here waits on
// a debounce interval it could simply pass.
func newWatchTest(t *testing.T) (*Watcher, *Dir) {
	t.Helper()
	v := testDir(t)
	vw, err := NewWatcher(v, "foldercheck")
	if err != nil {
		t.Skipf("cannot watch a folder here (%v); the OS notification API is unavailable", err)
	}
	t.Cleanup(func() { _ = vw.Close() })
	return vw, v
}

// settle pumps whatever the OS has to say for a short while, then flushes
// everything regardless of its quiet period by asking for what is due far in
// the future.
func settle(t *testing.T, vw *Watcher) []Changed {
	t.Helper()
	deadline := time.After(600 * time.Millisecond)
	for {
		select {
		case evt, ok := <-vw.Events():
			if !ok {
				t.Fatal("the watcher closed unexpectedly")
			}
			vw.Handle(evt, time.Now())
		case err, ok := <-vw.Errors():
			if ok {
				t.Logf("watcher error: %v", err)
			}
		case <-deadline:
			return vw.Due(time.Now().Add(time.Hour))
		}
	}
}

func writeUnder(t *testing.T, v *Dir, rel, content string) {
	t.Helper()
	p := filepath.Join(v.Root(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The whole outbound half in one pass: a note appearing, changing and going
// away are each one change, with the path relative to the vault root.
func TestWatcherReportsTheLifeOfANote(t *testing.T) {
	vw, v := newWatchTest(t)

	writeUnder(t, v, "note.md", "first")
	if got := settle(t, vw); len(got) != 1 || got[0].Path != "note.md" || got[0].Op != OpCreated {
		t.Fatalf("after create: %+v, want one created note.md", got)
	}

	writeUnder(t, v, "note.md", "second")
	if got := settle(t, vw); len(got) != 1 || got[0].Path != "note.md" || got[0].Op != OpModified {
		t.Fatalf("after write: %+v, want one modified note.md", got)
	}

	if err := os.Remove(filepath.Join(v.Root(), "note.md")); err != nil {
		t.Fatal(err)
	}
	if got := settle(t, vw); len(got) != 1 || got[0].Path != "note.md" || got[0].Op != OpDeleted {
		t.Fatalf("after remove: %+v, want one deleted note.md", got)
	}
}

// fsnotify watches one directory at a time. A vault is a tree, and folders
// appear in it while the module is running.
func TestWatcherFollowsNewFolders(t *testing.T) {
	vw, v := newWatchTest(t)

	if err := os.MkdirAll(filepath.Join(v.Root(), "projects", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A folder is not a note: creating one publishes nothing.
	if got := settle(t, vw); len(got) != 0 {
		t.Fatalf("creating folders published %+v, want nothing", got)
	}

	writeUnder(t, v, "projects/alpha/plan.md", "deep")
	got := settle(t, vw)
	if len(got) != 1 || got[0].Path != "projects/alpha/plan.md" {
		t.Fatalf("after a write two levels down: %+v, want projects/alpha/plan.md", got)
	}
}

// Hidden entries are Obsidian's own machine state — and this module's temp
// files, which is why they are named with a leading dot.
func TestWatcherIgnoresHiddenEntries(t *testing.T) {
	vw, v := newWatchTest(t)

	writeUnder(t, v, ".obsidian/workspace.json", `{"x":1}`)
	writeUnder(t, v, ".hidden.md", "x")
	writeUnder(t, v, "visible.md", "x")

	got := settle(t, vw)
	if len(got) != 1 || got[0].Path != "visible.md" {
		t.Fatalf("changes = %+v, want only visible.md", got)
	}
}

// An atomic write — this module's own, and what several editors do — arrives
// as a rename over the target. The temp file must not show up as a note.
func TestWatcherSeesAnAtomicWriteAsOneChangeToTheTarget(t *testing.T) {
	vw, v := newWatchTest(t)

	if _, err := v.Write("atomic.md", "written atomically", testSpec.TempPrefix, testSpec.TempSuffix); err != nil {
		t.Fatal(err)
	}
	got := settle(t, vw)
	if len(got) != 1 || got[0].Path != "atomic.md" {
		t.Fatalf("changes = %+v, want exactly one, for atomic.md", got)
	}
}

// Saving a note is not one filesystem event. Coalescing is what keeps a burst
// against one path from becoming a burst on a bus that buffers 64 events per
// subscriber.
func TestWatcherCoalescesABurstIntoOneChange(t *testing.T) {
	vw, v := newWatchTest(t)

	for i := 0; i < 20; i++ {
		writeUnder(t, v, "busy.md", "revision")
	}
	got := settle(t, vw)
	if len(got) != 1 || got[0].Path != "busy.md" {
		t.Fatalf("20 writes produced %+v, want one change", got)
	}
	// Written the instant it appeared: that is a creation, not a modification.
	if got[0].Op != OpCreated {
		t.Errorf("op = %q, want %q", got[0].Op, OpCreated)
	}
}

// due is the quiet-period rule itself, checked without the filesystem: nothing
// is reported until the path has been quiet, and nothing waits forever.
func TestDueHonoursTheQuietPeriodAndItsLimit(t *testing.T) {
	vw, _ := newWatchTest(t)
	start := time.Now()

	vw.pending["a.md"] = &pendingChange{op: OpModified, first: start, ready: start.Add(debounceInterval)}
	if got := vw.Due(start.Add(debounceInterval / 2)); len(got) != 0 {
		t.Fatalf("due inside the quiet period = %+v, want nothing", got)
	}
	if got := vw.Due(start.Add(debounceInterval)); len(got) != 1 || got[0].Path != "a.md" {
		t.Fatalf("due at the end of the quiet period = %+v, want a.md", got)
	}
	if got := vw.Due(start.Add(time.Hour)); len(got) != 0 {
		t.Errorf("a change was reported twice: %+v", got)
	}

	// A file being appended to continuously — a sync client copying a large
	// attachment — keeps extending its quiet period. The extension stops at
	// maxDebounce, or the change would never be reported at all: 300 events
	// spread over three seconds would otherwise keep pushing it out.
	for i := 0; i < 300; i++ {
		vw.Handle(fakeEvent(vw, "b.md"), start.Add(time.Duration(i)*10*time.Millisecond))
	}
	if got := vw.Due(start.Add(maxDebounce)); len(got) != 1 || got[0].Path != "b.md" {
		t.Errorf("due at maxDebounce = %+v, want b.md reported anyway", got)
	}
}

// fakeEvent is a filesystem event for a path in the folder, built by hand so a
// timing rule can be tested without waiting on a real editor.
func fakeEvent(vw *Watcher, rel string) fsnotify.Event {
	return fsnotify.Event{Name: filepath.Join(vw.dir.Root(), filepath.FromSlash(rel)), Op: fsnotify.Write}
}
