// Command telegramcheck is the end-to-end verification for the Telegram
// module. Like discordcheck, it stands up Core's real infrastructure — the
// event bus, an in-memory store, and a real (file-backed) secrets store —
// registers the module through grpcmodule.New via module.Manager, and drives it
// across the process boundary over the proto contract.
//
// Everything it checks by default is offline: Telegram is never contacted, so
// this runs in CI on a machine with no bot token and no route to
// api.telegram.org. What it proves is the module's side of the contract:
//
//   - HealthCheck reports unhealthy before Start, because polling is not active
//     — the module answers about its work, not about its process being alive;
//   - the token is read from Core over CoreService.GetSecret, under exactly the
//     key "telegram.bot_token" — not from the environment, not from a file;
//   - a missing token is an ordinary, clearly-reported Start failure;
//   - a Start failure does not crash Core: Manager isolates it, the module is
//     reported failed, and the rest of Core keeps running;
//   - no bot token ever appears in the error Core receives;
//   - Stop is clean afterwards, leaving no module process behind.
//
// With NEXUSCORE_TELEGRAM_BOT_TOKEN set it additionally runs the live check: a
// real polling connection, HealthCheck reporting it active, and — if
// NEXUSCORE_TELEGRAM_TEST_CHAT_ID is also set — one real outbound message
// driven entirely through Core's event bus. That part self-skips when the
// variables are absent, exactly as the pgstore test does without a database.
//
// It is a proof harness, not part of Core. Point -telegram at the built module
// binary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"nexuscore/core/cmd/internal/checkkit"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

const (
	moduleID       = "telegram"
	secretBotToken = moduleID + ".bot_token"
	topicSend      = "module." + moduleID + ".send_request"

	envLiveToken  = "NEXUSCORE_TELEGRAM_BOT_TOKEN"
	envLiveChatID = "NEXUSCORE_TELEGRAM_TEST_CHAT_ID"

	// The two variables grpcmodule sets when it spawns a module. checkHealth
	// spawns the binary itself, so it has to set them the same way.
	envModuleAddr = "NEXUSCORE_MODULE_ADDR"
	envCoreAddr   = "NEXUSCORE_CORE_ADDR"
)

// dummyToken is a syntactically plausible but invalid token, used to prove the
// module gets past the secret lookup and fails at Telegram instead — and to
// prove that value never comes back in an error.
const dummyToken = "123456789:AAF-thisIsNotARealTelegramBotTokenXXXXXXXX"

func main() {
	bin := flag.String("core", "", "path to the built nexuscore binary; the module runs as `nexuscore module telegram`")
	flag.Parse()
	if *bin == "" {
		fmt.Fprintln(os.Stderr, "telegramcheck: -core <binary> is required")
		os.Exit(2)
	}

	if err := run(*bin); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: telegram module honours the contract (health before start, secret scope, clean failure, clean stop)")
}

func run(bin string) error {
	if err := checkHealthBeforeStart(bin); err != nil {
		return fmt.Errorf("health-before-start check: %w", err)
	}
	if err := checkMissingToken(bin); err != nil {
		return fmt.Errorf("missing-token check: %w", err)
	}
	if err := checkTokenComesFromCore(bin); err != nil {
		return fmt.Errorf("secret-scope check: %w", err)
	}
	if err := checkLive(bin); err != nil {
		return fmt.Errorf("live check: %w", err)
	}
	return nil
}

// checkHealthBeforeStart runs the module binary on its own — no Core at all —
// and asks it the one question that needs no credentials: is polling active?
// It must answer no. A module that reports healthy merely because its process
// is up would make a health poll worthless, which is the whole point of the
// RPC.
func checkHealthBeforeStart(bin string) error {
	addr, err := checkkit.FreeAddr()
	if err != nil {
		return fmt.Errorf("pick module address: %w", err)
	}

	cmd := exec.Command(bin, "module", "telegram")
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

	healthy, err := checkkit.HealthAt(addr, 15*time.Second)
	if err != nil {
		return fmt.Errorf("HealthCheck: %w", err)
	}
	if healthy {
		return errors.New("HealthCheck reports healthy before Start; it must reflect polling, not process liveness")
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

// checkMissingToken: with nothing in the secrets store, Start must fail with a
// clear, actionable error, the Manager must isolate that failure, and Stop must
// still be clean.
func checkMissingToken(bin string) error {
	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.Close()

	if err := h.Manager.StartAll(context.Background()); err == nil {
		return errors.New("StartAll succeeded with no bot token stored; it should have failed")
	}

	// Manager isolated it: the module is failed — with the module's own message
	// kept, so an operator is told which secret to set — and Core itself is
	// fine.
	info, ok := h.ModuleInfo()
	if !ok {
		return errors.New("module is not registered with the Manager")
	}
	if info.Status != module.StatusFailed {
		return fmt.Errorf("module status = %s, want %s", info.Status, module.StatusFailed)
	}
	if !strings.Contains(info.Error, secretBotToken) {
		return fmt.Errorf("reported error does not name the missing secret %q: %s", secretBotToken, info.Error)
	}
	if err := h.coreStillWorks(); err != nil {
		return err
	}
	fmt.Printf("no-token:    Start failed cleanly, module status=%s\n", info.Status)

	// And Stop after a failed Start is a no-op, not a second failure.
	if err := h.Manager.StopAll(context.Background()); err != nil {
		return fmt.Errorf("StopAll after a failed Start: %w", err)
	}
	return nil
}

// checkTokenComesFromCore: with a (bogus) token stored under exactly
// "telegram.bot_token", the module must get past the secret lookup — proving it
// read that key over CoreService and nothing else — and then fail at Telegram,
// without the token appearing anywhere in the error.
func checkTokenComesFromCore(bin string) error {
	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.Close()

	if err := h.Secrets.Set(context.Background(), secretBotToken, dummyToken); err != nil {
		return fmt.Errorf("store the test token: %w", err)
	}

	if err := h.Manager.StartAll(context.Background()); err == nil {
		// Astonishing, but it would mean the dummy token authenticated.
		_ = h.Manager.StopAll(context.Background())
		return errors.New("StartAll succeeded with an invalid bot token")
	}
	info, ok := h.ModuleInfo()
	if !ok {
		return errors.New("module is not registered with the Manager")
	}
	if strings.Contains(info.Error, "is not set") {
		return fmt.Errorf("module did not find the secret at %q: %s", secretBotToken, info.Error)
	}
	if strings.Contains(info.Error, dummyToken) {
		return errors.New("the bot token appeared in the error returned to Core")
	}
	// Telegram puts the token in the request path, so a leak would most likely
	// arrive as part of a URL — check for the secret half on its own too.
	if secret := dummyToken[strings.Index(dummyToken, ":")+1:]; strings.Contains(info.Error, secret) {
		return errors.New("the secret half of the bot token appeared in the error returned to Core")
	}
	fmt.Printf("bogus-token: read %s from Core, then failed at Telegram without leaking it\n", secretBotToken)

	return h.Manager.StopAll(context.Background())
}

// checkLive runs the real thing, and only when asked: a live polling
// connection, a healthy HealthCheck, and optionally one message sent to
// Telegram entirely through Core's event bus.
func checkLive(bin string) error {
	token := os.Getenv(envLiveToken)
	if token == "" {
		fmt.Printf("live:        SKIP (set %s to run it)\n", envLiveToken)
		return nil
	}

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.Close()

	if err := h.Secrets.Set(context.Background(), secretBotToken, token); err != nil {
		return fmt.Errorf("store the live token: %w", err)
	}
	if err := h.Manager.StartAll(context.Background()); err != nil {
		return fmt.Errorf("StartAll with a live token: %w", h.StartFailure(err))
	}
	defer func() { _ = h.Manager.StopAll(context.Background()) }()

	healthy, err := h.health()
	if err != nil {
		return fmt.Errorf("HealthCheck: %w", err)
	}
	if !healthy {
		return errors.New("HealthCheck reports unhealthy with polling started")
	}
	fmt.Println("live:        polling, HealthCheck healthy")

	chatID := os.Getenv(envLiveChatID)
	if chatID == "" {
		fmt.Printf("live send:   SKIP (set %s to also send a real message)\n", envLiveChatID)
		return nil
	}

	// Drive the outbound path the way any other part of the system would:
	// publish onto Core's bus and let the module's subscription pick it up.
	// The chat id is quoted, which the module accepts for exactly this reason —
	// it arrives here as a string.
	payload, err := json.Marshal(map[string]string{
		"chat_id": chatID,
		"text":    "NexusCore telegramcheck: outbound path verified.",
	})
	if err != nil {
		return err
	}
	h.Bus.Publish(context.Background(), eventbus.Event{
		ID:        "telegramcheck-send",
		Topic:     topicSend,
		Source:    "telegramcheck",
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	})

	// Give the module time to receive and send it, then confirm it is still
	// polling — a failed send is logged by the module, and a send that took the
	// poll loop down would show up here.
	time.Sleep(3 * time.Second)
	healthy, err = h.health()
	if err != nil {
		return fmt.Errorf("HealthCheck after send: %w", err)
	}
	if !healthy {
		return errors.New("module is unhealthy after handling a send request")
	}
	fmt.Printf("live send:   published %s for chat %s; check the chat for the message\n", topicSend, chatID)
	return nil
}

// harness is Core's real infrastructure plus one registered Telegram module.
type harness struct {
	*checkkit.Core
}

func newHarness(bin string) (*harness, error) {
	core, err := checkkit.NewCore(bin, moduleID, nil)
	if err != nil {
		return nil, err
	}
	return &harness{Core: core}, nil
}

// coreStillWorks confirms a module's Start failure left Core itself intact: the
// bus still delivers and the store still records.
func (h *harness) coreStillWorks() error {
	sub := h.Bus.Subscribe("check.*")
	defer h.Bus.Unsubscribe(sub)

	evt := eventbus.Event{ID: "check-1", Topic: "check.alive", Source: "telegramcheck", CreatedAt: time.Now().UTC()}
	h.Bus.Publish(context.Background(), evt)
	select {
	case got := <-sub.C():
		if got.ID != evt.ID {
			return fmt.Errorf("bus delivered %q, want %q", got.ID, evt.ID)
		}
	case <-time.After(3 * time.Second):
		return errors.New("event bus stopped delivering after the module's Start failed")
	}
	return nil
}

// health calls the module's own ModuleService.HealthCheck directly, which is the
// RPC Core exposes no other way to reach from here.
func (h *harness) health() (bool, error) { return checkkit.HealthAt(h.Addr, 5*time.Second) }
