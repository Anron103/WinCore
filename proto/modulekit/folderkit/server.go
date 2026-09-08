package folderkit

import (
	"context"
	"encoding/json"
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
)

// publishTimeout bounds publishing one change back to Core. Stop waits for the
// watch loop, so this is also the longest a single stuck publish can hold
// shutdown up.
const publishTimeout = 10 * time.Second

// settingAnnounceExisting asks this instance to publish a census of what is
// already in the folder at Start: NEXUSCORE_<THIS INSTANCE>_ANNOUNCE_EXISTING.
const settingAnnounceExisting = "announce_existing"

// Spec is everything that differs between one folder module and another.
//
// It is a short list on purpose. modules/obsidian and modules/notepadpp were
// the same module typed twice — 568 and 569 lines differing by noun swaps — so
// what is genuinely theirs is a handful of strings: what they call the thing
// they watch, where its path is configured, and the verb in the topic they
// publish. Everything else, including the whole of Start's five phases, is
// below and shared.
type Spec struct {
	// DefaultID is the id this binary assumes when Core did not name one: the
	// historical compile-time constant, kept so a deployment that predates
	// NEXUSCORE_MODULE_ID behaves exactly as before.
	DefaultID string

	// Nouns is how this module names what it holds, so an error reads the way
	// its user thinks: "note"/"vault", "file"/"watched folder".
	Nouns Nouns

	// PathSetting is the per-instance settings key holding the folder path —
	// "vault_path", "folder_path" — which modulekit turns into
	// NEXUSCORE_<THIS INSTANCE>_<KEY>.
	PathSetting string

	// ChangedVerb is the verb in the topic this module publishes changes on:
	// "note_changed", "file_changed". It stays a per-module string rather than
	// becoming one shared name because rules are written against it, and
	// folding the two together would mean one module adopting the other's
	// vocabulary.
	ChangedVerb string

	// TempPrefix and TempSuffix name the scratch file an atomic write goes
	// through. The leading dot is load-bearing: hidden entries are not watched,
	// so the temp file never produces an event of its own.
	TempPrefix string
	TempSuffix string
}

// Server implements modulev1.ModuleServiceServer for a folder module: it
// watches a folder and publishes every change inside it, serves write and read
// requests against that folder, and refuses to share it with a second watcher.
//
// Everything Start acquires is held here and released by Stop: the connection
// back to Core, the filesystem watcher, both subscriptions, and the goroutines
// they feed. Nothing here panics — a Start failure is returned as an error,
// which Core's module.Manager isolates from the rest of Core, and a failure
// while running is logged and skipped rather than taken out on the folder.
type Server struct {
	modulev1.UnimplementedModuleServiceServer

	spec     Spec
	moduleID string
	coreAddr string

	// The four topics this module owns, all in the "module.<module id>."
	// namespace Core requires of anything a module publishes.
	//
	// read_request and read_result exist because ChangedVerb announces that
	// something changed and deliberately cannot say what is in it — a size and
	// a hash, so saving a large file does not put its bytes on the bus and into
	// the event store for every subscriber. Something that wants the contents
	// has to ask, and these two are the asking. docs/SCENARIO_SPEC.md §5.
	topicChanged      string
	topicWriteRequest string
	topicReadRequest  string
	topicReadResult   string

	// getenv reads the non-secret configuration. A field so tests can set it
	// without mutating the process environment.
	getenv func(string) string

	// guard is what keeps this module from announcing its own writes. It
	// belongs to the process rather than to one Start, so it is created with
	// the Server and is never nil.
	guard *WriteGuard

	// mu guards the lifecycle fields below; only Start and Stop take it. The
	// goroutines Start launches deliberately capture what they need as locals,
	// so they never contend with Stop and cannot deadlock it.
	mu      sync.Mutex
	conn    *grpc.ClientConn
	watcher *Watcher
	cancel  context.CancelFunc
	run     modulekit.RunState

	// watching and dir are the two halves of "can this module still do its
	// job", which is what HealthCheck reports: the watch loop is running, and
	// the folder is still there. Neither alone is the truth — a loop watching a
	// folder that has been unmounted is running and will never see anything
	// again.
	//
	// dir is a pointer rather than a flag because accessibility is checked
	// live, at the moment HealthCheck is asked. It is one stat: unlike a module
	// whose outside dependency is a network service, this one can afford to
	// look rather than remember.
	watching atomic.Bool

	// claimed says this module holds the folder's owner marker, so teardown
	// releases it exactly once and never releases one it did not take.
	claimed atomic.Bool
	dir     atomic.Pointer[Dir]
}

// NewServer builds the module described by spec, talking to Core at coreAddr.
func NewServer(coreAddr string, spec Spec) *Server {
	id := modulekit.ModuleID(spec.DefaultID)
	return &Server{
		spec:              spec,
		moduleID:          id,
		coreAddr:          coreAddr,
		topicChanged:      "module." + id + "." + spec.ChangedVerb,
		topicWriteRequest: "module." + id + ".write_request",
		topicReadRequest:  "module." + id + ".read_request",
		topicReadResult:   "module." + id + ".read_result",
		getenv:            os.Getenv,
		guard:             NewWriteGuard(SelfWriteTTL),
	}
}

// ModuleID is the id Core registered this process under. Core scopes the
// module's events, records and secrets to it, so it is the configured name and
// not a constant: two instances of one binary are two different modules and
// each must publish into its own namespace. KB-45.
func (s *Server) ModuleID() string { return s.moduleID }

// openDir reads the configured folder path and checks it is usable, so a
// misconfiguration is a clear Start failure rather than a module that comes up
// watching nothing.
//
// Per *instance*, not per binary. Two instances of one template
// (NEXUSCORE_MODULES=notes-a,notes-b) each read their own
// NEXUSCORE_<ID>_<PATH SETTING>, falling back to the historical
// NEXUSCORE_<DEFAULT ID>_<PATH SETTING>. Before this they both read one
// constant and watched **the same folder**, so every save was published twice
// and each instance saw the other's writes as external edits.
func (s *Server) openDir() (*Dir, error) {
	raw, from := modulekit.SettingFrom(s.getenv, s.moduleID, s.spec.DefaultID, s.spec.PathSetting)
	d, err := Open(raw, from, s.spec.Nouns)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.moduleID, err)
	}
	return d, nil
}

// Start brings the module up: find the folder, begin watching it, and begin
// serving write and read requests. It returns once all of that is in place —
// the long-running work is on this module's own goroutines, per the contract.
//
// A missing or unusable path is an ordinary failure, not an exceptional one:
// Start returns a clear error and does not retry. Whatever it had already
// brought up is torn down first, so a failed Start leaves nothing running.
//
// This module reads no secret. A folder path is configuration, not a
// credential, so there is deliberately no GetSecret call anywhere below.
func (s *Server) Start(_ context.Context, _ *modulev1.StartRequest) (_ *modulev1.StartResponse, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn != nil {
		return nil, fmt.Errorf("%s: already started", s.moduleID)
	}
	s.run.Reset()

	defer func() {
		if err != nil {
			s.teardownLocked()
		}
	}()

	// 1. The folder, first: it needs no network, so a misconfigured module
	//    fails before it costs anyone a round trip.
	d, err := s.openDir()
	if err != nil {
		return nil, err
	}

	//    And claim it, before anything is watched. Two folder modules pointed
	//    at one folder publish every save twice, each announces the other's
	//    writes, and a rule joining them is an unbounded loop the rule engine's
	//    chain bound cannot catch. docs/KNOWN_BUGS.md KB-9.
	if err := d.Claim(s.moduleID); err != nil {
		return nil, fmt.Errorf("%s: %w", s.moduleID, err)
	}
	s.claimed.Store(true)

	// 2. Core: nowhere to publish without it, and no requests to serve.
	conn, err := grpc.NewClient(s.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("%s: dial core: %w", s.moduleID, err)
	}
	s.conn = conn
	core := modulev1.NewCoreServiceClient(conn)

	// 3. The watch itself, opened here rather than on the goroutine below, so
	//    that failing to watch is a Start error rather than a module that comes
	//    up and quietly reports nothing.
	watcher, err := NewWatcher(d, s.moduleID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.moduleID, watchError(d.Root(), err))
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
	//    that window reaches nobody. Core sends a readiness header once the
	//    subscription exists (grpcmodule.SubscribeReadyHeader, KB-11); the
	//    census below waits on it. Nothing else here needs to.
	stream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: s.topicWriteRequest})
	if err != nil {
		return nil, fmt.Errorf("%s: subscribe %s: %w", s.moduleID, s.topicWriteRequest, err)
	}
	if !s.run.Enter() {
		return nil, fmt.Errorf("%s: stopping", s.moduleID)
	}
	go func() {
		defer s.run.Leave()
		s.watchWriteRequests(runCtx, stream, d)
	}()

	// 4b. The read half. A second subscription rather than one wildcard over
	//     "module.<id>.*": that pattern would also deliver this module's own
	//     change events back to it, and the handler would then have to
	//     re-decide which of its own topics to ignore. Two streams, two
	//     handlers, no dispatch.
	readStream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: s.topicReadRequest})
	if err != nil {
		return nil, fmt.Errorf("%s: subscribe %s: %w", s.moduleID, s.topicReadRequest, err)
	}
	if !s.run.Enter() {
		return nil, fmt.Errorf("%s: stopping", s.moduleID)
	}
	go func() {
		defer s.run.Leave()
		s.watchReadRequests(runCtx, readStream, core, d)
	}()

	// 4c. The census, if this instance was asked for one. It runs *before* the
	//     watch loop starts publishing, so a consumer sees what is already
	//     there ahead of anything that changes afterwards, and on its own
	//     goroutine so a large folder does not hold Start open.
	//     docs/ORDER_OF_WORK.md B3.
	//
	//     **It waits for the read subscription above to be live first.** A
	//     census is the one publish here that provokes an immediate reply — a
	//     consumer that reacts by asking this module to read a file back does
	//     so on the same microsecond, and the subscription taken out at 4b does
	//     not exist yet, because SubscribeEvents returns as soon as the RPC is
	//     *sent*. The request then reaches nobody and the census looks like it
	//     never fired. KB-11's readiness header is what makes the wait exact.
	if s.announceExisting() {
		if !s.run.Enter() {
			return nil, fmt.Errorf("%s: stopping", s.moduleID)
		}
		go func() {
			defer s.run.Leave()
			if _, err := readStream.Header(); err != nil {
				log.Printf("%s: not announcing what is already in the %s: waiting for the %s subscription failed: %v",
					s.moduleID, s.spec.Nouns.Place, s.topicReadRequest, err)
				return
			}
			s.announceExistingFiles(runCtx, core, d)
		}()
	}

	// 5. The outbound half: the watch loop.
	if !s.run.Enter() {
		return nil, fmt.Errorf("%s: stopping", s.moduleID)
	}
	s.dir.Store(d)
	s.watching.Store(true)
	go func() {
		defer s.run.Leave()
		defer s.watching.Store(false)
		s.watchFolder(runCtx, watcher, core, d)
	}()

	log.Printf("%s: started; watching %s (%d folders), publishing %s, serving %s and %s",
		s.moduleID, d.Root(), watcher.Watched(), s.topicChanged, s.topicWriteRequest, s.topicReadRequest)
	return &modulev1.StartResponse{}, nil
}

// watchFolder is the outbound half: raw filesystem events in, one coalesced
// change event per changed path out.
//
// Nothing in here is fatal. A watcher error, an unreadable file and a failed
// publish are all logged and stepped over, because the alternative — stopping —
// would leave a running module that reports nothing.
func (s *Server) watchFolder(ctx context.Context, fw *Watcher, core modulev1.CoreServiceClient, d *Dir) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-fw.Events():
			if !ok {
				return // the watcher was closed: Stop is running.
			}
			fw.Handle(evt, time.Now())
		case err, ok := <-fw.Errors():
			if !ok {
				return
			}
			// An overflow is the one worth naming: it means changes happened
			// that we will never hear about, so a consumer's view of the folder
			// is incomplete until the next change to the same file.
			log.Printf("%s: watcher: %v", s.moduleID, err)
		case now := <-ticker.C:
			s.publishChanges(ctx, core, d, fw.Due(now))
			s.guard.Sweep()
		}
	}
}

// publishChanges turns coalesced changes into events on Core's bus, skipping
// the ones this module caused itself.
func (s *Server) publishChanges(ctx context.Context, core modulev1.CoreServiceClient, d *Dir, changes []Changed) {
	for _, c := range changes {
		if ctx.Err() != nil {
			return // Stop is running.
		}
		payload := Changed{Path: c.Path, Op: c.Op}
		if c.Op != OpDeleted && c.Op != OpRenamed {
			// The fingerprint is both a fact worth publishing and the thing the
			// guard compares against, so it is read once and used twice.
			if hash, size, ok := d.Hash(c.Path); ok {
				payload.Hash, payload.Size = hash, size
			}
			if s.guard.IsOwnWrite(c.Path, payload.Hash) {
				// We wrote this. Publishing it would announce our own write,
				// and any rule that answers a change with a write_request would
				// then run forever.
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
func (s *Server) publishChange(core modulev1.CoreServiceClient, change Changed) {
	payload, err := json.Marshal(change)
	if err != nil {
		log.Printf("%s: encode change for %q: %v", s.moduleID, change.Path, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if _, err := core.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: s.topicChanged, Payload: payload},
	}); err != nil {
		log.Printf("%s: publish %s for %q: %v", s.moduleID, s.topicChanged, change.Path, err)
	}
}

// announceExisting reports whether this instance was asked to publish a census
// of what is already in its folder at Start.
//
// Off by default, and that is the honest default rather than a timid one: a
// folder with ten thousand files in it produces ten thousand events on every
// restart, through a bus that drops when a subscriber falls behind. The
// consumer that needs it — the scenario engine, whose rules live in a file —
// knows it needs it; nobody else should pay for it.
func (s *Server) announceExisting() bool {
	v, _ := modulekit.SettingFrom(s.getenv, s.moduleID, s.spec.DefaultID, settingAnnounceExisting)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// announceExistingFiles publishes one OpExisting event per file already
// present. It stops at the first sign of shutdown: a census interrupted halfway
// is no worse than one that never ran, and both are better than a Stop that
// waits for a folder on a slow network share.
func (s *Server) announceExistingFiles(ctx context.Context, core modulev1.CoreServiceClient, d *Dir) {
	existing := d.WalkExisting()
	if len(existing) == 0 {
		return
	}
	log.Printf("%s: announcing %d %s(s) already present as op=%s",
		s.moduleID, len(existing), s.spec.Nouns.Item, OpExisting)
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
// a bad publisher must not take the watch down with it. Writes are serial, so
// two requests for the same path cannot interleave and produce a half-and-half
// file.
func (s *Server) watchWriteRequests(ctx context.Context, stream modulev1.CoreService_SubscribeEventsClient, d *Dir) {
	for {
		evt, err := stream.Recv()
		if err != nil {
			// A cancelled context is this module stopping, not a fault.
			if ctx.Err() == nil {
				log.Printf("%s: %s subscription ended: %v", s.moduleID, s.topicWriteRequest, err)
			}
			return
		}
		req, err := d.ParseWriteRequest(evt.GetPayload())
		if err != nil {
			log.Printf("%s: dropping event %s: %v", s.moduleID, evt.GetId(), err)
			continue
		}
		if err := s.write(d, req); err != nil {
			log.Printf("%s: %v", s.moduleID, err)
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
// no other way to tell "this could not be read" from "this module is not
// running", and the difference decides whether it retries or gives up. The
// error goes in the payload; the loop goes on.
func (s *Server) watchReadRequests(ctx context.Context, stream modulev1.CoreService_SubscribeEventsClient, core modulev1.CoreServiceClient, d *Dir) {
	for {
		evt, err := stream.Recv()
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("%s: %s subscription ended: %v", s.moduleID, s.topicReadRequest, err)
			}
			return
		}
		req, err := d.ParseReadRequest(evt.GetPayload())
		if err != nil {
			// Nothing to answer *about*: without a usable path there is no
			// correlation a consumer could match this to beyond the event id,
			// and a result with no path is a payload no rule can forward.
			log.Printf("%s: dropping event %s: %v", s.moduleID, evt.GetId(), err)
			continue
		}
		out := ReadResult{Path: req.Path, EventID: evt.GetId()}
		if content, err := d.Read(req.Path); err != nil {
			out.Error = err.Error()
			log.Printf("%s: read request for %q: %v", s.moduleID, req.Path, err)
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
func (s *Server) publishReadResult(core modulev1.CoreServiceClient, res ReadResult) {
	payload, err := json.Marshal(res)
	if err != nil {
		log.Printf("%s: encode read result for %q: %v", s.moduleID, res.Path, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if _, err := core.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: s.topicReadResult, Payload: payload},
	}); err != nil {
		log.Printf("%s: publish %s for %q: %v", s.moduleID, s.topicReadResult, res.Path, err)
	}
}

// write serves one write request: the content goes in, and the change it causes
// does not come back out as an event.
//
// The guard entry is recorded before the write, not after, so it cannot lose
// the race against the change event the write is about to produce. A write that
// then fails leaves a harmless entry behind, which expires on its own.
func (s *Server) write(d *Dir, req WriteRequest) error {
	// What actually lands on disk, which for an append is the existing content
	// plus the addition. The guard is fingerprinted on *that*, not on
	// req.Content, or an appended line would be announced as somebody else's
	// edit.
	content, err := d.ContentFor(req)
	if err != nil {
		return fmt.Errorf("write request for %q: %w", req.Path, err)
	}
	s.guard.Record(req.Path, HashBytes([]byte(content)))
	if _, err := d.Write(req.Path, content, s.spec.TempPrefix, s.spec.TempSuffix); err != nil {
		return fmt.Errorf("write request for %q: %w", req.Path, err)
	}
	if req.Append {
		log.Printf("%s: appended %d bytes to %q (now %d)", s.moduleID, len(req.Content), req.Path, len(content))
	} else {
		log.Printf("%s: wrote %q (%d bytes)", s.moduleID, req.Path, len(content))
	}
	return nil
}

// Stop releases everything Start acquired and returns only once the module is
// fully stopped: no watch, no subscription, and no goroutine of this module's
// still running.
func (s *Server) Stop(context.Context, *modulev1.StopRequest) (*modulev1.StopResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teardownLocked()
	return &modulev1.StopResponse{}, nil
}

// teardownLocked is the single unwind path, shared by Stop and by Start's
// failure cleanup. It is safe with only some fields set, and safe to call
// twice. Caller holds s.mu.
func (s *Server) teardownLocked() {
	// Refuse new work first, so nothing can be added while we drain.
	s.run.BeginStop()

	// Cancelling the run context ends both loops; closing the watcher releases
	// the OS handles they were reading from.
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.watcher != nil {
		if err := s.watcher.Close(); err != nil {
			log.Printf("%s: close watcher: %v", s.moduleID, err)
		}
		s.watcher = nil
	}
	s.watching.Store(false)
	// Give the folder up, so the next start — or the other module — is not
	// refused by a claim nobody holds. A claim left behind by a crash is
	// reclaimed anyway; this is the orderly path.
	if s.claimed.Swap(false) {
		if d := s.dir.Load(); d != nil {
			d.Release(s.moduleID)
		}
	}
	s.dir.Store(nil)

	// Only now wait: a change observed just before the cancel is still
	// publishing, and it needs the Core connection to still be open to finish.
	s.run.Wait()

	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// HealthCheck reports whether this module can currently do its job — the watch
// loop is running *and* the folder is still reachable — which is its actual
// ability to notice a change, not merely whether the process is alive.
func (s *Server) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	d := s.dir.Load()
	return &modulev1.HealthCheckResponse{Healthy: s.watching.Load() && d != nil && d.Accessible()}, nil
}

// ensure the Server satisfies the contract it implements.
var _ modulev1.ModuleServiceServer = (*Server)(nil)
