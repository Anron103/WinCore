package discord

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"google.golang.org/grpc"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// The bot token must never reach a log line or an error message. scrub is the
// last line of defence for errors built outside this module.
func TestScrubRemovesToken(t *testing.T) {
	const token = "MTIzNDU2Nzg5.Gsecret.tokenvalue"
	err := fmt.Errorf("websocket: bad handshake, sent Authorization: Bot %s", token)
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

// The secret key must stay inside this module's own namespace, or Core's
// scope check (grpcmodule.checkKeyScope) rejects the read outright.
func TestSecretKeyIsScopedToThisModule(t *testing.T) {
	if secretBotToken != "discord.bot_token" {
		t.Fatalf("secretBotToken = %q, want discord.bot_token", secretBotToken)
	}
	if !strings.HasPrefix(secretBotToken, moduleID+".") || secretBotToken == moduleID+"." {
		t.Errorf("secretBotToken %q is outside the %q. namespace Core enforces", secretBotToken, moduleID)
	}
}

// HealthCheck reflects the Gateway connection, so a module that has not
// connected reports unhealthy rather than merely "process alive".
func TestHealthCheckReflectsGatewayState(t *testing.T) {
	s := &server{}
	resp, err := s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if resp.GetHealthy() {
		t.Error("healthy = true before the Gateway is open")
	}

	s.gatewayOpen.Store(true)
	resp, err = s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if !resp.GetHealthy() {
		t.Error("healthy = false while the Gateway is open")
	}

	s.gatewayOpen.Store(false)
	resp, _ = s.HealthCheck(context.Background(), &modulev1.HealthCheckRequest{})
	if resp.GetHealthy() {
		t.Error("healthy = true after the Gateway dropped")
	}
}

// Stop on a module that never started must be a clean no-op, not a panic or
// a nil dereference — Manager calls StopAll unconditionally.
func TestStopBeforeStartIsSafe(t *testing.T) {
	s := &server{coreAddr: "127.0.0.1:1"}
	if _, err := s.Stop(context.Background(), &modulev1.StopRequest{}); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Twice, because Start's failure unwind and Stop share the path.
	if _, err := s.Stop(context.Background(), &modulev1.StopRequest{}); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

// runState is what makes Stop able to wait for handlers that run on
// DiscordGo's goroutines without racing its own WaitGroup.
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
	var released sync.WaitGroup
	released.Add(1)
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
	released.Done()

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

// One malformed or failing send request must not take the module down: it is
// logged and dropped, and the next request is still delivered.
func TestWatchSendRequestsDropsBadEventsAndKeepsGoing(t *testing.T) {
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicSendRequest, Payload: []byte(`not json`)},
		{Id: "e2", Topic: topicSendRequest, Payload: []byte(`{"content":"no channel"}`)},
		{Id: "e3", Topic: topicSendRequest, Payload: []byte(`{"channel_id":"123","content":"first"}`)},
		{Id: "e4", Topic: topicSendRequest, Payload: []byte(`{"channel_id":"123","content":"second"}`)},
	}}
	f := &fakeSender{}

	s := &server{}
	s.watchSendRequests(context.Background(), stream, f)

	if f.calls != 2 {
		t.Fatalf("sent %d message(s), want 2 (the two well-formed requests)", f.calls)
	}
	// Both went out. Which one was *last* is no longer a property: sends are
	// dispatched to a bounded worker pool so the receive loop is not blocked by
	// a 429's Retry-After, and two workers genuinely overlap.
	sent := f.sent()
	slices.Sort(sent)
	if !slices.Equal(sent, []string{"first", "second"}) {
		t.Errorf("sent %v, want both well-formed requests", f.sent())
	}
}

// A send failure is likewise survivable — the loop continues to the next one.
func TestWatchSendRequestsSurvivesSendFailure(t *testing.T) {
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicSendRequest, Payload: []byte(`{"channel_id":"123","content":"boom"}`)},
		{Id: "e2", Topic: topicSendRequest, Payload: []byte(`{"channel_id":"123","content":"ok"}`)},
	}}
	f := &fakeSender{results: []error{errors.New("500 Internal Server Error")}}

	s := &server{}
	s.watchSendRequests(context.Background(), stream, f)

	if f.calls != 2 {
		t.Fatalf("calls = %d, want 2 (the failure must not end the loop)", f.calls)
	}
}

// A cancelled context ends the loop promptly — this is the Stop path.
func TestWatchSendRequestsReturnsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := &fakeStream{events: []*modulev1.Event{
		{Id: "e1", Topic: topicSendRequest, Payload: []byte(`{"channel_id":"123","content":"x"}`)},
	}}
	f := &fakeSender{results: []error{rateLimited(10 * time.Second)}}

	done := make(chan struct{})
	s := &server{}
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

// ---------------------------------------------------- inbound configuration

// Unset means read, which is what this module did before the switch existed.
// A default that silently turned the inbound half off would be a Core that
// looks healthy and never publishes.
func TestInboundEnabledDefaultsOn(t *testing.T) {
	t.Setenv(envInbound, "")
	on, err := inboundEnabled()
	if err != nil || !on {
		t.Fatalf("inboundEnabled() with %s empty = %v, %v; want true, nil", envInbound, on, err)
	}
	os.Unsetenv(envInbound)
	if on, err := inboundEnabled(); err != nil || !on {
		t.Fatalf("inboundEnabled() with %s unset = %v, %v; want true, nil", envInbound, on, err)
	}
}

func TestInboundEnabledParsesBothWays(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"false", false}, {"FALSE", false}, {"0", false}, {"f", false},
		{"true", true}, {"TRUE", true}, {"1", true}, {" false ", false},
	} {
		t.Setenv(envInbound, tc.raw)
		got, err := inboundEnabled()
		if err != nil || got != tc.want {
			t.Errorf("inboundEnabled() with %q = %v, %v; want %v, nil", tc.raw, got, err, tc.want)
		}
	}
}

// A typo must be refused, not read as "off". A misspelled "false" that quietly
// disabled reading would surface as Discord failing to deliver messages, which
// is the wrong place to go looking.
func TestInboundEnabledRefusesNonBoolean(t *testing.T) {
	for _, raw := range []string{"flase", "off", "yes", "no", "maybe"} {
		t.Setenv(envInbound, raw)
		if _, err := inboundEnabled(); err == nil {
			t.Errorf("inboundEnabled() accepted %q; a value it cannot read must be refused", raw)
		} else if !strings.Contains(err.Error(), envInbound) {
			t.Errorf("error for %q does not name the variable: %v", raw, err)
		}
	}
}

// The point of the switch: a send-only module must not ask Discord for a
// privileged intent, because passing one that is not enabled in the developer
// portal closes the Gateway with 4014 and fails Start.
func TestIntentsForSendOnlyAsksForNoPrivilege(t *testing.T) {
	if got := intentsFor(false); got&discordgo.IntentsMessageContent != 0 {
		t.Errorf("send-only intents %d still request Message Content", got)
	}
	if got := intentsFor(true); got&discordgo.IntentsMessageContent == 0 {
		t.Errorf("reading intents %d do not request Message Content, so content would arrive empty", got)
	}
	if got := intentsFor(true); got&discordgo.IntentsGuildMessages == 0 ||
		got&discordgo.IntentsDirectMessages == 0 {
		t.Errorf("reading intents %d do not cover both guild messages and DMs", got)
	}
}
