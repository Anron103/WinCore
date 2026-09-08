package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bwmarrin/discordgo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// defaultModuleID is the id this binary assumes when Core did not name one:
// the historical compile-time constant, kept so a deployment that predates
// NEXUSCORE_MODULE_ID, or a hand-started process, behaves exactly as before.
const defaultModuleID = "discord"

// moduleID is the id Core registered *this process* under. Core scopes the
// module's events, records and secrets to it, so it has to be the configured
// name and not a constant: two instances of this binary are two different
// modules, and each must publish into its own namespace. KB-45, and the
// resolution now lives in one place for every module (KB-20).
var moduleID = modulekit.ModuleID(defaultModuleID)

// secretBotToken is the only credential this module reads. It is fetched once
// per Start over CoreService.GetSecret — never from an environment variable
// or a config file — so the token lives in Core's secrets backend and crosses
// only the module boundary Core itself authenticates.
var secretBotToken = moduleID + ".bot_token"

// envInbound turns the inbound half off. Unset means on, which is what this
// module has always done.
// settingInbound is the setting's name; modulekit turns it into
// NEXUSCORE_<THIS INSTANCE>_INBOUND so two bots can differ, falling back to
// envInbound for a module running under its own name.
const settingInbound = "inbound"

const envInbound = "NEXUSCORE_DISCORD_INBOUND"

// inboundIntents are what the inbound half needs: messages in guild channels
// and in DMs, plus the privileged Message Content intent, without which
// Discord delivers empty Content for every message the bot did not send, was
// not mentioned in, and did not receive as a DM. Reading those is the entire
// point of the inbound half, so it asks for the intent rather than running
// degraded and publishing blanks.
//
// Message Content must also be enabled for the application in the Discord
// developer portal. Passing a privileged intent that is not enabled there does
// not warn — Discord closes the connection with code 4014 and Start fails. See
// README.md.
const inboundIntents = discordgo.IntentsGuildMessages |
	discordgo.IntentsDirectMessages |
	discordgo.IntentsMessageContent

// intentsFor is what the module identifies with, given whether it is reading.
//
// A send-only Core needs no intents at all: messages go out over the REST API,
// and the Gateway connection exists only because Discord requires a session.
// Asking for privileged intents it will never use would force an operator
// through the developer-portal approval — and, past 10,000 users, a review —
// to run a module that does not read anything.
func intentsFor(inbound bool) discordgo.Intent {
	if inbound {
		return inboundIntents
	}
	return discordgo.IntentsNone
}

// inboundEnabled reads envInbound. An unparseable value is refused rather than
// defaulted: silently reading "flase" as "off" would turn a typo into a Core
// that is quietly deaf, and the failure would look like Discord not delivering.
func inboundEnabled() (bool, error) {
	raw, envInbound := modulekit.SettingFrom(os.Getenv, moduleID, defaultModuleID, settingInbound)
	ok := raw != ""
	if !ok || strings.TrimSpace(raw) == "" {
		return true, nil
	}
	on, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, fmt.Errorf("discord: %s=%q is not a boolean; use true or false", envInbound, raw)
	}
	return on, nil
}

// server implements modulev1.ModuleServiceServer for the Discord module.
//
// Everything Start acquires is held here and released by Stop: the connection
// back to Core, the Discord session, the outbound subscription, and the
// goroutines both of those feed. Nothing here panics — a Start failure is
// returned as an error, which Manager isolates from the rest of Core (see
// core module.go StartAll).
type server struct {
	modulev1.UnimplementedModuleServiceServer

	coreAddr string

	// mu guards the lifecycle fields below; only Start and Stop take it. The
	// goroutines Start launches deliberately capture what they need as
	// locals, so they never contend with Stop and cannot deadlock it.
	mu      sync.Mutex
	conn    *grpc.ClientConn
	session *discordgo.Session
	cancel  context.CancelFunc
	run     runState

	// gatewayOpen reflects the live Gateway connection and is what
	// HealthCheck reports. DiscordGo has no public "is connected" accessor,
	// so it is tracked from the Connect/Disconnect events it emits, which is
	// the actual connection state rather than a guess based on Open having
	// once succeeded.
	gatewayOpen atomic.Bool
}

// runState tracks the in-flight work Stop has to wait for. Handlers run on
// DiscordGo's own goroutines, so a plain WaitGroup would race with Stop's
// Wait; enter reports false once stopping has begun, which both prevents the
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

// Start brings the module up: read the bot token from Core, open the Discord
// Gateway, begin publishing inbound messages, and begin watching for outbound
// send requests. It returns once all of that is in place — the long-running
// work is on this module's own goroutines, per the contract.
//
// Discord being unreachable here is an ordinary failure, not an exceptional
// one: Start returns a clear error and does not retry indefinitely. Whatever
// it had already brought up is torn down first, so a failed Start leaves
// nothing running.
func (s *server) Start(ctx context.Context, _ *modulev1.StartRequest) (_ *modulev1.StartResponse, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.session != nil {
		return nil, errors.New("discord: already started")
	}
	s.run.reset()

	// Configuration before anything is acquired: a bad value here must fail
	// before a token is read, not after a Gateway connection is open.
	inbound, err := inboundEnabled()
	if err != nil {
		return nil, err
	}

	defer func() {
		if err != nil {
			s.teardownLocked(context.Background())
		}
	}()

	// 1. Core, first: without it there is no token and nowhere to publish.
	conn, err := grpc.NewClient(s.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("discord: dial core: %w", err)
	}
	s.conn = conn
	core := modulev1.NewCoreServiceClient(conn)

	// 2. The bot token, over the contract, scoped to this module's namespace.
	token, err := s.botToken(ctx, core)
	if err != nil {
		return nil, err
	}

	// 3. The Discord session. Every error from here on is scrubbed of the
	//    token before it leaves this function, so a credential can never
	//    reach a log line or an error message returned to Core.
	session, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("discord: new session: %w", scrub(err, token))
	}
	session.Identify.Intents = intentsFor(inbound)
	// Retry 429s in sendWithBackoff rather than in DiscordGo's uninterruptible
	// time.Sleep — see backoff.go.
	session.ShouldRetryOnRateLimit = false
	session.LogLevel = discordgo.LogWarning

	session.AddHandler(func(*discordgo.Session, *discordgo.Connect) { s.gatewayOpen.Store(true) })
	session.AddHandler(func(*discordgo.Session, *discordgo.Disconnect) { s.gatewayOpen.Store(false) })
	// Registered only when reading. With the intent not requested, Discord
	// sends no MESSAGE_CREATE for guild channels anyway, and a handler that
	// could only ever publish blank content is worse than no handler.
	if inbound {
		session.AddHandler(func(sess *discordgo.Session, m *discordgo.MessageCreate) {
			s.onMessage(sess, m, core)
		})
	}

	if err := session.Open(); err != nil {
		return nil, fmt.Errorf("discord: open gateway (is the bot token valid and Discord reachable?): %w",
			scrub(err, token))
	}
	s.session = session
	s.gatewayOpen.Store(true)

	// 4. The outbound half. The stream is opened here, synchronously, so a
	//    failure surfaces as a Start error and so no send request published
	//    immediately after Start can slip past an unestablished subscription.
	//    Its context is the module's lifetime, not this RPC's.
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	stream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: topicSendRequest})
	if err != nil {
		return nil, fmt.Errorf("discord: subscribe %s: %w", topicSendRequest, err)
	}
	if !s.run.enter() {
		return nil, errors.New("discord: stopping")
	}
	go func() {
		defer s.run.leave()
		s.watchSendRequests(runCtx, stream, session)
	}()

	if inbound {
		log.Printf("discord: started; publishing %s, watching %s", topicMessageReceived, topicSendRequest)
	} else {
		log.Printf("discord: started send-only (%s=false); watching %s, publishing nothing",
			envInbound, topicSendRequest)
	}
	return &modulev1.StartResponse{}, nil
}

// botToken reads the bot token from Core. A missing token is a plain,
// expected misconfiguration, reported as such — and neither branch can leak
// the value, since only the key name is ever formatted into the error.
func (s *server) botToken(ctx context.Context, core modulev1.CoreServiceClient) (string, error) {
	resp, err := core.GetSecret(ctx, &modulev1.GetSecretRequest{Key: secretBotToken})
	if err != nil {
		return "", fmt.Errorf("discord: get secret %q: %w", secretBotToken, err)
	}
	if !resp.GetFound() || resp.GetValue() == "" {
		return "", fmt.Errorf("discord: secret %q is not set; store the bot token in Core "+
			"(PUT /api/v1/secrets/%s) before starting this module", secretBotToken, secretBotToken)
	}
	return resp.GetValue(), nil
}

// onMessage publishes one inbound Discord message onto Core's bus. It runs on
// a DiscordGo goroutine, so it registers with runState: Stop waits for any
// in-flight publish and refuses new ones.
//
// The bot's own messages are skipped — publishing them would turn any message
// this module sends into an inbound event, and a reply rule built on those
// events into a loop.
func (s *server) onMessage(sess *discordgo.Session, m *discordgo.MessageCreate, core modulev1.CoreServiceClient) {
	if m == nil || m.Message == nil {
		return
	}
	if sess != nil && sess.State != nil && sess.State.User != nil &&
		m.Author != nil && m.Author.ID == sess.State.User.ID {
		return
	}
	if !s.run.enter() {
		return
	}
	defer s.run.leave()

	payload, err := json.Marshal(newMessageReceived(m.Message))
	if err != nil {
		log.Printf("discord: encode inbound message %s: %v", m.ID, err)
		return
	}
	if _, err := core.PublishEvent(context.Background(), &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: topicMessageReceived, Payload: payload},
	}); err != nil {
		log.Printf("discord: publish %s for message %s: %v", topicMessageReceived, m.ID, err)
	}
}

// watchSendRequests consumes the outbound subscription until the module stops
// or Core closes the stream. One malformed or failed request is logged and
// dropped: the module keeps serving, because a bad publisher should not take
// the Discord connection down with it.
// maxInFlightSends caps how many sends are in flight at once.
//
// Sends are handed to workers rather than made on the receive loop for
// telegram's reason, which applies harder here: sendWithBackoff honours a 429's
// Retry-After and that reaches 30 seconds, during which the loop received
// nothing at all — and the bus subscriber buffer is 64 events and drops past
// it, so one rate-limited channel silently discarded every other channel's
// sends. The pattern is modules/ai's.
const maxInFlightSends = 8

func (s *server) watchSendRequests(ctx context.Context, stream modulev1.CoreService_SubscribeEventsClient, sess sender) {
	slots := make(chan struct{}, maxInFlightSends)
	var wg sync.WaitGroup
	defer wg.Wait() // the receive loop ending must not abandon sends already accepted

	for {
		evt, err := stream.Recv()
		if err != nil {
			// A cancelled context is this module stopping, not a fault.
			if ctx.Err() == nil {
				log.Printf("discord: %s subscription ended: %v", topicSendRequest, err)
			}
			return
		}
		req, err := parseSendRequest(evt.GetPayload())
		if err != nil {
			log.Printf("discord: dropping event %s: %v", evt.GetId(), err)
			continue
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
		wg.Add(1)
		go func(req sendRequest) {
			defer wg.Done()
			defer s.run.leave()
			defer func() { <-slots }()

			if _, err := sendWithBackoff(ctx, sess, req); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("discord: send to channel %s failed: %v", req.ChannelID, err)
			}
		}(req)
	}
}

// Stop releases everything Start acquired and returns only once the module is
// fully stopped: no Gateway connection, no subscription, and no goroutine of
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
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.session != nil {
		// Close returns once the Gateway connection and DiscordGo's own
		// listener goroutines are gone.
		if err := s.session.Close(); err != nil {
			log.Printf("discord: close gateway: %v", err)
		}
		s.session = nil
	}
	s.gatewayOpen.Store(false)

	// Only now wait: handlers already in flight are still publishing, and
	// they need the Core connection to still be open to finish.
	s.run.wg.Wait()

	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// HealthCheck reports whether the Gateway connection is currently open, which
// is the module's actual ability to do its job — not merely whether the
// process is alive.
func (s *server) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	return &modulev1.HealthCheckResponse{Healthy: s.gatewayOpen.Load()}, nil
}

// scrub removes the bot token from an error's text. DiscordGo is not known to
// echo credentials into its errors, but the constraint is that the token
// never appears in a log line or an error message, and the only way to
// guarantee that for an error built elsewhere is to check.
func scrub(err error, token string) error {
	if err == nil || token == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, token) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, token, "<redacted>"))
}
