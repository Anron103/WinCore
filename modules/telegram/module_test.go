package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	"google.golang.org/grpc"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// The bot token must never reach a log line or an error message. Telegram's
// API puts the token in the request path, so an error carrying a URL carries
// the credential; scrub is the last line of defence for errors built outside
// this module.
func TestScrubRemovesToken(t *testing.T) {
	const token = "123456789:AAFakeTokenValue"
	err := fmt.Errorf("error do request for method getUpdates, Post \"https://api.telegram.org/bot%s/getUpdates\": EOF", token)
	got := scrub(err, token)
	if strings.Contains(got.Error(), token) {
		t.Fatalf("scrubbed error still contains the token: %v", got)
	}
	if !strings.Contains(got.Error(), "<redacted>") {
		t.Errorf("scrubbed error = %q, want a <redacted> marker", got)
	}
}

func TestScrubLeavesCleanErrorsAlone(t *testing.T) {
	err := errors.New("connection refused")
	if got := scrub(err, "sometoken"); got != err {
		t.Errorf("scrub returned a different error (%v) for a token-free message", got)
	}
	if got := scrub(nil, "sometoken"); got != nil {
		t.Errorf("scrub(nil) = %v, want nil", got)
	}
	if got := scrub(err, ""); got != err {
		t.Errorf("scrub with an empty token altered the error: %v", got)
	}
}

// The secret key must stay inside this module's own namespace, or Core's scope
// check (grpcmodule.checkKeyScope) rejects the read outright.
func TestSecretKeyIsScopedToThisModule(t *testing.T) {
	if secretBotToken != "telegram.bot_token" {
		t.Fatalf("secretBotToken = %q, want telegram.bot_token", secretBotToken)
	}
	if !strings.HasPrefix(secretBotToken, moduleID+".") || secretBotToken == moduleID+"." {
		t.Errorf("secretBotToken %q is outside the %q. namespace Core enforces", secretBotToken, moduleID)
	}
}

// HealthCheck reflects whether polling is *currently* active: the loop running
// and Telegram actually answering. A loop spinning on failures is not healthy.
func TestHealthCheckReflectsPollingState(t *testing.T) {
	cases := []struct {
		polling, reachable, want bool
	}{
		{false, false, false},
		{false, true, false},
		{true, false, false},
		{true, true, true},
	}
	for _, tc := range cases {
		s := newServer("127.0.0.1:1")
		s.polling.Store(tc.polling)
		s.reachable.Store(tc.reachable)
		resp, err := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
		if err != nil {
			t.Fatalf("HealthCheck: %v", err)
		}
		if resp.GetHealthy() != tc.want {
			t.Errorf("polling=%v reachable=%v: healthy = %v, want %v",
				tc.polling, tc.reachable, resp.GetHealthy(), tc.want)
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

// runState is what makes Stop able to wait for handlers that run on the bot
// library's goroutines without racing its own WaitGroup.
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

// inboundMessage decides what counts as a message this module publishes.
func TestInboundMessage(t *testing.T) {
	msg := &models.Message{ID: 1}
	post := &models.Message{ID: 2}
	if got := inboundMessage(&models.Update{Message: msg}); got != msg {
		t.Errorf("message update = %v, want the message", got)
	}
	if got := inboundMessage(&models.Update{ChannelPost: post}); got != post {
		t.Errorf("channel post update = %v, want the post", got)
	}
	if got := inboundMessage(&models.Update{ID: 3}); got != nil {
		t.Errorf("update with no message = %v, want nil", got)
	}
	if got := inboundMessage(nil); got != nil {
		t.Errorf("nil update = %v, want nil", got)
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

// testServer is a server whose throttle does not space sends, so the outbound
// loop's own behaviour is what the test measures. The spacing itself is
// covered by throttle_test.go.
func testServer() *server {
	s := newServer("127.0.0.1:1")
	s.throttle = newThrottle(0)
	return s
}

// One malformed or failing send request must not take the module down: it is
// logged and dropped, and the next request is still delivered.
func TestWatchSendRequestsDropsBadEventsAndKeepsGoing(t *testing.T) {
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicSendRequest, Payload: []byte(`not json`)},
		{Id: "e2", Topic: topicSendRequest, Payload: []byte(`{"text":"no chat"}`)},
		{Id: "e3", Topic: topicSendRequest, Payload: []byte(`{"chat_id":123,"text":"first"}`)},
		{Id: "e4", Topic: topicSendRequest, Payload: []byte(`{"chat_id":123,"text":"second"}`)},
	}}
	f := &fakeSender{}

	testServer().watchSendRequests(context.Background(), stream, f)

	if f.calls != 2 {
		t.Fatalf("sent %d message(s), want 2 (the two well-formed requests)", f.calls)
	}
	if f.last == nil || f.last.Text != "second" {
		t.Errorf("last sent = %+v, want text \"second\"", f.last)
	}
}

// A send failure is likewise survivable — the loop continues to the next one.
func TestWatchSendRequestsSurvivesSendFailure(t *testing.T) {
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicSendRequest, Payload: []byte(`{"chat_id":123,"text":"boom"}`)},
		{Id: "e2", Topic: topicSendRequest, Payload: []byte(`{"chat_id":123,"text":"ok"}`)},
	}}
	f := &fakeSender{results: []error{errors.New("bad request, chat not found")}}

	testServer().watchSendRequests(context.Background(), stream, f)

	if f.calls != 2 {
		t.Fatalf("calls = %d, want 2 (the failure must not end the loop)", f.calls)
	}
}

// A cancelled context ends the loop promptly — this is the Stop path.
func TestWatchSendRequestsReturnsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicSendRequest, Payload: []byte(`{"chat_id":123,"text":"x"}`)},
	}}
	f := &fakeSender{results: []error{rateLimited(10)}}

	done := make(chan struct{})
	s := testServer()
	go func() {
		defer close(done)
		s.watchSendRequests(ctx, stream, f)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchSendRequests did not return after its context was cancelled")
	}
}

// The throttle is shared by the whole outbound loop, so it must be safe for
// concurrent use even though the loop itself is serial today.
func TestThrottleIsConcurrencySafe(t *testing.T) {
	th := newThrottle(0)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			th.reserve(fmt.Sprintf("chat-%d", i%5))
		}(i)
	}
	wg.Wait()
	if len(th.next) != 5 {
		t.Errorf("ledger holds %d chats, want 5", len(th.next))
	}
}
