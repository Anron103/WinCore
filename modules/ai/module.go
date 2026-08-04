package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// envModuleID is how Core tells a spawned process which instance it is.
const envModuleID = "NEXUSCORE_MODULE_ID"

// defaultModuleID is the id this binary assumes when Core did not name one:
// the historical compile-time constant, kept so a deployment that predates
// NEXUSCORE_MODULE_ID, or a hand-started process, behaves exactly as before.
const defaultModuleID = "ai"

// moduleID is the id Core registered *this process* under. Core scopes this
// module's events, records and secrets to it and derives the Source of
// everything published from it, so it has to be the configured name rather
// than a constant: two instances of this binary are two different modules and
// each must publish into its own namespace. Running the same template twice
// with different credentials — two bots, two watched folders — is the reason
// it is read at startup instead of compiled in. KB-45.
var moduleID = resolveModuleID()

func resolveModuleID() string {
	if id := strings.TrimSpace(os.Getenv(envModuleID)); id != "" {
		return id
	}
	return defaultModuleID
}

// secretAPIKey is the only credential this module reads. It is fetched once per
// Start over CoreService.GetSecret — never from an environment variable or a
// config file — so the key lives in Core's secrets backend and crosses only the
// module boundary Core itself authenticates.
var secretAPIKey = moduleID + ".api_key"

// The non-secret configuration, handed to the module process at spawn time over
// the environment rather than over gRPC — the convention proto/module.proto
// states for exactly this kind of setting (API base URLs among its examples).
const (
	envBaseURL = "NEXUSCORE_AI_BASE_URL"
	envModel   = "NEXUSCORE_AI_MODEL"
)

const (
	// completionTimeout bounds one provider call. A generation can legitimately
	// take a while, so this is generous; what matters is that it is finite, so
	// a provider that stops answering costs one failed result rather than a
	// caller waiting forever.
	completionTimeout = 120 * time.Second

	// publishTimeout bounds publishing one result back to Core. Stop waits for
	// in-flight results, so this is also the longest a single stuck publish can
	// hold shutdown up.
	publishTimeout = 10 * time.Second

	// maxInFlight caps how many completions run at once. Requests are handled
	// concurrently rather than one at a time because a completion takes seconds
	// where a chat message takes milliseconds, and a serial loop would make one
	// slow request delay every request behind it — Core's event bus buffers 64
	// events per subscriber and drops the rest. The cap is what keeps a burst
	// from opening an unbounded number of connections to the provider.
	maxInFlight = 4
)

// server implements modulev1.ModuleServiceServer for the AI module.
//
// Everything Start acquires is held here and released by Stop: the connection
// back to Core, the subscription, and the goroutines it feeds. Nothing here
// panics — a Start failure is returned as an error, which Manager isolates from
// the rest of Core (see core module.go StartAll), and a failure while running
// becomes a failed result event.
type server struct {
	modulev1.UnimplementedModuleServiceServer

	coreAddr string

	// newCompleter builds the provider client for one Start. It is a field so
	// a test can substitute a completer that never touches the network; the
	// module itself always uses the HTTP one.
	newCompleter func(cfg providerConfig, apiKey string) completer

	// getenv reads the non-secret configuration. A field for the same reason:
	// tests set it without mutating the process environment.
	getenv func(string) string

	// mu guards the lifecycle fields below; only Start and Stop take it. The
	// goroutines Start launches deliberately capture what they need as locals,
	// so they never contend with Stop and cannot deadlock it.
	mu     sync.Mutex
	conn   *grpc.ClientConn
	cancel context.CancelFunc
	run    runState

	// subscribed and reachable are the two halves of "can this module actually
	// answer a completion request", which is what HealthCheck reports: the
	// subscription loop is running, and the provider is answering us. Neither
	// alone is the truth — a module subscribed to a bus it can serve nothing
	// from is running but not working.
	subscribed atomic.Bool
	reachable  atomic.Bool
}

func newServer(coreAddr string) *server {
	return &server{
		coreAddr: coreAddr,
		getenv:   os.Getenv,
		newCompleter: func(cfg providerConfig, apiKey string) completer {
			return newHTTPCompleter(cfg, apiKey, &http.Client{Timeout: completionTimeout})
		},
	}
}

// runState tracks the in-flight work Stop has to wait for. Completions run on
// their own goroutines, so a plain WaitGroup would race with Stop's Wait; enter
// reports false once stopping has begun, which both prevents the Add-after-Wait
// race and stops new work from starting during shutdown.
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

// Start brings the module up: read the non-secret configuration, read the API
// key from Core, and begin answering completion requests. It returns once all
// of that is in place — the long-running work is on this module's own
// goroutines, per the contract.
//
// A misconfiguration or a missing key is an ordinary failure, not an
// exceptional one: Start returns a clear error and does not retry. Whatever it
// had already brought up is torn down first, so a failed Start leaves nothing
// running.
func (s *server) Start(ctx context.Context, _ *modulev1.StartRequest) (_ *modulev1.StartResponse, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn != nil {
		return nil, errors.New("ai: already started")
	}
	s.run.reset()

	defer func() {
		if err != nil {
			s.teardownLocked(context.Background())
		}
	}()

	// 1. The non-secret configuration, first: it needs no network, so a
	//    misconfigured module fails before it costs anyone a round trip.
	cfg, err := loadProviderConfig(s.getenv)
	if err != nil {
		return nil, err
	}

	// 2. Core: without it there is no API key and nowhere to publish.
	conn, err := grpc.NewClient(s.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("ai: dial core: %w", err)
	}
	s.conn = conn
	core := modulev1.NewCoreServiceClient(conn)

	// 3. The API key, over the contract, scoped to this module's namespace.
	//    From here on every error that leaves this module is scrubbed of it.
	apiKey, err := s.apiKey(ctx, core)
	if err != nil {
		return nil, err
	}
	comp := s.newCompleter(cfg, apiKey)

	// The context this module's long-running work derives from is the module's
	// lifetime, not this RPC's — the RPC's is done as soon as Start returns.
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	// 4. The subscription, opened here rather than on the goroutine below, so
	//    that failing to subscribe is a Start error rather than a module that
	//    comes up and quietly answers nothing.
	//
	//    What this does *not* buy: SubscribeEvents returns a stream as soon as
	//    the RPC is sent, so Core's handler may not have taken out the bus
	//    subscription yet when Start returns, and a request published in that
	//    window reaches nobody. There is no readiness signal in the contract to
	//    wait for. It is microseconds in practice, and a publisher that cares
	//    can republish (aicheck does).
	stream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: topicCompletionRequest})
	if err != nil {
		return nil, fmt.Errorf("ai: subscribe %s: %w", topicCompletionRequest, err)
	}
	if !s.run.enter() {
		return nil, errors.New("ai: stopping")
	}
	// Nothing has failed yet, and the subscription is live; the completion loop
	// takes over maintaining both flags from here.
	s.reachable.Store(true)
	s.subscribed.Store(true)
	go func() {
		defer s.run.leave()
		defer s.subscribed.Store(false)
		s.watchCompletionRequests(runCtx, stream, core, comp, cfg.Model, apiKey)
	}()

	log.Printf("ai: started; model %s at %s, watching %s, publishing %s",
		cfg.Model, completionsEndpoint(cfg.BaseURL), topicCompletionRequest, topicCompletionResult)
	return &modulev1.StartResponse{}, nil
}

// apiKey reads the API key from Core. A missing key is a plain, expected
// misconfiguration, reported as such — and neither branch can leak the value,
// since only the key *name* is ever formatted into the error.
func (s *server) apiKey(ctx context.Context, core modulev1.CoreServiceClient) (string, error) {
	resp, err := core.GetSecret(ctx, &modulev1.GetSecretRequest{Key: secretAPIKey})
	if err != nil {
		return "", fmt.Errorf("ai: get secret %q: %w", secretAPIKey, err)
	}
	if !resp.GetFound() || resp.GetValue() == "" {
		return "", fmt.Errorf("ai: secret %q is not set; store the provider API key in Core "+
			"(PUT /api/v1/secrets/%s) before starting this module", secretAPIKey, secretAPIKey)
	}
	return resp.GetValue(), nil
}

// watchCompletionRequests consumes the subscription until the module stops or
// Core closes the stream, handling each request on its own goroutine up to
// maxInFlight at a time.
//
// Nothing in here is fatal. A malformed request, a timeout and a provider
// refusal all become failed result events, because a caller waiting on a
// completion needs to see a failure, not silence — and the loop goes on to the
// next request either way.
func (s *server) watchCompletionRequests(
	ctx context.Context,
	stream modulev1.CoreService_SubscribeEventsClient,
	core modulev1.CoreServiceClient,
	comp completer,
	defaultModel string,
	apiKey string,
) {
	slots := make(chan struct{}, maxInFlight)
	for {
		evt, err := stream.Recv()
		if err != nil {
			// A cancelled context is this module stopping, not a fault.
			if ctx.Err() == nil {
				log.Printf("ai: %s subscription ended: %v", topicCompletionRequest, err)
			}
			return
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return // Stop is running.
		}
		if !s.run.enter() {
			<-slots
			return
		}
		go func(evt *modulev1.Event) {
			defer s.run.leave()
			defer func() { <-slots }()
			s.handleRequest(ctx, core, comp, defaultModel, apiKey, evt)
		}(evt)
	}
}

// handleRequest answers exactly one completion request with exactly one result
// event, whatever happens: a malformed payload, a timeout and a provider error
// all produce ok:false rather than a dropped request.
func (s *server) handleRequest(
	ctx context.Context,
	core modulev1.CoreServiceClient,
	comp completer,
	defaultModel string,
	apiKey string,
	evt *modulev1.Event,
) {
	eventID := evt.GetId()

	req, err := parseCompletionRequest(evt.GetPayload())
	if err != nil {
		// The request id could not be trusted (or read at all), so the result
		// is correlated by the event id — which the publisher received back
		// from PublishEvent, so it can still match this failure to its request.
		log.Printf("ai: rejecting event %s: %v", eventID, err)
		s.publishResult(core, completionResult{
			RequestID: correlationID(req.RequestID, eventID),
			EventID:   eventID,
			OK:        false,
			Error:     scrubString(err.Error(), apiKey),
		})
		return
	}

	call := req.completion(defaultModel)
	callCtx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()

	text, err := comp.Complete(callCtx, call)
	s.reachable.Store(reachableAfter(err))
	if err != nil {
		msg := completionFailure(callCtx, ctx, err, apiKey)
		log.Printf("ai: completion for event %s failed: %s", eventID, msg)
		s.publishResult(core, completionResult{
			RequestID: correlationID(req.RequestID, eventID),
			EventID:   eventID,
			OK:        false,
			Model:     call.Model,
			Error:     msg,
		})
		return
	}

	s.publishResult(core, completionResult{
		RequestID:  correlationID(req.RequestID, eventID),
		EventID:    eventID,
		OK:         true,
		Completion: text,
		Model:      call.Model,
	})
}

// completionFailure turns one failed provider call into the sentence that goes
// into the result event. A deadline and a shutdown are both context
// cancellations at the Go level but mean different things to a caller, so they
// are told apart here rather than reported as "context canceled".
func completionFailure(callCtx, runCtx context.Context, err error, apiKey string) string {
	switch {
	case runCtx.Err() != nil && errors.Is(err, context.Canceled):
		return "module stopped before the provider answered"
	case callCtx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		return fmt.Sprintf("provider did not answer within %s", completionTimeout)
	default:
		return scrubString(err.Error(), apiKey)
	}
}

// isTimeout reports a transport-level timeout, which the HTTP client surfaces
// as a net.Error rather than as a context error when its own deadline is the
// one that fired.
func isTimeout(err error) bool {
	var nerr net.Error
	return errors.As(err, &nerr) && nerr.Timeout()
}

// publishResult puts one result on Core's bus. The publish deliberately does
// not use the module's run context: a result computed just before Stop is still
// worth delivering, and Stop waits for it (the connection back to Core is
// closed last, after the drain, for exactly this reason).
func (s *server) publishResult(core modulev1.CoreServiceClient, res completionResult) {
	payload, err := json.Marshal(res)
	if err != nil {
		log.Printf("ai: encode result for request %s: %v", res.RequestID, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if _, err := core.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: topicCompletionResult, Payload: payload},
	}); err != nil {
		log.Printf("ai: publish %s for request %s: %v", topicCompletionResult, res.RequestID, err)
	}
}

// Stop releases everything Start acquired and returns only once the module is
// fully stopped: no subscription, no in-flight completion, and no goroutine of
// this module's still running.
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

	// Cancelling the run context ends the subscription and aborts every
	// in-flight provider call.
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.subscribed.Store(false)
	s.reachable.Store(false)

	// Only now wait: a completion already in flight still publishes its result,
	// and it needs the Core connection to still be open to do that.
	s.run.wg.Wait()

	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// HealthCheck reports whether this module can currently answer a completion
// request — subscribed to the bus *and* being answered by the provider — which
// is its actual ability to do its job, not merely whether the process is alive.
func (s *server) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	return &modulev1.HealthCheckResponse{Healthy: s.subscribed.Load() && s.reachable.Load()}, nil
}

// scrub removes the API key from an error's text. The key travels in a header
// and this module never formats it into anything, but the constraint is that it
// never appears in a log line, an error message, or a result event — and the
// only way to guarantee that for text built elsewhere (a provider's own error
// body, a transport error) is to check.
func scrub(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	msg := err.Error()
	scrubbed := scrubString(msg, apiKey)
	if scrubbed == msg {
		return err
	}
	return errors.New(scrubbed)
}

// scrubString is the same redaction for a bare string, which is what a provider
// error body arrives as.
func scrubString(s, apiKey string) string {
	if apiKey == "" || !strings.Contains(s, apiKey) {
		return s
	}
	return strings.ReplaceAll(s, apiKey, "<redacted>")
}
