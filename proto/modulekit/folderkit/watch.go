package folderkit

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"sort"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	// debounceInterval is how long a path has to stay quiet before its change
	// is published. Saving a file is not one filesystem event: an editor
	// truncates, writes in chunks, and may create-and-rename, and some editors
	// save while you type. Publishing each raw event would put a burst on a bus
	// that buffers 64 events per subscriber, so a burst against one path
	// becomes one event.
	debounceInterval = 300 * time.Millisecond

	// maxDebounce bounds how long the quiet period can be extended by. A file
	// being appended to continuously — a sync client copying a large
	// attachment — would otherwise never go quiet and never be reported.
	maxDebounce = 2 * time.Second

	// flushInterval is how often the watch loop looks for changes whose quiet
	// period has elapsed. It also paces the guard's sweep.
	flushInterval = 100 * time.Millisecond
)

// ErrNoWatchableRoot reports a folder the OS would not let us watch at all —
// it exists (Open checked) but no watch could be established, which on Linux is
// usually an exhausted inotify limit.
var ErrNoWatchableRoot = errors.New("the folder exists but cannot be watched " +
	"(on Linux, check fs.inotify.max_user_watches and max_user_instances)")

// pendingChange is a change still inside its quiet period.
type pendingChange struct {
	op    string
	first time.Time
	ready time.Time
}

// Watcher is fsnotify plus the two things it does not do: watching a tree
// rather than one directory, and coalescing an editor's burst of writes into
// one change per path.
//
// It is deliberately not safe for concurrent use. Everything here runs on the
// single watch goroutine, which is what lets the maps be plain maps.
type Watcher struct {
	w   *fsnotify.Watcher
	dir *Dir
	// logPrefix is the module id, so a log line says which instance is talking
	// when two of this template are running.
	logPrefix string

	// dirs is every directory currently watched, folder-relative ("" is the
	// root). It is how a directory's removal is told from a file's: the OS
	// reports both the same way, and by the time we hear about it there is
	// nothing left to stat.
	dirs map[string]bool

	// pending holds changes inside their quiet period, keyed by relative path.
	pending map[string]*pendingChange
}

// NewWatcher starts watching d and every directory under it.
//
// fsnotify watches one directory at a time on both platforms these modules
// target, so the tree is walked once here and maintained from then on by the
// event handler, which adds directories as they appear.
func NewWatcher(d *Dir, logPrefix string) (*Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	fw := &Watcher{
		w:         w,
		dir:       d,
		logPrefix: logPrefix,
		dirs:      map[string]bool{},
		pending:   map[string]*pendingChange{},
	}
	fw.addTree(d.Root())
	if len(fw.dirs) == 0 {
		// The root itself could not be watched: there is nothing to do, and
		// reporting it as a Start failure is better than a module that comes up
		// and never publishes anything.
		_ = w.Close()
		return nil, ErrNoWatchableRoot
	}
	return fw, nil
}

// Watched reports how many directories are being watched, for the line a module
// logs when it comes up.
func (fw *Watcher) Watched() int { return len(fw.dirs) }

// Events and Errors are fsnotify's channels, so a module's watch loop can
// select on them alongside its own context.
func (fw *Watcher) Events() <-chan fsnotify.Event { return fw.w.Events }
func (fw *Watcher) Errors() <-chan error          { return fw.w.Errors }

// Close releases the OS handles.
func (fw *Watcher) Close() error { return fw.w.Close() }

// addTree adds absDir and every non-hidden directory under it to the watch.
//
// A directory that vanishes mid-walk, or that cannot be watched, is skipped
// rather than fatal: this is user data being edited while we look at it, and
// one unreadable folder should not stop the other thousand from being watched.
func (fw *Watcher) addTree(absDir string) {
	_ = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		rel := ""
		if p != fw.dir.Root() {
			r, ok := fw.dir.Rel(p)
			if !ok || IsHidden(r) {
				return fs.SkipDir
			}
			rel = r
		}
		if err := fw.w.Add(p); err != nil {
			log.Printf("%s: cannot watch %q: %v", fw.logPrefix, p, err)
			return nil
		}
		fw.dirs[rel] = true
		return nil
	})
}

// Handle folds one raw filesystem event into the pending set.
//
// It reports nothing by itself; Due does that once the path has gone quiet.
func (fw *Watcher) Handle(evt fsnotify.Event, now time.Time) {
	op := opFor(evt)
	if op == "" {
		return // Chmod alone: metadata changed, the file did not.
	}
	rel, ok := fw.dir.Rel(evt.Name)
	if !ok || IsHidden(rel) {
		// Outside the folder, or one of the hidden entries these modules do not
		// deal in — including their own temp files, which is why those are
		// named with a leading dot.
		return
	}

	switch {
	case op == OpCreated && IsDir(evt.Name):
		// fsnotify is not recursive: a folder that appears has to be watched
		// explicitly, together with anything already inside it.
		fw.addTree(evt.Name)
		return
	case (op == OpDeleted || op == OpRenamed) && fw.dirs[rel]:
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
	p.op = MergeOp(p.op, op)
	p.ready = now.Add(debounceInterval)
	if limit := p.first.Add(maxDebounce); p.ready.After(limit) {
		p.ready = limit
	}
}

// Due removes and returns every change whose quiet period has elapsed, in path
// order so that a caller — and a test — sees a deterministic sequence. Only
// Path and Op are set; the fingerprint is the caller's to read, because it is
// also what the self-write guard compares against.
func (fw *Watcher) Due(now time.Time) []Changed {
	if len(fw.pending) == 0 {
		return nil
	}
	var out []Changed
	for rel, p := range fw.pending {
		if now.Before(p.ready) {
			continue
		}
		out = append(out, Changed{Path: rel, Op: p.op})
		delete(fw.pending, rel)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// opFor maps one fsnotify event to the vocabulary these modules publish.
// fsnotify's Op is a bitmask and more than one bit can be set, so the order
// here is a precedence: what finally happened to the path wins.
func opFor(evt fsnotify.Event) string {
	switch {
	case evt.Has(fsnotify.Remove):
		return OpDeleted
	case evt.Has(fsnotify.Rename):
		// The OS tells us the file left this path, not where it went. Its
		// arrival elsewhere in the folder is a separate create event.
		return OpRenamed
	case evt.Has(fsnotify.Create):
		return OpCreated
	case evt.Has(fsnotify.Write):
		return OpModified
	default:
		return ""
	}
}

// watchError wraps ErrNoWatchableRoot with the folder it is about, so the
// message a module returns from Start names the path.
func watchError(root string, err error) error {
	return fmt.Errorf("watch %q: %w", root, err)
}
