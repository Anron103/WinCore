package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// The API key must never reach a log line, an error message, or a result event.
// scrub is the last line of defence for text built outside this module — a
// provider's own error body, or a transport error.
func TestScrubRemovesAPIKey(t *testing.T) {
	err := fmt.Errorf("provider returned 401: invalid api key %s", testKey)
	got := scrub(err, testKey)
	if strings.Contains(got.Error(), testKey) {
		t.Fatalf("scrubbed error still contains the key: %v", got)
	}
	if !strings.Contains(got.Error(), "<redacted>") {
		t.Errorf("scrubbed error = %q, want a <redacted> marker", got)
	}
}

func TestScrubLeavesCleanErrorsAlone(t *testing.T) {
	err := errors.New("connection refused")
	if got := scrub(err, testKey); got != err {
		t.Errorf("scrub returned a different error (%v) for a key-free message", got)
	}
	if got := scrub(nil, testKey); got != nil {
		t.Errorf("scrub(nil) = %v, want nil", got)
	}
	if got := scrub(err, ""); got != err {
		t.Errorf("scrub with an empty key altered the error: %v", got)
	}
	if got := scrubString("nothing to hide", ""); got != "nothing to hide" {
		t.Errorf("scrubString with an empty key = %q", got)
	}
}

// The secret key must stay inside this module's own namespace, or Core's scope
// check (grpcmodule.checkKeyScope) rejects the read outright.
func TestSecretKeyIsScopedToThisModule(t *testing.T) {
	if secretAPIKey != "ai.api_key" {
		t.Fatalf("secretAPIKey = %q, want ai.api_key", secretAPIKey)
	}
	if !strings.HasPrefix(secretAPIKey, moduleID+".") || secretAPIKey == moduleID+"." {
		t.Errorf("secretAPIKey %q is outside the %q. namespace Core enforces", secretAPIKey, moduleID)
	}
}

// HealthCheck reflects whether this module can actually answer a request: it is
// subscribed *and* the provider is answering. Neither alone is the truth.
func TestHealthCheckReflectsSubscriptionAndProvider(t *testing.T) {
	cases := []struct {
		subscribed, reachable, want bool
	}{
		{false, false, false},
		{false, true, false},
		{true, false, false},
		{true, true, true},
	}
	for _, tc := range cases {
		s := newServer("127.0.0.1:1")
		s.subscribed.Store(tc.subscribed)
		s.reachable.Store(tc.reachable)
		resp, err := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
		if err != nil {
			t.Fatalf("HealthCheck: %v", err)
		}
		if resp.GetHealthy() != tc.want {
			t.Errorf("subscribed=%v reachable=%v: healthy = %v, want %v",
				tc.subscribed, tc.reachable, resp.GetHealthy(), tc.want)
		}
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

// A misconfigured module fails Start before it costs anyone a round trip, and
// leaves nothing behind — the check is deliberately ahead of dialling Core, so
// this needs no Core at all.
func TestStartFailsClearlyWithoutConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"nothing set", nil, envBaseURL},
		{"no model", map[string]string{envBaseURL: "https://api.example.com/v1"}, envModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer("127.0.0.1:1")
			s.getenv = envMap(tc.env)

			_, err := s.Start(context.Background(), &modulev1.StartRequest{})
			if err == nil {
				t.Fatal("Start succeeded with no provider configuration")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to name %s", err, tc.want)
			}
			if s.conn != nil || s.cancel != nil {
				t.Error("a failed Start left state behind")
			}
			resp, _ := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
			if resp.GetHealthy() {
				t.Error("healthy = true after a failed Start")
			}
		})
	}
}

// runState is what makes Stop able to wait for completions that run on their
// own goroutines without racing its own WaitGroup.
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
	published []completionResult
}

func (f *fakeCore) PublishEvent(_ context.Context, in *modulev1.PublishEventRequest, _ ...grpc.CallOption) (*modulev1.PublishEventResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res completionResult
	if err := json.Unmarshal(in.GetEvent().GetPayload(), &res); err != nil {
		return nil, err
	}
	f.topics = append(f.topics, in.GetEvent().GetTopic())
	f.published = append(f.published, res)
	return &modulev1.PublishEventResponse{Event: in.GetEvent()}, nil
}

func (f *fakeCore) results() []completionResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]completionResult(nil), f.published...)
}

func (f *fakeCore) publishedTopics() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.topics...)
}

// fakeCompleter stands in for the provider: no network, scripted answers, and a
// record of how many calls were in flight at once.
type fakeCompleter struct {
	reply string
	err   error
	delay time.Duration

	calls    atomic.Int32
	inFlight atomic.Int32
	maxSeen  atomic.Int32

	mu   sync.Mutex
	last completion
}

func (f *fakeCompleter) Complete(ctx context.Context, req completion) (string, error) {
	f.calls.Add(1)
	n := f.inFlight.Add(1)
	for {
		max := f.maxSeen.Load()
		if n <= max || f.maxSeen.CompareAndSwap(max, n) {
			break
		}
	}
	defer f.inFlight.Add(-1)

	f.mu.Lock()
	f.last = req
	f.mu.Unlock()

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return f.reply, f.err
}

func (f *fakeCompleter) lastCall() completion {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// A successful completion becomes one result event on this module's own topic,
// correlated by the caller's request_id and carrying the model it was sent with.
func TestHandleRequestPublishesCompletion(t *testing.T) {
	core := &fakeCore{}
	comp := &fakeCompleter{reply: "the answer"}
	s := newServer("127.0.0.1:1")

	s.handleRequest(context.Background(), core, comp, "configured-model", testKey, &modulev1.Event{
		Id:      "evt-1",
		Topic:   topicCompletionRequest,
		Payload: []byte(`{"request_id":"r-1","prompt":"the question"}`),
	})

	got := core.results()
	if len(got) != 1 {
		t.Fatalf("published %d result(s), want 1", len(got))
	}
	if topics := core.publishedTopics(); topics[0] != topicCompletionResult {
		t.Errorf("published on %q, want %q", topics[0], topicCompletionResult)
	}
	res := got[0]
	if !res.OK || res.Completion != "the answer" {
		t.Errorf("result = %+v, want ok with the completion", res)
	}
	if res.RequestID != "r-1" {
		t.Errorf("request_id = %q, want the caller's own id", res.RequestID)
	}
	if res.EventID != "evt-1" {
		t.Errorf("event_id = %q, want the request event's id", res.EventID)
	}
	if res.Model != "configured-model" {
		t.Errorf("model = %q, want the configured default", res.Model)
	}
	if got := comp.lastCall(); got.Prompt != "the question" {
		t.Errorf("provider was called with %+v, want the prompt", got)
	}
}

// Without a request_id of its own, a caller correlates on the event id — which
// it received back from PublishEvent.
func TestHandleRequestFallsBackToTheEventID(t *testing.T) {
	core := &fakeCore{}
	s := newServer("127.0.0.1:1")

	s.handleRequest(context.Background(), core, &fakeCompleter{reply: "x"}, "m", testKey, &modulev1.Event{
		Id:      "evt-9",
		Payload: []byte(`{"prompt":"hi"}`),
	})

	got := core.results()
	if len(got) != 1 || got[0].RequestID != "evt-9" {
		t.Fatalf("result = %+v, want it correlated by the event id", got)
	}
}

// A malformed request is answered, not dropped: the caller waiting on a
// completion has to see the failure. It is correlated by the event id, because
// its own id could not be trusted or even read.
func TestHandleRequestAnswersMalformedRequests(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload []byte
		want    string
	}{
		{"invalid json", []byte(`{not json`), "invalid JSON"},
		{"no prompt", []byte(`{"request_id":"r"}`), "prompt is required"},
		{"empty", nil, "payload is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := &fakeCore{}
			comp := &fakeCompleter{reply: "should not be called"}
			s := newServer("127.0.0.1:1")

			s.handleRequest(context.Background(), core, comp, "m", testKey, &modulev1.Event{
				Id: "evt-bad", Payload: tc.payload,
			})

			got := core.results()
			if len(got) != 1 {
				t.Fatalf("published %d result(s), want exactly 1 failure", len(got))
			}
			if got[0].OK {
				t.Errorf("result = %+v, want ok:false", got[0])
			}
			if got[0].RequestID != "evt-bad" || got[0].EventID != "evt-bad" {
				t.Errorf("result = %+v, want it correlated by the event id", got[0])
			}
			if !strings.Contains(got[0].Error, tc.want) {
				t.Errorf("error = %q, want it to mention %q", got[0].Error, tc.want)
			}
			if comp.calls.Load() != 0 {
				t.Error("the provider was called for a malformed request")
			}
		})
	}
}

// A provider error is a failed result event, not a crash and not silence.
func TestHandleRequestAnswersProviderFailures(t *testing.T) {
	core := &fakeCore{}
	comp := &fakeCompleter{err: &providerError{StatusCode: 503, Message: "upstream unavailable"}}
	s := newServer("127.0.0.1:1")
	s.reachable.Store(true)

	s.handleRequest(context.Background(), core, comp, "m", testKey, &modulev1.Event{
		Id: "evt-2", Payload: []byte(`{"request_id":"r-2","prompt":"hi"}`),
	})

	got := core.results()
	if len(got) != 1 || got[0].OK {
		t.Fatalf("result = %+v, want a single ok:false result", got)
	}
	if got[0].RequestID != "r-2" {
		t.Errorf("request_id = %q, want r-2", got[0].RequestID)
	}
	if !strings.Contains(got[0].Error, "upstream unavailable") {
		t.Errorf("error = %q, want the provider's explanation", got[0].Error)
	}
	// A 5xx means the provider is not usable right now, and HealthCheck must
	// say so rather than keep reporting healthy.
	if s.reachable.Load() {
		t.Error("reachable stayed true after a 5xx from the provider")
	}
}

// Being rate-limited means the provider is answering us, so it is still healthy
// — the same rule the Telegram module applies to a 429 on its poll loop.
func TestHandleRequestKeepsHealthyOnRateLimit(t *testing.T) {
	core := &fakeCore{}
	comp := &fakeCompleter{err: &providerError{StatusCode: 429, Message: "slow down"}}
	s := newServer("127.0.0.1:1")

	s.handleRequest(context.Background(), core, comp, "m", testKey, &modulev1.Event{
		Id: "evt-3", Payload: []byte(`{"prompt":"hi"}`),
	})

	if got := core.results(); len(got) != 1 || got[0].OK {
		t.Fatalf("result = %+v, want a failure result", got)
	}
	if !s.reachable.Load() {
		t.Error("reachable went false on a 429; a rate-limited provider is still answering")
	}
}

// A timeout is reported as one, distinctly from any other failure — the caller
// waiting on a completion needs to know which happened.
func TestHandleRequestReportsTimeoutsDistinctly(t *testing.T) {
	core := &fakeCore{}
	s := newServer("127.0.0.1:1")

	s.handleRequest(context.Background(), core, &fakeCompleter{err: context.DeadlineExceeded}, "m", testKey,
		&modulev1.Event{Id: "evt-4", Payload: []byte(`{"prompt":"hi"}`)})

	got := core.results()
	if len(got) != 1 || got[0].OK {
		t.Fatalf("result = %+v, want a failure result", got)
	}
	if !strings.Contains(got[0].Error, "did not answer within") {
		t.Errorf("error = %q, want it reported as a timeout", got[0].Error)
	}
}

// Shutdown is not a provider fault, and is not reported as "context canceled".
func TestHandleRequestReportsShutdownDistinctly(t *testing.T) {
	core := &fakeCore{}
	s := newServer("127.0.0.1:1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s.handleRequest(ctx, core, &fakeCompleter{err: context.Canceled}, "m", testKey,
		&modulev1.Event{Id: "evt-5", Payload: []byte(`{"prompt":"hi"}`)})

	got := core.results()
	if len(got) != 1 || got[0].OK {
		t.Fatalf("result = %+v, want a failure result", got)
	}
	if !strings.Contains(got[0].Error, "module stopped") {
		t.Errorf("error = %q, want it reported as the module stopping", got[0].Error)
	}
}

// The constraint, at the event boundary: whatever the provider says, the API
// key does not get into a result event.
func TestResultEventNeverCarriesTheAPIKey(t *testing.T) {
	core := &fakeCore{}
	comp := &fakeCompleter{err: fmt.Errorf("provider rejected key %s", testKey)}
	s := newServer("127.0.0.1:1")

	s.handleRequest(context.Background(), core, comp, "m", testKey, &modulev1.Event{
		Id: "evt-6", Payload: []byte(`{"prompt":"hi"}`),
	})

	got := core.results()
	if len(got) != 1 {
		t.Fatalf("published %d result(s), want 1", len(got))
	}
	raw, _ := json.Marshal(got[0])
	if strings.Contains(string(raw), testKey) {
		t.Fatalf("the API key was published in a result event: %s", raw)
	}
	if !strings.Contains(got[0].Error, "<redacted>") {
		t.Errorf("error = %q, want a <redacted> marker where the key was", got[0].Error)
	}
}

// Every request on the subscription gets exactly one answer, whether it was
// well-formed or not, and one bad request never stops the loop.
func TestWatchCompletionRequestsAnswersEveryRequest(t *testing.T) {
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicCompletionRequest, Payload: []byte(`not json`)},
		{Id: "e2", Topic: topicCompletionRequest, Payload: []byte(`{"model":"x"}`)},
		{Id: "e3", Topic: topicCompletionRequest, Payload: []byte(`{"request_id":"r3","prompt":"first"}`)},
		{Id: "e4", Topic: topicCompletionRequest, Payload: []byte(`{"prompt":"second"}`)},
	}}
	core := &fakeCore{}
	comp := &fakeCompleter{reply: "answered"}
	s := newServer("127.0.0.1:1")

	s.watchCompletionRequests(context.Background(), stream, core, comp, "m", testKey)
	s.run.wg.Wait()

	got := core.results()
	if len(got) != 4 {
		t.Fatalf("published %d result(s), want one per request (4)", len(got))
	}
	byID := map[string]completionResult{}
	for _, r := range got {
		byID[r.EventID] = r
	}
	for _, id := range []string{"e1", "e2"} {
		if r, ok := byID[id]; !ok || r.OK {
			t.Errorf("%s: result = %+v, want a failure", id, r)
		}
	}
	for _, id := range []string{"e3", "e4"} {
		if r, ok := byID[id]; !ok || !r.OK || r.Completion != "answered" {
			t.Errorf("%s: result = %+v, want a completion", id, r)
		}
	}
	if byID["e3"].RequestID != "r3" {
		t.Errorf("e3 request_id = %q, want the caller's own id", byID["e3"].RequestID)
	}
	if comp.calls.Load() != 2 {
		t.Errorf("provider called %d time(s), want 2 (the well-formed requests)", comp.calls.Load())
	}
}

// Requests are handled concurrently — a completion takes seconds, so a serial
// loop would make one slow request delay every request behind it — but never
// more than maxInFlight at a time, so a burst cannot open unbounded connections
// to the provider.
func TestWatchCompletionRequestsBoundsConcurrency(t *testing.T) {
	const requests = maxInFlight * 3
	events := make([]*modulev1.Event, 0, requests)
	for i := 0; i < requests; i++ {
		events = append(events, &modulev1.Event{
			Id:      fmt.Sprintf("e%d", i),
			Topic:   topicCompletionRequest,
			Payload: []byte(`{"prompt":"hi"}`),
		})
	}
	core := &fakeCore{}
	comp := &fakeCompleter{reply: "ok", delay: 20 * time.Millisecond}
	s := newServer("127.0.0.1:1")

	s.watchCompletionRequests(context.Background(), &fakeStream{events: events}, core, comp, "m", testKey)
	s.run.wg.Wait()

	if got := int(comp.calls.Load()); got != requests {
		t.Errorf("provider called %d time(s), want %d", got, requests)
	}
	if got := comp.maxSeen.Load(); got > maxInFlight {
		t.Errorf("%d completions ran at once, want at most %d", got, maxInFlight)
	}
	if got := comp.maxSeen.Load(); got < 2 {
		t.Errorf("peak concurrency was %d; requests are supposed to overlap", got)
	}
	if len(core.results()) != requests {
		t.Errorf("published %d result(s), want %d", len(core.results()), requests)
	}
}

// A cancelled context ends the loop promptly — this is the Stop path.
func TestWatchCompletionRequestsReturnsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	events := make([]*modulev1.Event, 0, maxInFlight*4)
	for i := 0; i < cap(events); i++ {
		events = append(events, &modulev1.Event{Id: fmt.Sprintf("e%d", i), Payload: []byte(`{"prompt":"hi"}`)})
	}
	comp := &fakeCompleter{reply: "ok", delay: time.Hour}
	s := newServer("127.0.0.1:1")

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watchCompletionRequests(ctx, &fakeStream{events: events}, &fakeCore{}, comp, "m", testKey)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watchCompletionRequests did not return after its context was cancelled")
	}
	s.run.wg.Wait()
}
