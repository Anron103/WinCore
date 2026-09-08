package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// defaultModuleID is the id this binary assumes when Core did not name one:
// the historical compile-time constant, kept so a deployment that predates
// NEXUSCORE_MODULE_ID, or a hand-started process, behaves exactly as before.
const defaultModuleID = "telegram"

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

// Polling parameters. This module runs in polling mode, not webhook mode: it
// asks Telegram for updates over getUpdates and therefore needs no public
// HTTPS endpoint to run. Webhook mode is a later optimisation.
const (
	// pollTimeout is how long one getUpdates call may wait for an update.
	pollTimeout = 30 * time.Second

	// httpTimeout must exceed pollTimeout, or the HTTP client would abort
	// every long poll just before Telegram was going to answer it.
	httpTimeout = pollTimeout + 10*time.Second

	// initTimeout bounds the single getMe call the bot library makes while
	// connecting, which is what turns an invalid token or an unreachable
	// Telegram into a Start error instead of a module that looks up and does
	// nothing.
	initTimeout = 10 * time.Second
)

// allowedUpdates narrows what Telegram sends us to the update kinds this
// module publishes. Anything else — edits, reactions, join requests, callback
// queries — is not requested at all rather than fetched and dropped.
var allowedUpdates = bot.AllowedUpdates{"message", "channel_post"}

// server implements modulev1.ModuleServiceServer for the Telegram module.
//
// Everything Start acquires is held here and released by Stop: the connection
// back to Core, the bot and its poll loop, the outbound subscription, and the
// goroutines both of those feed. Nothing here panics — a Start failure is
// returned as an error, which Manager isolates from the rest of Core (see
// core module.go StartAll).
type server struct {
	modulev1.UnimplementedModuleServiceServer

	coreAddr string

	// throttle spaces outbound sends per chat. It belongs to the process, not
	// to one Start, so it is created with the server and never nil.
	throttle *throttle

	// mu guards the lifecycle fields below; only Start and Stop take it. The
	// goroutines Start launches deliberately capture what they need as
	// locals, so they never contend with Stop and cannot deadlock it.
	mu     sync.Mutex
	conn   *grpc.ClientConn
	bot    *bot.Bot
	cancel context.CancelFunc
	run    runState

	// polling and reachable are the two halves of "is polling currently
	// active", which is what HealthCheck reports: the poll loop is running,
	// and its most recent round trip to Telegram actually succeeded. Neither
	// alone is the truth — a loop that is spinning on DNS failures is running
	// but not working.
	polling   atomic.Bool
	reachable atomic.Bool
}

func newServer(coreAddr string) *server {
	return &server{coreAddr: coreAddr, throttle: newThrottle(perChatInterval)}
}

// runState tracks the in-flight work Stop has to wait for. Inbound handlers
// run on the bot library's own goroutines, so a plain WaitGroup would race
// with Stop's Wait; enter reports false once stopping has begun, which both
// prevents the Add-after-Wait race and stops new work from starting during
// shutdown.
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

// Start brings the module up: read the bot token from Core, connect to
// Telegram, begin publishing inbound messages, and begin watching for outbound
// send requests. It returns once all of that is in place — the long-running
// work is on this module's own goroutines, per the contract.
//
// Telegram being unreachable here is an ordinary failure, not an exceptional
// one: Start returns a clear error and does not retry indefinitely. Whatever
// it had already brought up is torn down first, so a failed Start leaves
// nothing running.
func (s *server) Start(ctx context.Context, _ *modulev1.StartRequest) (_ *modulev1.StartResponse, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.bot != nil {
		return nil, errors.New("telegram: already started")
	}
	s.run.reset()

	defer func() {
		if err != nil {
			s.teardownLocked(context.Background())
		}
	}()

	// 1. Core, first: without it there is no token and nowhere to publish.
	conn, err := grpc.NewClient(s.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("telegram: dial core: %w", err)
	}
	s.conn = conn
	core := modulev1.NewCoreServiceClient(conn)

	// 2. The bot token, over the contract, scoped to this module's namespace.
	token, err := s.botToken(ctx, core)
	if err != nil {
		return nil, err
	}

	// 3. The bot itself. Every error from here on is scrubbed of the token
	//    before it leaves this function, so a credential can never reach a log
	//    line or an error message returned to Core.
	//
	//    The context this module's long-running work derives from is the
	//    module's lifetime, not this RPC's — the RPC's is done as soon as
	//    Start returns.
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	b, err := bot.New(token, s.botOptions(core, token)...)
	if err != nil {
		// bot.New calls getMe, so this covers both an invalid token and an
		// unreachable Telegram. It is returned, not retried.
		return nil, fmt.Errorf("telegram: connect (is the bot token valid and api.telegram.org reachable?): %w",
			scrub(err, token))
	}
	s.bot = b

	// 4. The outbound half. The stream is opened here, synchronously, so a
	//    failure surfaces as a Start error and so no send request published
	//    immediately after Start can slip past an unestablished subscription.
	stream, err := core.SubscribeEvents(runCtx, &modulev1.SubscribeEventsRequest{Pattern: topicSendRequest})
	if err != nil {
		return nil, fmt.Errorf("telegram: subscribe %s: %w", topicSendRequest, err)
	}
	if !s.run.enter() {
		return nil, errors.New("telegram: stopping")
	}
	go func() {
		defer s.run.leave()
		s.watchSendRequests(runCtx, stream, b)
	}()

	// 5. The inbound half: the poll loop. bot.Start blocks until runCtx is
	//    cancelled, which is exactly what Stop does, so this goroutine is also
	//    the thing Stop waits for to know polling has ended.
	if !s.run.enter() {
		return nil, errors.New("telegram: stopping")
	}
	// getMe just succeeded, so Telegram is reachable as of now; the poll
	// watcher takes over maintaining this from here.
	s.reachable.Store(true)
	s.polling.Store(true)
	go func() {
		defer s.run.leave()
		defer s.polling.Store(false)
		b.Start(runCtx)
	}()

	log.Printf("telegram: started; polling for updates, publishing %s, watching %s",
		topicMessageReceived, topicSendRequest)
	return &modulev1.StartResponse{}, nil
}

// botOptions is the bot library's configuration for this module: polling
// timeouts, the update kinds we want, where inbound updates go, and — the
// reason this is not inline — a log path that cannot print the token and an
// HTTP client that reports whether polling is actually getting through.
func (s *server) botOptions(core modulev1.CoreServiceClient, token string) []bot.Option {
	client := &pollWatcher{
		inner:     &http.Client{Timeout: httpTimeout},
		reachable: &s.reachable,
	}
	return []bot.Option{
		bot.WithHTTPClient(pollTimeout, client),
		bot.WithCheckInitTimeout(initTimeout),
		bot.WithAllowedUpdates(allowedUpdates),
		bot.WithDefaultHandler(func(_ context.Context, b *bot.Bot, update *models.Update) {
			s.onUpdate(b, update, core)
		}),
		// The library's default errors handler logs the raw error, and a
		// request URL carries the token in its path — so this module supplies
		// its own, which scrubs first.
		bot.WithErrorsHandler(func(err error) {
			log.Printf("telegram: %v", scrub(err, token))
		}),
	}
}

// botToken reads the bot token from Core. A missing token is a plain,
// expected misconfiguration, reported as such — and neither branch can leak
// the value, since only the key name is ever formatted into the error.
func (s *server) botToken(ctx context.Context, core modulev1.CoreServiceClient) (string, error) {
	resp, err := core.GetSecret(ctx, &modulev1.GetSecretRequest{Key: secretBotToken})
	if err != nil {
		return "", fmt.Errorf("telegram: get secret %q: %w", secretBotToken, err)
	}
	if !resp.GetFound() || resp.GetValue() == "" {
		return "", fmt.Errorf("telegram: secret %q is not set; store the bot token in Core "+
			"(PUT /api/v1/secrets/%s) before starting this module", secretBotToken, secretBotToken)
	}
	return resp.GetValue(), nil
}

// onUpdate publishes one inbound Telegram message onto Core's bus. It runs on
// a bot-library goroutine, so it registers with runState: Stop waits for any
// in-flight publish and refuses new ones.
//
// The bot's own messages are skipped — publishing them would turn any message
// this module sends into an inbound event, and a reply rule built on those
// events into a loop.
func (s *server) onUpdate(b *bot.Bot, update *models.Update, core modulev1.CoreServiceClient) {
	msg := inboundMessage(update)
	if msg == nil {
		return
	}
	if b != nil && msg.From != nil && msg.From.ID == b.ID() {
		return
	}
	if !s.run.enter() {
		return
	}
	defer s.run.leave()

	payload, err := json.Marshal(newMessageReceived(msg))
	if err != nil {
		log.Printf("telegram: encode inbound message %d: %v", msg.ID, err)
		return
	}
	if _, err := core.PublishEvent(context.Background(), &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: topicMessageReceived, Payload: payload},
	}); err != nil {
		log.Printf("telegram: publish %s for message %d: %v", topicMessageReceived, msg.ID, err)
	}
}

// inboundMessage picks the message out of an update, or reports nil for an
// update kind this module does not publish. Only the kinds in allowedUpdates
// can arrive, but an update carrying none of them is still possible, so this
// never assumes.
func inboundMessage(update *models.Update) *models.Message {
	switch {
	case update == nil:
		return nil
	case update.Message != nil:
		return update.Message
	case update.ChannelPost != nil:
		return update.ChannelPost
	default:
		return nil
	}
}

// watchSendRequests consumes the outbound subscription until the module stops
// or Core closes the stream. One malformed or failed request is logged and
// dropped: the module keeps serving, because a bad publisher should not take
// the Telegram connection down with it.
//
// Sends are spaced per chat rather than fired at Telegram unbounded, and each
// one waits for its slot on a worker rather than on this loop — see
// maxInFlightSends.
// maxInFlightSends caps how many sends are in flight at once.
//
// Sends are handed to workers rather than made on the receive loop, because
// waiting on that loop is waiting on everything. throttle.wait spaces sends to
// one chat by 33ms, so 100 queued sends to one busy chat is ~3.3s during which
// nothing is received at all — and the bus subscriber buffer is 64 events and
// drops past it, so a long stall turns into silently discarded sends for every
// other chat. throttle.go's "different chats never waiting on each other" was
// true of reserve() and never of the loop that called it.
//
// The slot is still claimed on the receive loop, so the bound is unchanged. It
// is the waiting that moved. The pattern is modules/ai's.
const maxInFlightSends = 8

func (s *server) watchSendRequests(ctx context.Context, stream modulev1.CoreService_SubscribeEventsClient, snd sender) {
	slots := make(chan struct{}, maxInFlightSends)
	var wg sync.WaitGroup
	defer wg.Wait() // the receive loop ending must not abandon sends already accepted

	for {
		evt, err := stream.Recv()
		if err != nil {
			// A cancelled context is this module stopping, not a fault.
			if ctx.Err() == nil {
				log.Printf("telegram: %s subscription ended: %v", topicSendRequest, err)
			}
			return
		}
		req, err := parseSendRequest(evt.GetPayload())
		if err != nil {
			log.Printf("telegram: dropping event %s: %v", evt.GetId(), err)
			continue
		}
		// Reserved here, waited on there. reserve() never blocks, so the loop
		// stays hot, and reserving in arrival order is what keeps two sends to
		// one chat in that order.
		delay := s.throttle.reserve(req.ChatID.String())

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
		go func(req sendRequest, delay time.Duration) {
			defer wg.Done()
			defer s.run.leave()
			defer func() { <-slots }()

			if err := s.throttle.waitFor(ctx, delay); err != nil {
				return // ctx done: Stop is running.
			}
			if _, err := sendWithBackoff(ctx, snd, req); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("telegram: send to chat %s failed: %v", req.ChatID, err)
			}
		}(req, delay)
	}
}

// Stop releases everything Start acquired and returns only once the module is
// fully stopped: no poll loop, no subscription, and no goroutine of this
// module's still running.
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

	// Cancelling the run context is the whole of shutting the bot down: it
	// aborts the in-flight getUpdates request, ends the poll loop and the
	// library's update workers, and ends the outbound subscription. The
	// library has no Close.
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.bot = nil
	s.polling.Store(false)
	s.reachable.Store(false)

	// Only now wait: handlers already in flight are still publishing, and
	// they need the Core connection to still be open to finish.
	s.run.wg.Wait()

	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// HealthCheck reports whether polling is currently active — the poll loop
// running *and* its last round trip to Telegram having succeeded — which is
// the module's actual ability to do its job, not merely whether the process is
// alive.
func (s *server) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	return &modulev1.HealthCheckResponse{Healthy: s.polling.Load() && s.reachable.Load()}, nil
}

// scrub removes the bot token from an error's text. The bot library redacts
// the token from the request URLs it reports, but the constraint is that the
// token never appears in a log line or an error message, and the only way to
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
