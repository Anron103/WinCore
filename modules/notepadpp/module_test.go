package notepadpp

import (
	"context"
	"encoding/json"
	"io"
	"nexuscore/proto/modulekit/folderkit"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// A misconfigured module fails Start before it costs anyone a round trip, and
// leaves nothing behind — the check is deliberately ahead of dialling Core, so
// this needs no Core at all.
func TestStartFailsClearlyWithoutAFolder(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"nothing set", nil, envFolderPath},
		{"folder does not exist", map[string]string{envFolderPath: filepath.Join(t.TempDir(), "nope")}, "cannot be opened"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer("127.0.0.1:1")
			s.getenv = envMap(tc.env)

			_, err := s.Start(context.Background(), &modulev1.StartRequest{})
			if err == nil {
				t.Fatal("Start succeeded with no usable folder")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to name %s", err, tc.want)
			}
			if s.conn != nil || s.cancel != nil || s.watcher != nil {
				t.Error("a failed Start left state behind")
			}
			resp, _ := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
			if resp.GetHealthy() {
				t.Error("healthy = true after a failed Start")
			}
		})
	}
}

// HealthCheck reflects whether this module can actually do its job: the watch
// loop is running *and* the folder is still there. Neither alone is the truth.
func TestHealthCheckReflectsWatchAndFolder(t *testing.T) {
	root := t.TempDir()

	for _, tc := range []struct {
		name          string
		watching, has bool
		remove        bool
		want          bool
	}{
		{name: "not started", watching: false, has: false, want: false},
		{name: "folder known but not watching", watching: false, has: true, want: false},
		{name: "watching a folder that is gone", watching: true, has: true, remove: true, want: false},
		{name: "watching an existing folder", watching: true, has: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer("127.0.0.1:1")
			s.watching.Store(tc.watching)
			if tc.has {
				dir := root
				if tc.remove {
					// The watched folder goes away *after* the module opened it —
					// a removable drive unplugged, a share unmounted, someone
					// deleting it. Open validates, so the handle has to be
					// taken while it is still there, which is also what
					// actually happens.
					dir = filepath.Join(root, "removed")
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				d := mustDir(t, dir)
				if tc.remove {
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				}
				s.folder.Store(d)
			}
			resp, err := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
			if err != nil {
				t.Fatalf("HealthCheck: %v", err)
			}
			if resp.GetHealthy() != tc.want {
				t.Errorf("healthy = %v, want %v", resp.GetHealthy(), tc.want)
			}
		})
	}
}

// Stop on a module that never started must be a clean no-op, not a panic or a
// nil dereference — Manager calls StopAll unconditionally.
func TestStopBeforeStartIsSafe(t *testing.T) {
	s := newServer("127.0.0.1:1")
	if _, err := s.Stop(context.Background(), &modulev1.StopRequest{}); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Twice, because Start's failure unwind and Stop share the path.
	if _, err := s.Stop(context.Background(), &modulev1.StopRequest{}); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	resp, _ := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
	if resp.GetHealthy() {
		t.Error("healthy = true for a module that never started")
	}
}

// runState is what makes Stop able to wait for work running on its own
// goroutines without racing its own WaitGroup.
func TestRunStateRefusesWorkOnceStopping(t *testing.T) {
	var r runState
	if !r.enter() {
		t.Fatal("enter() = false on a fresh runState")
	}
	r.leave()

	r.beginStop()
	if r.enter() {
		t.Fatal("enter() = true after beginStop; new work must be refused during shutdown")
	}

	r.reset()
	if !r.enter() {
		t.Fatal("enter() = false after reset; a module must be startable again")
	}
	r.leave()
}

func TestRunStateWaitsForInFlightWork(t *testing.T) {
	var r runState
	if !r.enter() {
		t.Fatal("enter() = false")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.beginStop()
		r.wg.Wait()
	}()

	select {
	case <-done:
		t.Fatal("Wait returned while work was still in flight")
	case <-time.After(50 * time.Millisecond):
	}
	r.leave()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not return after the in-flight work finished")
	}
}

// fakeStream replays a scripted sequence of subscription events, standing in
// for the CoreService.SubscribeEvents stream.
type fakeStream struct {
	grpc.ClientStream
	events []*modulev1.Event
	i      int
}

func (f *fakeStream) Recv() (*modulev1.Event, error) {
	if f.i >= len(f.events) {
		return nil, io.EOF
	}
	e := f.events[f.i]
	f.i++
	return e, nil
}

// fakeCore records what the module publishes back to Core. Only PublishEvent is
// implemented; anything else this module called would be a test failure by
// nil-pointer, which is the point.
type fakeCore struct {
	modulev1.CoreServiceClient

	mu        sync.Mutex
	topics    []string
	published []changed
}

func (f *fakeCore) PublishEvent(_ context.Context, in *modulev1.PublishEventRequest, _ ...grpc.CallOption) (*modulev1.PublishEventResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var change changed
	if err := json.Unmarshal(in.GetEvent().GetPayload(), &change); err != nil {
		return nil, err
	}
	f.topics = append(f.topics, in.GetEvent().GetTopic())
	f.published = append(f.published, change)
	return &modulev1.PublishEventResponse{Event: in.GetEvent()}, nil
}

func (f *fakeCore) changes() []changed {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]changed(nil), f.published...)
}

func (f *fakeCore) publishedTopics() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.topics...)
}

// A change someone else made — saving from Notepad++ is the case this module
// exists for — is published on this module's own topic, with the path, the size
// and the fingerprint of what is on disk now.
func TestPublishChangesPublishesForeignChanges(t *testing.T) {
	f := testDir(t)
	const content = "edited in Notepad++\r\n"
	if err := os.WriteFile(filepath.Join(f.Root(), "todo.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	core := &fakeCore{}
	s := newServer("127.0.0.1:1")

	s.publishChanges(context.Background(), core, f, []fileChange{{Path: "todo.txt", Op: opModified}})

	got := core.changes()
	if len(got) != 1 {
		t.Fatalf("published %d change(s), want 1", len(got))
	}
	if topics := core.publishedTopics(); topics[0] != topicChanged {
		t.Errorf("published on %q, want %q", topics[0], topicChanged)
	}
	if got[0].Path != "todo.txt" || got[0].Op != opModified {
		t.Errorf("change = %+v", got[0])
	}
	if got[0].Size != int64(len(content)) {
		t.Errorf("size = %d, want %d", got[0].Size, len(content))
	}
	if got[0].Hash != folderkit.HashBytes([]byte(content)) {
		t.Errorf("hash = %q, want the file's fingerprint", got[0].Hash)
	}
}

// The loop this module must not close: a write request writes a file, the
// watcher sees it change, and the module announces a change it caused.
func TestPublishChangesSuppressesOurOwnWrite(t *testing.T) {
	f := testDir(t)
	core := &fakeCore{}
	s := newServer("127.0.0.1:1")

	if err := s.writeFile(f, writeRequest{Path: "notes/todo.txt", Content: "written by us"}); err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	s.publishChanges(context.Background(), core, f, []fileChange{{Path: "notes/todo.txt", Op: opCreated}})

	if got := core.changes(); len(got) != 0 {
		t.Fatalf("published %+v for our own write, want nothing", got)
	}

	// But an edit made afterwards is somebody else's, and is announced.
	if err := os.WriteFile(filepath.Join(f.Root(), "notes", "todo.txt"), []byte("edited in Notepad++"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.publishChanges(context.Background(), core, f, []fileChange{{Path: "notes/todo.txt", Op: opModified}})

	got := core.changes()
	if len(got) != 1 || got[0].Path != "notes/todo.txt" {
		t.Fatalf("published %+v after a user edit, want one change", got)
	}
}

// A deletion is published with neither size nor hash — there is nothing left to
// measure — and is never suppressed, because this module never deletes.
func TestPublishChangesPublishesDeletions(t *testing.T) {
	f := testDir(t)
	core := &fakeCore{}
	s := newServer("127.0.0.1:1")
	s.guard.Record("gone.txt", folderkit.HashBytes([]byte("whatever")))

	s.publishChanges(context.Background(), core, f, []fileChange{{Path: "gone.txt", Op: opDeleted}})

	got := core.changes()
	if len(got) != 1 || got[0].Op != opDeleted {
		t.Fatalf("changes = %+v, want one deletion", got)
	}
	if got[0].Size != 0 || got[0].Hash != "" {
		t.Errorf("deletion carried size %d and hash %q", got[0].Size, got[0].Hash)
	}
}

// Every write request on the subscription is served, and a malformed one is
// dropped without taking the loop — or the watched folder — down with it.
func TestWatchWriteRequestsWritesAndSurvivesBadRequests(t *testing.T) {
	f := testDir(t)
	s := newServer("127.0.0.1:1")

	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicWriteRequest, Payload: []byte(`not json`)},
		{Id: "e2", Topic: topicWriteRequest, Payload: []byte(`{"path":"../escape.txt","content":"nope"}`)},
		{Id: "e3", Topic: topicWriteRequest, Payload: []byte(`{"path":"notes/one.txt","content":"first"}`)},
		{Id: "e4", Topic: topicWriteRequest, Payload: nil},
		{Id: "e5", Topic: topicWriteRequest, Payload: []byte(`{"path":"notes/two.txt","content":"second"}`)},
	}}

	s.watchWriteRequests(context.Background(), stream, f)

	if got := readFile(t, filepath.Join(f.Root(), "notes", "one.txt")); got != "first" {
		t.Errorf("notes/one.txt = %q", got)
	}
	// The request after the malformed ones was still served: one bad publisher
	// must not stop the module.
	if got := readFile(t, filepath.Join(f.Root(), "notes", "two.txt")); got != "second" {
		t.Errorf("notes/two.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.Root()), "escape.txt")); err == nil {
		t.Fatal("a file was written outside the watched folder")
	}
	assertNoTempFiles(t, f.Root())
}

// Serving a write request must leave the change unannounced, or a rule that
// answers file_changed with a write_request runs forever.
func TestWatchWriteRequestsRecordsTheWriteBeforeMakingIt(t *testing.T) {
	f := testDir(t)
	s := newServer("127.0.0.1:1")

	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicWriteRequest, Payload: []byte(`{"path":"todo.txt","content":"ours"}`)},
	}}
	s.watchWriteRequests(context.Background(), stream, f)

	hash, _, ok := f.Hash("todo.txt")
	if !ok {
		t.Fatal("the file was not written")
	}
	if !s.guard.IsOwnWrite("todo.txt", hash) {
		t.Error("the write was not recorded, so its change event would be announced")
	}
}

// mustDir opens a Dir at an existing path, for a test that has already made the
// folder and only needs the handle.
func mustDir(t *testing.T, path string) *folderkit.Dir {
	t.Helper()
	d, err := folderkit.Open(path, "NEXUSCORE_TEST_PATH", nouns)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// envMap turns a fixed map into the getenv function openFolder takes, so a test
// can supply configuration without mutating the process environment.
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// readFile reads a file the test just caused to be written.
func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// assertNoTempFiles fails if an atomic write left its scratch file behind. The
// write itself lives in folderkit now; that this module's temp prefix is the
// one it passes, and that nothing is left over, is still this module's to check.
func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(filepath.Base(p), tempPrefix) {
			t.Errorf("a temporary file was left behind: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}
