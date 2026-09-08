// Command notepadppcheck is the end-to-end verification for the Notepad++
// module. Like discordcheck, telegramcheck, aicheck and obsidiancheck, it
// stands up Core's real infrastructure — the event bus, an in-memory store, and
// a real (file-backed) secrets store — registers the module through
// grpcmodule.New via module.Manager, and drives it across the process boundary
// over the proto contract.
//
// Like obsidiancheck, and unlike the three network ones, it has no live half to
// opt into and needs none: the outside dependency here is the filesystem, so a
// temporary folder is the real thing rather than a stand-in. Notepad++ itself is
// never involved — at this tier the module is deliberately a plain folder
// watcher, so what it watches for is a file changing, not an editor doing it.
// Everything below runs offline, always, and nothing self-skips.
//
// What it proves:
//
//   - HealthCheck reports unhealthy before Start, because the module answers
//     about its ability to notice a change, not about its process being up;
//   - a missing folder path, and one that is not a folder, are each ordinary,
//     clearly-reported Start failures naming what is wrong, which Manager
//     isolates: the module is reported failed and the rest of Core keeps
//     running;
//   - a change made in the watched folder by anything else becomes a
//     "module.notepadpp.file_changed" event on Core's real bus *and* in the
//     store, with the folder-relative path and the file's fingerprint — in the
//     root, and in a folder created after Start, which is the recursive watch
//     being maintained;
//   - a "module.notepadpp.write_request" event writes the file, atomically,
//     leaving no temp file behind;
//   - and publishes *nothing* back for it. This is the loop the module must not
//     close: announcing its own write would make any rule that answers a
//     file_changed with a write_request run forever;
//   - while an edit made to that same file afterwards *is* announced, so the
//     guard suppresses our write rather than the file;
//   - a write request naming a path outside the watched folder writes nothing,
//     anywhere, and the module keeps serving the requests after it;
//   - HealthCheck goes unhealthy when the watched folder disappears underneath
//     the running module;
//   - Stop is clean, leaving no module process behind, and no secret was read
//     at any point — a folder path is configuration, not a credential, and this
//     is the second NexusCore module with none.
//
// It is a proof harness, not part of Core. Point -notepadpp at the built module
// binary.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/grpcmodule"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

const (
	moduleID          = "notepadpp"
	topicFileChanged  = "module." + moduleID + ".file_changed"
	topicWriteRequest = "module." + moduleID + ".write_request"

	// The module's own non-secret configuration, handed over at spawn time.
	// grpcmodule spawns with os.Environ(), so setting it here is what a
	// deployment does by setting it on Core.
	envFolderPath = "NEXUSCORE_NOTEPADPP_FOLDER_PATH"

	// The two variables grpcmodule sets when it spawns a module.
	// checkHealthBeforeStart spawns the binary itself, so it sets them the
	// same way.
	envModuleAddr = "NEXUSCORE_MODULE_ADDR"
	envCoreAddr   = "NEXUSCORE_CORE_ADDR"

	// tempPrefix is the module's scratch-file prefix. The harness knows it so
	// it can prove none was left behind.
	tempPrefix = ".nexuscore-notepadpp-"
)

// changeTimeout bounds how long a change is waited for. The module coalesces a
// burst of filesystem events into one, so a change is deliberately not instant;
// this is many times that window, because the thing being tested is that the
// event arrives, not how fast.
const changeTimeout = 30 * time.Second

// quietWindow is how long "nothing was published" is watched for. It has to
// comfortably exceed the module's debounce, or the check would pass by being
// impatient.
const quietWindow = 4 * time.Second

func main() {
	bin := flag.String("core", "", "path to the built nexuscore binary; the module runs as `nexuscore module notepadpp`")
	flag.Parse()
	if *bin == "" {
		fmt.Fprintln(os.Stderr, "notepadppcheck: -core <binary> is required")
		os.Exit(2)
	}

	if err := run(*bin); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: notepadpp module honours the contract (health before start, watch loop, atomic writes, no self-echo, clean stop)")
}

func run(bin string) error {
	if err := checkHealthBeforeStart(bin); err != nil {
		return fmt.Errorf("health-before-start check: %w", err)
	}
	if err := checkBadConfig(bin); err != nil {
		return fmt.Errorf("bad-configuration check: %w", err)
	}
	if err := checkRoundTrip(bin); err != nil {
		return fmt.Errorf("round-trip check: %w", err)
	}
	return nil
}

// checkHealthBeforeStart runs the module binary on its own — no Core, no
// watched folder — and asks it the one question that needs neither: can it
// notice a file changing? It must answer no. A module that reports healthy
// merely because its process is up would make a health poll worthless, which is
// the whole point of the RPC.
func checkHealthBeforeStart(bin string) error {
	addr, err := freeAddr()
	if err != nil {
		return fmt.Errorf("pick module address: %w", err)
	}

	cmd := exec.Command(bin, "module", "notepadpp")
	cmd.Env = append(os.Environ(),
		envModuleAddr+"="+addr,
		// Never dialled: the module only connects to Core in Start, and Start
		// is deliberately not called here.
		envCoreAddr+"=127.0.0.1:1",
	)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn %s: %w", bin, err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	healthy, err := healthAt(addr, 15*time.Second)
	if err != nil {
		return fmt.Errorf("HealthCheck: %w", err)
	}
	if healthy {
		return errors.New("HealthCheck reports healthy before Start; it must reflect the ability to notice a change, not process liveness")
	}

	// And Stop without a Start must be a clean no-op over the wire too, since
	// Manager calls StopAll unconditionally.
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := modulev1.NewModuleServiceClient(conn).Stop(ctx, &modulev1.StopRequest{}); err != nil {
		return fmt.Errorf("Stop before Start: %w", err)
	}
	fmt.Println("no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op")
	return nil
}

// checkBadConfig: with no folder path, and with a path that is not a folder,
// Start must fail with a message naming what is wrong. The module deliberately
// has no default, because guessing at a folder and watching the wrong one is
// worse than refusing to start.
func checkBadConfig(bin string) error {
	notAFolder := filepath.Join(os.TempDir(), fmt.Sprintf("notepadppcheck-not-a-folder-%d.txt", os.Getpid()))
	if err := os.WriteFile(notAFolder, []byte("I am a file, not a folder"), 0o644); err != nil {
		return fmt.Errorf("create the not-a-folder fixture: %w", err)
	}
	defer os.Remove(notAFolder)

	for _, tc := range []struct{ name, path, want string }{
		{"unset", "", envFolderPath},
		{"not a folder", notAFolder, "not a directory"},
	} {
		if err := checkOneBadConfig(bin, tc.path, tc.want); err != nil {
			return fmt.Errorf("%s: %w", tc.name, err)
		}
	}
	fmt.Printf("no-config:   Start failed cleanly for a missing and an unusable %s, module status=%s\n",
		envFolderPath, module.StatusFailed)
	return nil
}

// checkOneBadConfig stands up Core with one broken folder setting and requires
// the failure to be ordinary: reported, named, isolated, and survivable.
func checkOneBadConfig(bin, folderPath, want string) error {
	if folderPath == "" {
		os.Unsetenv(envFolderPath)
	} else {
		os.Setenv(envFolderPath, folderPath)
	}

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.close()

	if err := h.mgr.StartAll(context.Background()); err == nil {
		return errors.New("StartAll succeeded; it should have failed")
	}
	info, ok := h.moduleInfo()
	if !ok {
		return errors.New("module is not registered with the Manager")
	}
	if info.Status != module.StatusFailed {
		return fmt.Errorf("module status = %s, want %s", info.Status, module.StatusFailed)
	}
	if !strings.Contains(info.Error, want) {
		return fmt.Errorf("reported error does not mention %q: %s", want, info.Error)
	}
	if err := h.coreStillWorks(); err != nil {
		return err
	}
	// And Stop after a failed Start is a no-op, not a second failure.
	if err := h.mgr.StopAll(context.Background()); err != nil {
		return fmt.Errorf("StopAll after a failed Start: %w", err)
	}
	return nil
}

// checkRoundTrip is the whole of Plan H in one pass: a real folder, a real
// watch, and both directions of the contract driven over Core's real bus.
func checkRoundTrip(bin string) error {
	watchDir, err := os.MkdirTemp("", "notepadppcheck-folder")
	if err != nil {
		return fmt.Errorf("create the test folder: %w", err)
	}
	defer os.RemoveAll(watchDir)
	os.Setenv(envFolderPath, watchDir)

	// A file that exists before the module starts, so the initial walk has
	// something to find.
	if err := os.WriteFile(filepath.Join(watchDir, "readme.txt"), []byte("hello\r\n"), 0o644); err != nil {
		return fmt.Errorf("seed the folder: %w", err)
	}

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.close()

	if err := h.mgr.StartAll(context.Background()); err != nil {
		return fmt.Errorf("StartAll with a configured folder: %w", err)
	}
	if healthy, err := h.health(); err != nil {
		return fmt.Errorf("HealthCheck: %w", err)
	} else if !healthy {
		return errors.New("HealthCheck reports unhealthy while watching a folder that exists")
	}

	sub := h.bus.Subscribe(topicFileChanged)
	defer h.bus.Unsubscribe(sub)

	// 1. A change made by anything else — which is the whole outbound half.
	//    Notepad++ is not running here; it does not need to be, because at this
	//    tier the module watches folders rather than the editor.
	const edited = "hello\r\nedited by someone else\r\n"
	if err := os.WriteFile(filepath.Join(watchDir, "readme.txt"), []byte(edited), 0o644); err != nil {
		return err
	}
	change, evt, err := awaitChange(sub, "readme.txt", changeTimeout)
	if err != nil {
		return err
	}
	if change.Hash != sha256Hex(edited) {
		return fmt.Errorf("file_changed hash = %q, want the file's fingerprint", change.Hash)
	}
	if change.Size != int64(len(edited)) {
		return fmt.Errorf("file_changed size = %d, want %d", change.Size, len(edited))
	}
	// Core assigns the source from the identity it gave the module, never from
	// anything the module sent.
	if evt.Source != moduleID {
		return fmt.Errorf("file_changed source = %q, want %q", evt.Source, moduleID)
	}
	if err := h.eventInStore(evt.ID); err != nil {
		return err
	}
	fmt.Printf("watch:       an external edit became %s on the bus and in the store (op=%s)\n",
		topicFileChanged, change.Op)

	// 2. A folder created after Start. fsnotify watches one directory at a
	//    time, so this is the recursive watch being maintained rather than
	//    established once.
	if err := os.MkdirAll(filepath.Join(watchDir, "projects", "alpha"), 0o755); err != nil {
		return err
	}
	// Give the module a moment to notice the folder before writing into it;
	// without the watch, the file below produces nothing at all.
	time.Sleep(500 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(watchDir, "projects", "alpha", "plan.txt"), []byte("deep file"), 0o644); err != nil {
		return err
	}
	if _, _, err := awaitChange(sub, "projects/alpha/plan.txt", changeTimeout); err != nil {
		return fmt.Errorf("a file in a folder created after Start: %w", err)
	}
	fmt.Println("subfolder:   a folder created after Start is watched too")

	// 3. The inbound half: a write request writes the file — and publishes
	//    nothing back for it.
	const written = "from the bus\r\nwritten by the module\r\n"
	target := filepath.Join(watchDir, "notes", "from-bus.txt")
	if err := h.requestWriteAndAwaitFile("notes/from-bus.txt", written, target); err != nil {
		return err
	}
	if got := readFile(target); got != written {
		return fmt.Errorf("written file = %q, want the requested content", got)
	}
	if err := noTempFilesUnder(watchDir); err != nil {
		return err
	}
	if err := expectNoChange(sub, "notes/from-bus.txt", quietWindow); err != nil {
		return err
	}
	fmt.Println("write:       a write_request wrote the file atomically and published nothing back")

	// 4. But an edit to that same file afterwards is somebody else's — someone
	//    saving it from Notepad++ — and is announced. The guard has to suppress
	//    our write, not the file.
	const editedAfter = "from the bus\r\nedited by the user afterwards\r\n"
	if err := os.WriteFile(target, []byte(editedAfter), 0o644); err != nil {
		return err
	}
	if _, _, err := awaitChange(sub, "notes/from-bus.txt", changeTimeout); err != nil {
		return fmt.Errorf("an edit to a file the module wrote: %w", err)
	}
	fmt.Println("no-echo:     the guard suppressed our own write, not the file")

	// 5. A request that names a path outside the watched folder writes nothing,
	//    anywhere — and the module keeps serving what comes after it.
	escape := filepath.Join(filepath.Dir(watchDir), "notepadppcheck-escaped.txt")
	defer os.Remove(escape)
	h.publishWriteRequest("../notepadppcheck-escaped.txt", "should never exist")
	if err := h.requestWriteAndAwaitFile("notes/after-escape.txt", "still serving",
		filepath.Join(watchDir, "notes", "after-escape.txt")); err != nil {
		return fmt.Errorf("after a refused write request: %w", err)
	}
	if _, err := os.Stat(escape); err == nil {
		return fmt.Errorf("a write request escaped the watched folder and created %s", escape)
	}
	fmt.Println("containment: a request naming a path outside the folder wrote nothing, module still serving")

	// 6. The folder going away underneath a running module is exactly what a
	//    health probe exists to catch: the loop is still running, and there is
	//    nothing left to watch.
	if err := os.RemoveAll(watchDir); err != nil {
		return fmt.Errorf("remove the watched folder: %w", err)
	}
	healthy, err := h.health()
	if err != nil {
		return fmt.Errorf("HealthCheck after the folder was removed: %w", err)
	}
	if healthy {
		return errors.New("HealthCheck still reports healthy after the watched folder was removed")
	}
	fmt.Println("folder-gone: HealthCheck went unhealthy when the watched folder disappeared")

	if err := h.coreStillWorks(); err != nil {
		return err
	}
	// StopAll is the whole of the claim that nothing is left behind: it calls
	// the module's Stop over the wire and then Proxy.teardown, which waits for
	// the process and kills it after 3s. A module whose Stop does not return
	// hangs here, which is the failure this asserts against — the same way
	// discordcheck, telegramcheck, aicheck and obsidiancheck assert it.
	if err := h.mgr.StopAll(context.Background()); err != nil {
		return fmt.Errorf("StopAll: %w", err)
	}
	// And it never asked Core for a secret: a folder path is configuration, not
	// a credential.
	if n := h.secrets.reads(); n != 0 {
		return fmt.Errorf("the module read %d secret(s); it has no credential and must read none", n)
	}
	fmt.Println("clean-stop:  Stop left no module process behind, and no secret was ever read")
	return nil
}

// fileChanged mirrors the module's published payload. It is redeclared here
// rather than imported because the module is a separate Go module with its own
// go.mod — which is the point of the boundary — so this harness reads the event
// exactly as any other consumer would: from the documented JSON shape.
type fileChanged struct {
	Path string `json:"path"`
	Op   string `json:"op"`
	Size int64  `json:"size"`
	Hash string `json:"hash"`
}

// awaitChange waits for a file_changed event about one path, ignoring events
// about any other — more than one file in a folder can change at a time.
func awaitChange(sub eventbus.Subscription, path string, timeout time.Duration) (fileChanged, eventbus.Event, error) {
	deadline := time.After(timeout)
	for {
		select {
		case evt := <-sub.C():
			change, err := decodeChange(evt)
			if err != nil {
				return fileChanged{}, evt, err
			}
			if change.Path != path {
				continue
			}
			return change, evt, nil
		case <-deadline:
			return fileChanged{}, eventbus.Event{},
				fmt.Errorf("no %s event for %q within %s", topicFileChanged, path, timeout)
		}
	}
}

// expectNoChange fails if a file_changed event arrives for path within the
// window. This is the self-write guard: the module wrote this file, and a
// module that announces its own writes turns any file-driven rule into a loop.
func expectNoChange(sub eventbus.Subscription, path string, window time.Duration) error {
	deadline := time.After(window)
	for {
		select {
		case evt := <-sub.C():
			change, err := decodeChange(evt)
			if err != nil {
				return err
			}
			if change.Path == path {
				return fmt.Errorf("the module published %s for %q, which it wrote itself", topicFileChanged, path)
			}
		case <-deadline:
			return nil
		}
	}
}

func decodeChange(evt eventbus.Event) (fileChanged, error) {
	var change fileChanged
	if err := json.Unmarshal(evt.Payload, &change); err != nil {
		return fileChanged{}, fmt.Errorf("decode %s payload: %w", topicFileChanged, err)
	}
	return change, nil
}

// harness is Core's real infrastructure plus one registered Notepad++ module.
type harness struct {
	bus     *eventbus.Bus
	store   *memstore.Store
	secrets *countingSecrets
	mgr     *module.Manager
	addr    string
	tmpDir  string
}

func newHarness(bin string) (*harness, error) {
	tmpDir, err := os.MkdirTemp("", "notepadppcheck")
	if err != nil {
		return nil, fmt.Errorf("temp dir: %w", err)
	}

	// A real Core secrets backend, forced to the file store so this needs no
	// OS keyring — the same choice a headless server makes. This module reads
	// nothing from it, which is itself asserted at the end of checkRoundTrip;
	// it is here because Core's Deps has one and the harness stands up Core as
	// it really is.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		os.RemoveAll(tmpDir)
		return nil, err
	}
	os.Setenv(secrets.EnvSecretsKey, base64.StdEncoding.EncodeToString(key))
	secretStore, err := secrets.New(context.Background(), secrets.Config{
		ForceFile: true,
		FilePath:  filepath.Join(tmpDir, "secrets.enc"),
	})
	if err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("secrets backend: %w", err)
	}
	counting := &countingSecrets{Store: secretStore}

	bus := eventbus.New(0)
	st := memstore.New()
	mgr := module.NewManager(module.Deps{
		Bus:     bus,
		Store:   st,
		Secrets: counting,
		// Quiet: a failed Start is an expected outcome here, and the module's
		// own stderr would otherwise be interleaved with results.
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	addr, err := freeAddr()
	if err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("pick module address: %w", err)
	}
	proxy := grpcmodule.New(grpcmodule.Config{
		Name:        moduleID,
		ModuleAddr:  addr,
		Command:     []string{bin, "module", "notepadpp"},
		DialTimeout: 30 * time.Second,
	})
	if err := mgr.Register(proxy); err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("register: %w", err)
	}

	return &harness{bus: bus, store: st, secrets: counting, mgr: mgr, addr: addr, tmpDir: tmpDir}, nil
}

func (h *harness) close() {
	_ = h.mgr.StopAll(context.Background())
	os.RemoveAll(h.tmpDir)
}

func (h *harness) moduleInfo() (module.Info, bool) {
	for _, info := range h.mgr.List() {
		if info.Name == moduleID {
			return info, true
		}
	}
	return module.Info{}, false
}

// publishWriteRequest drives the module the way any other part of the system
// would: an event on Core's real bus, which reaches the module over its
// subscription.
func (h *harness) publishWriteRequest(path, content string) {
	payload, _ := json.Marshal(map[string]string{"path": path, "content": content})
	h.bus.Publish(context.Background(), eventbus.Event{
		ID:        fmt.Sprintf("notepadppcheck-write-%d", time.Now().UnixNano()),
		Topic:     topicWriteRequest,
		Source:    "notepadppcheck",
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	})
}

// requestWriteAndAwaitFile publishes one write request and waits for the file
// to appear, republishing while it has not.
//
// The republish is not politeness, it is working around a real gap: a module's
// CoreService.SubscribeEvents call returns a stream to the module as soon as the
// RPC is *sent*, so the module's Start can return before Core's handler has
// actually taken out the bus subscription. A request published in that window is
// delivered to nobody. Microseconds in practice, but this harness publishes soon
// after StartAll, which is precisely the window — and a repeat writes byte-
// identical content, so a duplicate delivery is a no-op rather than a second,
// different file.
//
// Core does signal readiness — SubscribeEvents sends a header once the bus
// subscription exists (grpcmodule.SubscribeReadyHeader, KB-11) — but that is
// the *module's* stream, and this harness is a different process. The loop goes
// when a module waits on the header for the subscription its requests arrive
// on. None does: obsidian and notepadpp wait on it only for the census, on
// their read stream, and ai does not wait at all.
func (h *harness) requestWriteAndAwaitFile(path, content, target string) error {
	const republishEvery = 2 * time.Second

	deadline := time.Now().Add(changeTimeout)
	h.publishWriteRequest(path, content)
	lastPublish := time.Now()
	for {
		if readFile(target) == content {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s was not written within %s of the %s event",
				path, changeTimeout, topicWriteRequest)
		}
		if time.Since(lastPublish) >= republishEvery {
			h.publishWriteRequest(path, content)
			lastPublish = time.Now()
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// eventInStore confirms the module's event was persisted as well as delivered —
// Core's PublishEvent does both, and a consumer that reads GET /api/v1/events
// has to find it there.
func (h *harness) eventInStore(id string) error {
	events, err := h.store.ListEvents(context.Background(), 0)
	if err != nil {
		return fmt.Errorf("list stored events: %w", err)
	}
	for _, e := range events {
		if e.ID == id {
			return nil
		}
	}
	return fmt.Errorf("event %s reached the bus but not the store", id)
}

// coreStillWorks confirms a module's failure left Core itself intact: the bus
// still delivers and the store still records.
func (h *harness) coreStillWorks() error {
	sub := h.bus.Subscribe("check.*")
	defer h.bus.Unsubscribe(sub)

	evt := eventbus.Event{ID: "check-1", Topic: "check.alive", Source: "notepadppcheck", CreatedAt: time.Now().UTC()}
	h.bus.Publish(context.Background(), evt)
	select {
	case got := <-sub.C():
		if got.ID != evt.ID {
			return fmt.Errorf("bus delivered %q, want %q", got.ID, evt.ID)
		}
	case <-time.After(3 * time.Second):
		return errors.New("event bus stopped delivering after the module failed")
	}
	return nil
}

// health calls the module's own ModuleService.HealthCheck directly, which is the
// RPC Core exposes no other way to reach from here.
func (h *harness) health() (bool, error) { return healthAt(h.addr, 5*time.Second) }

// countingSecrets is Core's real secrets store with a tally of reads, so the
// claim that this module needs no credential is checked rather than asserted.
type countingSecrets struct {
	secrets.Store
	gets atomic.Int32
}

func (c *countingSecrets) Get(ctx context.Context, key string) (string, error) {
	c.gets.Add(1)
	return c.Store.Get(ctx, key)
}

func (c *countingSecrets) reads() int { return int(c.gets.Load()) }

// healthAt asks a module at addr whether it is healthy, retrying until timeout
// so it can also be used on a module process that is still coming up.
func healthAt(addr string, timeout time.Duration) (bool, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return false, err
	}
	defer conn.Close()

	client := modulev1.NewModuleServiceClient(conn)
	deadline := time.Now().Add(timeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resp, err := client.HealthCheck(ctx, &modulev1.HealthCheckRequest{})
		cancel()
		if err == nil {
			return resp.GetHealthy(), nil
		}
		if time.Now().After(deadline) {
			return false, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// freeAddr returns a currently-free 127.0.0.1 address for the module to listen
// on. Small TOCTOU window, fine for a local proof harness.
func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

// noTempFilesUnder fails if an atomic write left its scratch file behind. One
// that survived would show up in the watched folder as a file of its own.
func noTempFilesUnder(root string) error {
	return filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(filepath.Base(p), tempPrefix) {
			return fmt.Errorf("an atomic write left %s behind", p)
		}
		return nil
	})
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// sha256Hex is the module's published fingerprint, computed independently here
// so the check is that the module reported the right hash rather than that it
// reported one.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
