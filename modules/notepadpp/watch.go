package notepadpp

import (
	"errors"
	"io/fs"
	"log"
	"path/filepath"
	"sort"
	"time"

	"github.com/fsnotify/fsnotify"

	"nexuscore/proto/modulekit/folderkit"
)

const (
	// debounceInterval is how long a path has to stay quiet before its change
	// is published. Saving a file is not one filesystem event: an editor
	// truncates, writes in chunks, and may create-and-rename — Notepad++ with
	// simple backup enabled renames the old file aside before writing the new
	// one. Publishing each raw event would put a burst on a bus that buffers
	// 64 events per subscriber, so a burst against one path becomes one event.
	debounceInterval = 300 * time.Millisecond

	// maxDebounce bounds how long the quiet period can be extended by. A file
	// being appended to continuously — a log being tailed into the watched
	// folder — would otherwise never go quiet and never be reported.
	maxDebounce = 2 * time.Second

	// flushInterval is how often the watch loop looks for changes whose quiet
	// period has elapsed. It also paces the guard's sweep.
	flushInterval = 100 * time.Millisecond
)

// errNoWatchableRoot reports a folder the OS would not let us watch at all —
// the folder exists (openFolder checked) but the watch could not be
// established. On Windows that is usually a path on a filesystem that does not
// support change notification; on Linux, an exhausted inotify limit.
var errNoWatchableRoot = errors.New("notepadpp: the folder exists but cannot be watched " +
	"(on Windows, check it is not a filesystem without change notification; " +
	"on Linux, check fs.inotify.max_user_watches and max_user_instances)")

// fileChange is one coalesced change, ready to be published.
type fileChange struct {
	Path string
	Op   string
}

// pendingChange is a change still inside its quiet period.
type pendingChange struct {
	op    string
	first time.Time
	ready time.Time
}

// folderWatcher is fsnotify plus the two things it does not do: watching a tree
// rather than one directory, and coalescing an editor's burst of writes into
// one change per path.
//
// It is deliberately not safe for concurrent use. Everything below runs on the
// single watch goroutine, which is what lets the maps be plain maps.
type folderWatcher struct {
	w *fsnotify.Watcher
	f *folderkit.Dir

	// dirs is every directory currently watched, folder-relative ("" is the
	// root). It is how a directory's removal is told from a file's: the OS
	// reports both the same way, and by the time we hear about it there is
	// nothing left to stat.
	dirs map[string]bool

	// pending holds changes inside their quiet period, keyed by relative path.
	pending map[string]*pendingChange
}

// newFolderWatcher starts watching the folder and every directory under it.
// fsnotify watches one directory at a time — ReadDirectoryChangesW is called
// without bWatchSubtree — so the tree is walked once here and maintained from
// then on by handle, which adds directories as they appear.
func newFolderWatcher(f *folderkit.Dir) (*folderWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	fw := &folderWatcher{
		w:       w,
		f:       f,
		dirs:    map[string]bool{},
		pending: map[string]*pendingChange{},
	}
	fw.addTree(f.Root())
	if len(fw.dirs) == 0 {
		// The root itself could not be watched: there is nothing to do, and
		// reporting it as a Start failure is better than a module that comes up
		// and never publishes anything.
		_ = w.Close()
		return nil, errNoWatchableRoot
	}
	return fw, nil
}

// addTree adds absDir and every non-hidden directory under it to the watch.
//
// A directory that vanishes mid-walk, or that cannot be watched, is skipped
// rather than fatal: this is user data being edited while we look at it, and
// one unreadable folder should not stop the other thousand from being watched.
func (fw *folderWatcher) addTree(absDir string) {
	_ = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		rel := ""
		if p != fw.f.Root() {
			r, ok := fw.f.Rel(p)
			if !ok || folderkit.IsHidden(r) {
				return fs.SkipDir
			}
			rel = r
		}
		if err := fw.w.Add(p); err != nil {
			log.Printf("notepadpp: cannot watch %q: %v", p, err)
			return nil
		}
		fw.dirs[rel] = true
		return nil
	})
}

// handle folds one raw filesystem event into the pending set.
//
// It reports nothing by itself; due does that once the path has gone quiet.
func (fw *folderWatcher) handle(evt fsnotify.Event, now time.Time) {
	op := opFor(evt)
	if op == "" {
		return // Chmod alone: metadata changed, the file did not.
	}
	rel, ok := fw.f.Rel(evt.Name)
	if !ok || folderkit.IsHidden(rel) {
		// Outside the watched folder, or one of the hidden entries this module
		// does not deal in — including its own temp files, which is why they
		// are named with a leading dot.
		return
	}

	switch {
	case op == opCreated && folderkit.IsDir(evt.Name):
		// fsnotify is not recursive: a folder that appears has to be watched
		// explicitly, together with anything already inside it.
		fw.addTree(evt.Name)
		return
	case (op == opDeleted || op == opRenamed) && fw.dirs[rel]:
		// A watched directory went away. The OS drops the watch with it; all
		// that is left is to forget it. It is not a file, so nothing is
		// published.
		delete(fw.dirs, rel)
		delete(fw.pending, rel)
		return
	case fw.dirs[rel]:
		return // a write against a directory entry is not a file change.
	}

	p := fw.pending[rel]
	if p == nil {
		p = &pendingChange{first: now}
		fw.pending[rel] = p
	}
	p.op = mergeOp(p.op, op)
	p.ready = now.Add(debounceInterval)
	if limit := p.first.Add(maxDebounce); p.ready.After(limit) {
		p.ready = limit
	}
}

// due removes and returns every change whose quiet period has elapsed, in path
// order so that a caller — and a test — sees a deterministic sequence.
func (fw *folderWatcher) due(now time.Time) []fileChange {
	if len(fw.pending) == 0 {
		return nil
	}
	var out []fileChange
	for rel, p := range fw.pending {
		if now.Before(p.ready) {
			continue
		}
		out = append(out, fileChange{Path: rel, Op: p.op})
		delete(fw.pending, rel)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (fw *folderWatcher) close() error { return fw.w.Close() }

// opFor maps one fsnotify event to the vocabulary this module publishes.
// fsnotify's Op is a bitmask and more than one bit can be set, so the order
// here is a precedence: what finally happened to the path wins.
func opFor(evt fsnotify.Event) string {
	switch {
	case evt.Has(fsnotify.Remove):
		return opDeleted
	case evt.Has(fsnotify.Rename):
		// The OS tells us the file left this path, not where it went. Its
		// arrival elsewhere in the watched folder is a separate create event.
		return opRenamed
	case evt.Has(fsnotify.Create):
		return opCreated
	case evt.Has(fsnotify.Write):
		return opModified
	default:
		return ""
	}
}
