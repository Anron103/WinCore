package obsidian

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
	"nexuscore/proto/modulekit/folderkit"
)

// defaultModuleID is the id this binary assumes when Core did not name one:
// the historical compile-time constant, kept so a deployment that predates
// NEXUSCORE_MODULE_ID, or a hand-started process, behaves exactly as before.
const defaultModuleID = "obsidian"

// moduleID is the id Core registered *this process* under. Core scopes the
// module's events, records and secrets to it, so it has to be the configured
// name and not a constant: two instances of this binary are two different
// modules, and each must publish into its own namespace. KB-45, and the
// resolution now lives in one place for every module (KB-20).
var moduleID = modulekit.ModuleID(defaultModuleID)

// publishTimeout bounds publishing one change back to Core. Stop waits for the
// watch loop, so this is also the longest a single stuck publish can hold
// shutdown up.
const publishTimeout = 10 * time.Second

// server implements modulev1.ModuleServiceServer for the Obsidian module.
//
// Everything Start acquires is held here and released by Stop: the connection
// back to Core, the filesystem watcher, the subscription, and the two
// goroutines they feed. Nothing here panics — a Start failure is returned as an
// error, which Manager isolates from the rest of Core (see core module.go
// StartAll), and a failure while running is logged and skipped rather than
// taken out on the vault.
type server struct {
	modulev1.UnimplementedModuleServiceServer

	coreAddr string

	// getenv reads the non-secret configuration. A field so tests can set it
	// without mutating the process environment.
	getenv func(string) string

	// guard is what keeps this module from announcing its own writes. It
	// belongs to the process rather than to one Start, so it is created with
	// the server and is never nil.
	guard *folderkit.WriteGuard

	// mu guards the lifecycle fields below; only Start and Stop take it. The
	// goroutines Start launches deliberately capture what they need as locals,
	// so they never contend with Stop and cannot deadlock it.
	mu      sync.Mutex
	conn    *grpc.ClientConn
	watcher *vaultWatcher
	cancel  context.CancelFunc
	run     runState

	// watching and vault are the two halves of "can this module still do its
	// job", which is what HealthCheck reports: the watch loop is running, and
	// the vault folder is still there. Neither alone is the truth — a loop
	// watching a folder that has been unmounted is running and will never see
	// anything again.
	//
	// vault is a pointer rather than a flag because accessibility is checked
	// live, at the moment HealthCheck is asked. It is one stat: unlike the
	// modules whose outside dependency is a network service, this one can
	// afford to look rather than remember.
	watching atomic.Bool

	// claimed says this module holds the folder's owner marker, so teardown
	// releases it exactly once and never releases one it did not take.
	claimed atomic.Bool
	vault   atomic.Pointer[folderkit.Dir]
}

func newServer(coreAddr string) *server {
	return &server{
		coreAddr: coreAddr,
		getenv:   os.Getenv,
		guard:    folderkit.NewWriteGuard(folderkit.SelfWriteTTL),
	}
}

// runState tracks the in-flight work Stop has to wait for. The loops below run
// on their own goroutines, so a plain WaitGroup would race with Stop's Wait;
// enter reports false once stopping has begun, which both prevents the
// Add-after-Wait race and stops new work from starting during shutdown.
type runState struct {
	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
}

func (r *runState) enter() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return false
	}
	r.wg.Add(1)
	return true
}

func (r *runState) leave() { r.wg.Done() }

func (r *runState) beginStop() {
	r.mu.Lock()
	r.stopping = true
	r.mu.Unlock()
}

// reset re-arms the state for another Start after a Stop.
func (r *runState) reset() {
	r.mu.Lock()
	r.stopping = false
	r.mu.Unlock()
}

// Start brings the module up: find the vault, begin watching it, and begin
// serving write requests. It returns once all of that is in place — the
// long-running work is on this module's own goroutines, per the contract.
//
// A missing or unusable vault path is an ordinary failure, not an exceptional
// one: Start returns a clear error and does not retry. Whatever it had already
// brought up is torn down first, so a failed Start leaves nothing running.
func (s *server) Start(_ context.Context, _ *modulev1.StartRequest) (_ *modulev1.StartResponse, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn != nil {
		return nil, errors.New("obsidian: already started")
	}
	s.run.reset()

	defer func() {
		if err != nil {
			s.teardownLocked(context.Background())
		}
	}()

	// 1. The vault, first: it needs no network, so a misconfigured module fails
	//    before it costs anyone a round trip.
	v, err := openVault(s.getenv)
	if err != nil {
		return nil, err
	}

	//    And claim it, before anything is watched. Two folder modules pointed at
	//    one folder publish every save twice, each announces the other's writes,
	//    and a rule joining them is an unbounded loop the rule engine's chain
	//    bound cannot catch. docs/KNOWN_BUGS.md KB-9.
	if err := v.Claim(moduleID); err != nil {
		return nil, fmt.Errorf("obsidian: %w", err)
	}
	s.claimed.Store(true)

	// 2. Core: nowhere to publish without it, and no write requests to serve.
	conn, err := grpc.NewClient(s.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("obsidian: dial core: %w", err)
	}
	s.conn = conn
	core := modulev1.NewCoreServiceClient(conn)

	// This module reads no secret. A vault path is configuration, not a
	// credential, so there is deliberately no GetSecret call here.

	// 3. The watch itself, opened here rather than on the goroutine below, so
	//    that failing to watch is a Start error rather than a module that comes
	//    up and quietly reports nothing.
	watcher, err := newVaultWatcher(v)
	if err != nil {
		return nil, fmt.Errorf("obsidian: watch %q: %w", v.Root(), err)
	}
	s.watcher = watcher

	// The context this module's long-running work derives from is the module's
	// lifetime, not this RPC's — the RPC's is done as soon as Start returns.
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	// 4. The inbound half. Opened synchronously for the same reason as the
	//    watch.
	//
	//    What this does *not* buy: SubscribeEvents returns a stream as soon as
	//    the RPC is sent, so Core's handler may not have taken out the bus
	//    subscription yet when Start returns, and a write request published in
	//    that window reaches nobody. Core sends a readiness header once
	//    the subscription exists (grpcmodule.SubscribeReadyHeader, KB-11); the
	//    census below waits on it. Nothing else here needs to.
	stream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: topicWriteRequest})
	if err != nil {
		return nil, fmt.Errorf("obsidian: subscribe %s: %w", topicWriteRequest, err)
	}
	if !s.run.enter() {
		return nil, errors.New("obsidian: stopping")
	}
	go func() {
		defer s.run.leave()
		s.watchWriteRequests(runCtx, stream, v)
	}()

	// 4b. The read half. A second subscription rather than one wildcard over
	//     "module.<id>.*": that pattern would also deliver this module's own
	//     note_changed events back to it, and the handler would then have to
	//     re-decide which of its own topics to ignore. Two streams, two
	//     handlers, no dispatch.
	readStream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: topicReadRequest})
	if err != nil {
		return nil, fmt.Errorf("obsidian: subscribe %s: %w", topicReadRequest, err)
	}
	if !s.run.enter() {
		return nil, errors.New("obsidian: stopping")
	}
	go func() {
		defer s.run.leave()
		s.watchReadRequests(runCtx, readStream, core, v)
	}()

	// 4c. The census, if this instance was asked for one. It runs *before* the
	//     watch loop starts publishing, so a consumer sees what is already there
	//     ahead of anything that changes afterwards, and on its own goroutine so
	//     a large vault does not hold Start open. docs/ORDER_OF_WORK.md B3.
	//
	//     **It waits for the read subscription above to be live first.** A
	//     census is the one publish here that provokes an immediate reply — a
	//     consumer that reacts by asking this module to read a file back does so
	//     on the same microsecond, and the subscription taken out at 4b does not
	//     exist yet, because SubscribeEvents returns as soon as the RPC is
	//     *sent*. The request then reaches nobody and the census looks like it
	//     never fired. KB-11's readiness header is what makes the wait exact.
	//
	//     The same fix is in modules/notepadpp for the same reason, where the
	//     scenario engine is the consumer that provoked it. Here it is the
	//     symmetry being kept rather than a bug being chased: the two folder
	//     templates differ only in their topic names, and a startup order that
	//     is right in one and racy in the other is the kind of drift that gets
	//     found by whoever wires a consumer to this one next.
	if s.announceExisting() {
		if !s.run.enter() {
			return nil, errors.New("obsidian: stopping")
		}
		go func() {
			defer s.run.leave()
			if _, err := readStream.Header(); err != nil {
				log.Printf("obsidian: not announcing the vault's existing notes: waiting for the %s subscription failed: %v",
					topicReadRequest, err)
				return
			}
			s.announceExistingFiles(runCtx, core, v)
		}()
	}

	// 5. The outbound half: the watch loop.
	if !s.run.enter() {
		return nil, errors.New("obsidian: stopping")
	}
	s.vault.Store(v)
	s.watching.Store(true)
	go func() {
		defer s.run.leave()
		defer s.watching.Store(false)
		s.watchVault(runCtx, watcher, core, v)
	}()

	log.Printf("obsidian: started; watching %s (%d folders), publishing %s, serving %s and %s",
		v.Root(), len(watcher.dirs), topicChanged, topicWriteRequest, topicReadRequest)
	return &modulev1.StartResponse{}, nil
}

// watchVault is the outbound half: raw filesystem events in, one coalesced
// note_changed event per changed path out.
//
// Nothing in here is fatal. A watcher error, an unreadable file and a failed
// publish are all logged and stepped over, because the alternative — stopping —
// would leave a running module that reports nothing.
func (s *server) watchVault(ctx context.Context, vw *vaultWatcher, core modulev1.CoreServiceClient, v *folderkit.Dir) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-vw.w.Events:
			if !ok {
				return // the watcher was closed: Stop is running.
			}
			vw.handle(evt, time.Now())
		case err, ok := <-vw.w.Errors:
			if !ok {
				return
			}
			// An overflow is the one worth naming: it means changes happened
			// that we will never hear about, so a consumer's view of the vault
			// is incomplete until the next change to the same file.
			log.Printf("obsidian: watcher: %v", err)
		case now := <-ticker.C:
			s.publishChanges(ctx, core, v, vw.due(now))
			s.guard.Sweep()
		}
	}
}

// publishChanges turns coalesced changes into events on Core's bus, skipping
// the ones this module caused itself.
func (s *server) publishChanges(ctx context.Context, core modulev1.CoreServiceClient, v *folderkit.Dir, changes []noteChange) {
	for _, c := range changes {
		if ctx.Err() != nil {
			return // Stop is running.
		}
		payload := changed{Path: c.Path, Op: c.Op}
		if c.Op != opDeleted && c.Op != opRenamed {
			// The fingerprint is both a fact worth publishing and the thing the
			// guard compares against, so it is read once and used twice.
			if hash, size, ok := v.Hash(c.Path); ok {
				payload.Hash, payload.Size = hash, size
			}
			if s.guard.IsOwnWrite(c.Path, payload.Hash) {
				// We wrote this. Publishing it would announce our own write,
				// and any rule that answers note_changed with a write_request
				// would then run forever.
				continue
			}
		}
		s.publishChange(core, payload)
	}
}

// publishChange puts one change on Core's bus. The publish deliberately does
// not use the module's run context: a change observed just before Stop is still
// worth reporting, and Stop waits for it (the connection back to Core is closed
// last, after the drain, for exactly this reason).
func (s *server) publishChange(core modulev1.CoreServiceClient, change changed) {
	payload, err := json.Marshal(change)
	if err != nil {
		log.Printf("obsidian: encode change for %q: %v", change.Path, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if _, err := core.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: topicChanged, Payload: payload},
	}); err != nil {
		log.Printf("obsidian: publish %s for %q: %v", topicChanged, change.Path, err)
	}
}

// announceExisting reports whether this instance was asked to publish a census
// of what is already in its vault at Start.
//
// Off by default, and that is the honest default rather than a timid one: a
// vault with ten thousand files in it produces ten thousand events on every
// restart, through a bus that drops when a subscriber falls behind. The
// consumer that needs it — the scenario engine, whose rules live in a file —
// knows it needs it; nobody else should pay for it.
func (s *server) announceExisting() bool {
	v, _ := modulekit.SettingFrom(s.getenv, moduleID, defaultModuleID, settingAnnounceExisting)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// announceExistingFiles publishes one opExisting event per file already
// present. It stops at the first sign of shutdown: a census interrupted halfway
// is no worse than one that never ran, and both are better than a Stop that
// waits for a vault on a slow network share.
func (s *server) announceExistingFiles(ctx context.Context, core modulev1.CoreServiceClient, v *folderkit.Dir) {
	existing := v.WalkExisting()
	if len(existing) == 0 {
		return
	}
	log.Printf("obsidian: announcing %d file(s) already present as op=%s", len(existing), opExisting)
	for _, change := range existing {
		if ctx.Err() != nil {
			return
		}
		s.publishChange(core, change)
	}
}

// watchWriteRequests is the inbound half: it consumes the subscription until
// the module stops or Core closes the stream.
//
// One malformed or failed request is logged and dropped, and the loop goes on:
// a bad publisher must not take the vault watch down with it. Writes are
// serial, so two requests for the same path cannot interleave and produce a
// half-and-half note.
func (s *server) watchWriteRequests(ctx context.Context, stream modulev1.CoreService_SubscribeEventsClient, v *folderkit.Dir) {
	for {
		evt, err := stream.Recv()
		if err != nil {
			// A cancelled context is this module stopping, not a fault.
			if ctx.Err() == nil {
				log.Printf("obsidian: %s subscription ended: %v", topicWriteRequest, err)
			}
			return
		}
		req, err := v.ParseWriteRequest(evt.GetPayload())
		if err != nil {
			log.Printf("obsidian: dropping event %s: %v", evt.GetId(), err)
			continue
		}
		if err := s.writeNote(v, req); err != nil {
			log.Printf("obsidian: %v", err)
		}
		if ctx.Err() != nil {
			return // Stop is running; the write above was allowed to finish.
		}
	}
}

// watchReadRequests is the read half: every request gets exactly one
// read_result, including the ones that fail.
//
// Answering a failure is not politeness. A consumer waiting on read_result has
// no other way to tell "this note could not be read" from "this module is not
// running", and the difference decides whether it retries or gives up. The
// error goes in the payload; the loop goes on.
func (s *server) watchReadRequests(ctx context.Context, stream modulev1.CoreService_SubscribeEventsClient, core modulev1.CoreServiceClient, v *folderkit.Dir) {
	for {
		evt, err := stream.Recv()
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("obsidian: %s subscription ended: %v", topicReadRequest, err)
			}
			return
		}
		req, err := v.ParseReadRequest(evt.GetPayload())
		if err != nil {
			// Nothing to answer *about*: without a usable path there is no
			// correlation a consumer could match this to beyond the event id,
			// and a result with no path is a payload no rule can forward.
			log.Printf("obsidian: dropping event %s: %v", evt.GetId(), err)
			continue
		}
		out := readResult{Path: req.Path, EventID: evt.GetId()}
		if content, err := v.Read(req.Path); err != nil {
			out.Error = err.Error()
			log.Printf("obsidian: read request for %q: %v", req.Path, err)
		} else {
			out.Content = content
		}
		s.publishReadResult(core, out)
		if ctx.Err() != nil {
			return // Stop is running; the answer above was allowed to finish.
		}
	}
}

// publishReadResult puts one answer on Core's bus. Like publishChange it does
// not use the module's run context: an answer to a request already accepted is
// worth delivering even as Stop begins.
func (s *server) publishReadResult(core modulev1.CoreServiceClient, res readResult) {
	payload, err := json.Marshal(res)
	if err != nil {
		log.Printf("obsidian: encode read result for %q: %v", res.Path, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if _, err := core.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: topicReadResult, Payload: payload},
	}); err != nil {
		log.Printf("obsidian: publish %s for %q: %v", topicReadResult, res.Path, err)
	}
}

// writeNote serves one write request: the note goes in, and the change it
// causes does not come back out as an event.
//
// The guard entry is recorded before the write, not after, so it cannot lose
// the race against the change event the write is about to produce. A write that
// then fails leaves a harmless entry behind, which expires on its own.
func (s *server) writeNote(v *folderkit.Dir, req writeRequest) error {
	// What actually lands on disk, which for an append is the existing note plus
	// the addition. The guard is fingerprinted on *that*, not on req.Content, or
	// an appended line would be announced as somebody else's edit.
	content, err := v.ContentFor(req)
	if err != nil {
		return fmt.Errorf("write request for %q: %w", req.Path, err)
	}
	s.guard.Record(req.Path, folderkit.HashBytes([]byte(content)))
	if _, err := v.Write(req.Path, content, tempPrefix, tempSuffix); err != nil {
		return fmt.Errorf("write request for %q: %w", req.Path, err)
	}
	if req.Append {
		log.Printf("obsidian: appended %d bytes to %q (now %d)", len(req.Content), req.Path, len(content))
	} else {
		log.Printf("obsidian: wrote %q (%d bytes)", req.Path, len(content))
	}
	return nil
}

// Stop releases everything Start acquired and returns only once the module is
// fully stopped: no watch, no subscription, and no goroutine of this module's
// still running.
func (s *server) Stop(ctx context.Context, _ *modulev1.StopRequest) (*modulev1.StopResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teardownLocked(ctx)
	return &modulev1.StopResponse{}, nil
}

// teardownLocked is the single unwind path, shared by Stop and by Start's
// failure cleanup. It is safe with only some fields set, and safe to call
// twice. Caller holds s.mu.
func (s *server) teardownLocked(context.Context) {
	// Refuse new work first, so nothing can be added while we drain.
	s.run.beginStop()

	// Cancelling the run context ends both loops; closing the watcher releases
	// the OS handles they were reading from.
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.watcher != nil {
		if err := s.watcher.close(); err != nil {
			log.Printf("obsidian: close watcher: %v", err)
		}
		s.watcher = nil
	}
	s.watching.Store(false)
	// Give the folder up, so the next start — or the other module — is not
	// refused by a claim nobody holds. A claim left behind by a crash is
	// reclaimed anyway; this is the orderly path.
	if s.claimed.Swap(false) {
		if d := s.vault.Load(); d != nil {
			d.Release(moduleID)
		}
	}
	s.vault.Store(nil)

	// Only now wait: a change observed just before the cancel is still
	// publishing, and it needs the Core connection to still be open to finish.
	s.run.wg.Wait()

	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// HealthCheck reports whether this module can currently do its job — the watch
// loop is running *and* the vault folder is still reachable — which is its
// actual ability to notice a note changing, not merely whether the process is
// alive.
func (s *server) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	v := s.vault.Load()
	return &modulev1.HealthCheckResponse{Healthy: s.watching.Load() && v != nil && v.Accessible()}, nil
}
