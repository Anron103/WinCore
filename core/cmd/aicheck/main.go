// Command aicheck is the end-to-end verification for the AI module. Like
// discordcheck and telegramcheck, it stands up Core's real infrastructure — the
// event bus, an in-memory store, and a real (file-backed) secrets store —
// registers the module through grpcmodule.New via module.Manager, and drives it
// across the process boundary over the proto contract.
//
// Everything it checks by default is offline. No AI provider is contacted: the
// module is pointed at a fake OpenAI-compatible endpoint this harness serves on
// loopback, which is exactly what "provider-agnostic, configurable base URL"
// buys — the whole round trip can be exercised in CI on a machine with no API
// key and no route to any provider. What it proves:
//
//   - HealthCheck reports unhealthy before Start, because the module answers
//     about its ability to serve a completion, not about its process being up;
//   - a missing base URL / model is an ordinary, clearly-reported Start failure,
//     naming the environment variable that is missing;
//   - the API key is read from Core over CoreService.GetSecret, under exactly
//     the key "ai.api_key" — proven by the bearer token the fake provider sees;
//   - a missing key is likewise a clean Start failure, which Manager isolates:
//     the module is reported failed and the rest of Core keeps running;
//   - the full trigger loop works — a "module.ai.completion_request" event on
//     Core's real bus produces a "module.ai.completion_result" event carrying
//     the completion and the request's id, on the bus *and* in the store;
//   - a provider failure becomes a failed result event rather than silence or a
//     crashed module, and HealthCheck notices;
//   - the API key never appears in that result, even when the provider echoes
//     it back in its own error body;
//   - Stop is clean, leaving no module process behind.
//
// With NEXUSCORE_AI_TEST_BASE_URL, NEXUSCORE_AI_TEST_MODEL and
// NEXUSCORE_AI_TEST_API_KEY set it additionally runs one real completion
// against a real provider. That part self-skips when the variables are absent,
// exactly as the pgstore test does without a database.
//
// It is a proof harness, not part of Core. Point -ai at the built module binary.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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
	moduleID     = "ai"
	secretAPIKey = moduleID + ".api_key"
	topicRequest = "module." + moduleID + ".completion_request"
	topicResult  = "module." + moduleID + ".completion_result"

	// The module's own non-secret configuration, handed over at spawn time.
	// grpcmodule spawns with os.Environ(), so setting them here is what a
	// deployment does by setting them on Core.
	envBaseURL = "NEXUSCORE_AI_BASE_URL"
	envModel   = "NEXUSCORE_AI_MODEL"

	// The opt-in live check: a real provider, a real key, a real model.
	envLiveBaseURL = "NEXUSCORE_AI_TEST_BASE_URL"
	envLiveModel   = "NEXUSCORE_AI_TEST_MODEL"
	envLiveKey     = "NEXUSCORE_AI_TEST_API_KEY"

	// The two variables grpcmodule sets when it spawns a module.
	// checkHealthBeforeStart spawns the binary itself, so it sets them the
	// same way.
	envModuleAddr = "NEXUSCORE_MODULE_ADDR"
	envCoreAddr   = "NEXUSCORE_CORE_ADDR"
)

// dummyKey is a plausible but worthless API key. Nothing real ever sees it —
// the fake provider accepts anything — so its job is to prove where the module
// read the key from, and that it never comes back out.
const dummyKey = "sk-aicheck-notARealApiKey-0123456789"

const testModel = "aicheck-model"

func main() {
	bin := flag.String("core", "", "path to the built nexuscore binary; the module runs as `nexuscore module ai`")
	flag.Parse()
	if *bin == "" {
		fmt.Fprintln(os.Stderr, "aicheck: -core <binary> is required")
		os.Exit(2)
	}

	if err := run(*bin); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: ai module honours the contract (health before start, secret scope, request/result loop, failure as a result, clean stop)")
}

func run(bin string) error {
	if err := checkHealthBeforeStart(bin); err != nil {
		return fmt.Errorf("health-before-start check: %w", err)
	}
	if err := checkMissingConfig(bin); err != nil {
		return fmt.Errorf("missing-configuration check: %w", err)
	}
	if err := checkMissingKey(bin); err != nil {
		return fmt.Errorf("missing-key check: %w", err)
	}
	if err := checkRoundTrip(bin); err != nil {
		return fmt.Errorf("round-trip check: %w", err)
	}
	if err := checkLive(bin); err != nil {
		return fmt.Errorf("live check: %w", err)
	}
	return nil
}

// checkHealthBeforeStart runs the module binary on its own — no Core, no
// provider — and asks it the one question that needs neither: can it serve a
// completion? It must answer no. A module that reports healthy merely because
// its process is up would make a health poll worthless, which is the whole
// point of the RPC.
func checkHealthBeforeStart(bin string) error {
	addr, err := freeAddr()
	if err != nil {
		return fmt.Errorf("pick module address: %w", err)
	}

	cmd := exec.Command(bin, "module", "ai")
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
		return errors.New("HealthCheck reports healthy before Start; it must reflect the ability to serve a completion, not process liveness")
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

// checkMissingConfig: with no base URL in the environment, Start must fail with
// a message naming the variable — the module deliberately has no default,
// because a default base URL would be the vendor lock-in it exists to avoid.
func checkMissingConfig(bin string) error {
	os.Unsetenv(envBaseURL)
	os.Unsetenv(envModel)

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.close()

	if err := h.mgr.StartAll(context.Background()); err == nil {
		return fmt.Errorf("StartAll succeeded with %s unset; it should have failed", envBaseURL)
	}
	info, ok := h.moduleInfo()
	if !ok {
		return errors.New("module is not registered with the Manager")
	}
	if info.Status != module.StatusFailed {
		return fmt.Errorf("module status = %s, want %s", info.Status, module.StatusFailed)
	}
	if !strings.Contains(info.Error, envBaseURL) {
		return fmt.Errorf("reported error does not name the missing variable %s: %s", envBaseURL, info.Error)
	}
	if err := h.coreStillWorks(); err != nil {
		return err
	}
	fmt.Printf("no-config:   Start failed cleanly naming %s, module status=%s\n", envBaseURL, info.Status)
	return h.mgr.StopAll(context.Background())
}

// checkMissingKey: configured but with nothing in the secrets store, Start must
// fail with a clear, actionable error, the Manager must isolate that failure,
// and Stop must still be clean.
func checkMissingKey(bin string) error {
	// A configured but unreachable endpoint: the key is read before the
	// provider is ever called, so nothing dials this.
	os.Setenv(envBaseURL, "http://127.0.0.1:1/v1")
	os.Setenv(envModel, testModel)

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.close()

	if err := h.mgr.StartAll(context.Background()); err == nil {
		return errors.New("StartAll succeeded with no API key stored; it should have failed")
	}
	info, ok := h.moduleInfo()
	if !ok {
		return errors.New("module is not registered with the Manager")
	}
	if info.Status != module.StatusFailed {
		return fmt.Errorf("module status = %s, want %s", info.Status, module.StatusFailed)
	}
	if !strings.Contains(info.Error, secretAPIKey) {
		return fmt.Errorf("reported error does not name the missing secret %q: %s", secretAPIKey, info.Error)
	}
	if err := h.coreStillWorks(); err != nil {
		return err
	}
	fmt.Printf("no-key:      Start failed cleanly naming %s, module status=%s\n", secretAPIKey, info.Status)

	// And Stop after a failed Start is a no-op, not a second failure.
	if err := h.mgr.StopAll(context.Background()); err != nil {
		return fmt.Errorf("StopAll after a failed Start: %w", err)
	}
	return nil
}

// checkRoundTrip is the whole of Plan F in one pass, offline: point the module
// at a fake OpenAI-compatible endpoint, publish a completion request on Core's
// real bus, and require the completion to come back as an event correlated with
// it. Then make the provider fail and require *that* to come back as an event
// too — a caller waiting on a completion has to see failure, not silence.
func checkRoundTrip(bin string) error {
	provider := newFakeProvider()
	defer provider.Close()

	os.Setenv(envBaseURL, provider.BaseURL())
	os.Setenv(envModel, testModel)

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.close()

	if err := h.secrets.Set(context.Background(), secretAPIKey, dummyKey); err != nil {
		return fmt.Errorf("store the test API key: %w", err)
	}
	if err := h.mgr.StartAll(context.Background()); err != nil {
		return fmt.Errorf("StartAll with a configured provider: %w", err)
	}

	sub := h.bus.Subscribe(topicResult)
	defer h.bus.Unsubscribe(sub)

	// 1. The success path.
	provider.reply("the completion text")
	res, evt, err := h.requestAndAwait(sub, "aicheck-req-1",
		[]byte(`{"request_id":"aicheck-1","prompt":"is this thing on?","max_tokens":32}`), 30*time.Second)
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("result is a failure: %s", res.Error)
	}
	if res.Completion != "the completion text" {
		return fmt.Errorf("completion = %q, want the provider's answer", res.Completion)
	}
	if res.RequestID != "aicheck-1" {
		return fmt.Errorf("request_id = %q, want the request's own id", res.RequestID)
	}
	if res.EventID != "aicheck-req-1" {
		return fmt.Errorf("event_id = %q, want the request event's id", res.EventID)
	}
	if res.Model != testModel {
		return fmt.Errorf("model = %q, want the configured %q", res.Model, testModel)
	}
	// Core assigns the source from the identity it gave the module, never from
	// anything the module sent.
	if evt.Source != moduleID {
		return fmt.Errorf("result event source = %q, want %q", evt.Source, moduleID)
	}
	// The bearer token the provider saw is the proof of where the key came
	// from: it was never in the module's environment, only in Core's secrets
	// store under exactly secretAPIKey.
	if got := provider.lastAuth(); got != "Bearer "+dummyKey {
		return fmt.Errorf("provider saw Authorization %q; the key must come from Core under %q", got, secretAPIKey)
	}
	if got := provider.lastModel(); got != testModel {
		return fmt.Errorf("provider was sent model %q, want %q", got, testModel)
	}
	if err := h.resultInStore(evt.ID); err != nil {
		return err
	}
	healthy, err := h.health()
	if err != nil {
		return fmt.Errorf("HealthCheck: %w", err)
	}
	if !healthy {
		return errors.New("HealthCheck reports unhealthy after a successful completion")
	}
	fmt.Printf("round-trip:  %s -> %s, completion returned on the bus and in the store, HealthCheck healthy\n",
		topicRequest, topicResult)

	// 2. The failure path. The fake provider answers 500 *and* quotes the key
	//    back, which is the unhelpful-but-real shape that would leak a
	//    credential into an event if the module did not scrub it.
	provider.fail(http.StatusInternalServerError, "aicheck injected failure; rejected key "+dummyKey)
	res, _, err = h.requestAndAwait(sub, "aicheck-req-2", []byte(`{"prompt":"this one fails"}`), 30*time.Second)
	if err != nil {
		return err
	}
	if res.OK {
		return errors.New("result reports success though the provider returned 500")
	}
	// No request_id of its own, so it correlates by the event id.
	if res.RequestID != "aicheck-req-2" {
		return fmt.Errorf("request_id = %q, want the event id as the fallback correlation id", res.RequestID)
	}
	if res.Error == "" {
		return errors.New("failed result carries no error message")
	}
	if strings.Contains(res.Error, dummyKey) {
		return errors.New("the API key appeared in a published result event")
	}
	if !strings.Contains(res.Error, "<redacted>") {
		return fmt.Errorf("failed result did not redact the echoed key: %s", res.Error)
	}
	fmt.Printf("failure:     provider 500 became a failed %s (ok=false), key redacted, module still serving\n", topicResult)

	// A provider returning 5xx is a provider that cannot be used, and
	// HealthCheck has to say so rather than keep reporting healthy.
	if healthy, err = h.health(); err != nil {
		return fmt.Errorf("HealthCheck after the failure: %w", err)
	} else if healthy {
		return errors.New("HealthCheck still reports healthy after the provider returned 5xx")
	}
	if err := h.coreStillWorks(); err != nil {
		return err
	}
	return h.mgr.StopAll(context.Background())
}

// checkLive runs one real completion, and only when asked.
func checkLive(bin string) error {
	baseURL, model, key := os.Getenv(envLiveBaseURL), os.Getenv(envLiveModel), os.Getenv(envLiveKey)
	if baseURL == "" || key == "" {
		fmt.Printf("live:        SKIP (set %s, %s and %s to run it)\n", envLiveBaseURL, envLiveModel, envLiveKey)
		return nil
	}
	if model == "" {
		return fmt.Errorf("%s is set but %s is not; a model name is required", envLiveBaseURL, envLiveModel)
	}

	os.Setenv(envBaseURL, baseURL)
	os.Setenv(envModel, model)

	h, err := newHarness(bin)
	if err != nil {
		return err
	}
	defer h.close()

	if err := h.secrets.Set(context.Background(), secretAPIKey, key); err != nil {
		return fmt.Errorf("store the live API key: %w", err)
	}
	if err := h.mgr.StartAll(context.Background()); err != nil {
		return fmt.Errorf("StartAll against the live provider: %w", h.startFailure(err))
	}
	defer func() { _ = h.mgr.StopAll(context.Background()) }()

	sub := h.bus.Subscribe(topicResult)
	defer h.bus.Unsubscribe(sub)

	res, _, err := h.requestAndAwait(sub, "aicheck-live-1",
		[]byte(`{"request_id":"aicheck-live","prompt":"Reply with exactly: NexusCore aicheck OK","max_tokens":32}`),
		3*time.Minute)
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("live completion failed: %s", res.Error)
	}
	if strings.Contains(res.Error, key) || strings.Contains(res.Completion, key) {
		return errors.New("the live API key appeared in the result event")
	}
	fmt.Printf("live:        %s answered with model %s: %q\n", baseURL, res.Model, truncate(res.Completion, 80))
	return nil
}

// completionResult mirrors the module's published payload. It is redeclared
// here rather than imported because the module is a separate Go module with its
// own go.mod — which is the point of the boundary — so this harness reads the
// event exactly as any other consumer would: from the documented JSON shape.
type completionResult struct {
	RequestID  string `json:"request_id"`
	EventID    string `json:"event_id"`
	OK         bool   `json:"ok"`
	Completion string `json:"completion"`
	Model      string `json:"model"`
	Error      string `json:"error"`
}

// requestAndAwait publishes one completion request and waits for its result,
// republishing the same event if nothing has come back yet.
//
// The republish is not politeness, it is working around a real gap: a module's
// CoreService.SubscribeEvents call returns a stream to the module as soon as the
// RPC is *sent*, so the module's Start can return before Core's handler has
// actually taken out the bus subscription. A request published in that window is
// delivered to nobody. Microseconds in practice, but this harness publishes
// immediately after StartAll, which is precisely the window — and the retry
// carries the same event id, so a duplicate delivery produces an identical
// result rather than a second, differently-correlated one.
//
// Core does signal readiness — SubscribeEvents sends a header once the bus
// subscription exists (grpcmodule.SubscribeReadyHeader, KB-11) — but that is
// the *module's* stream, and this harness is a different process. The loop goes
// when a module waits on the header for the subscription its requests arrive
// on. None does: obsidian and notepadpp wait on it only for the census, on
// their read stream, and ai does not wait at all.
//
// Results are matched on event_id, so a duplicate answer to an earlier phase's
// request is skipped rather than mistaken for this one's.
func (h *harness) requestAndAwait(sub eventbus.Subscription, id string, payload []byte, timeout time.Duration) (completionResult, eventbus.Event, error) {
	const republishEvery = 2 * time.Second

	deadline := time.Now().Add(timeout)
	h.publishRequest(id, payload)
	for {
		wait := republishEvery
		if remaining := time.Until(deadline); remaining < wait {
			wait = remaining
		}
		select {
		case evt := <-sub.C():
			var res completionResult
			if err := json.Unmarshal(evt.Payload, &res); err != nil {
				return completionResult{}, evt, fmt.Errorf("decode %s payload: %w", topicResult, err)
			}
			if res.EventID != id {
				continue // a duplicate answer to an earlier request.
			}
			return res, evt, nil
		case <-time.After(wait):
			if time.Now().After(deadline) {
				return completionResult{}, eventbus.Event{},
					fmt.Errorf("no %s event for %s within %s", topicResult, id, timeout)
			}
			h.publishRequest(id, payload)
		}
	}
}

// fakeProvider is an OpenAI-compatible chat-completions endpoint that answers
// whatever it is told to. It is what makes the whole request/result loop
// testable offline — the module is provider-agnostic by design, so "some other
// endpoint" is a supported configuration, not a workaround.
type fakeProvider struct {
	srv *httptest.Server

	mu         sync.Mutex
	auth       string
	model      string
	completion string
	status     int
	failBody   string
}

func newFakeProvider() *fakeProvider {
	p := &fakeProvider{completion: "ok"}
	p.srv = httptest.NewServer(http.HandlerFunc(p.handle))
	return p
}

func (p *fakeProvider) handle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	p.mu.Lock()
	p.auth = r.Header.Get("Authorization")
	p.model = body.Model
	status, failBody, completion := p.status, p.failBody, p.completion
	p.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": failBody}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": body.Model,
		"choices": []map[string]any{
			{"message": map[string]string{"role": "assistant", "content": completion}},
		},
	})
}

// BaseURL is what the module is configured with: a base, not the full route —
// the module appends /chat/completions itself.
func (p *fakeProvider) BaseURL() string { return p.srv.URL + "/v1" }

func (p *fakeProvider) reply(completion string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.completion, p.status, p.failBody = completion, 0, ""
}

func (p *fakeProvider) fail(status int, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.failBody = status, message
}

func (p *fakeProvider) lastAuth() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.auth
}

func (p *fakeProvider) lastModel() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.model
}

func (p *fakeProvider) Close() { p.srv.Close() }

// harness is Core's real infrastructure plus one registered AI module.
type harness struct {
	bus     *eventbus.Bus
	store   *memstore.Store
	secrets secrets.Store
	mgr     *module.Manager
	addr    string
	tmpDir  string
}

func newHarness(bin string) (*harness, error) {
	tmpDir, err := os.MkdirTemp("", "aicheck")
	if err != nil {
		return nil, fmt.Errorf("temp dir: %w", err)
	}

	// A real Core secrets backend, forced to the file store so this needs no
	// OS keyring — the same choice a headless server makes.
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

	bus := eventbus.New(0)
	st := memstore.New()
	mgr := module.NewManager(module.Deps{
		Bus:     bus,
		Store:   st,
		Secrets: secretStore,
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
		Command:     []string{bin, "module", "ai"},
		DialTimeout: 30 * time.Second,
	})
	if err := mgr.Register(proxy); err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("register: %w", err)
	}

	return &harness{bus: bus, store: st, secrets: secretStore, mgr: mgr, addr: addr, tmpDir: tmpDir}, nil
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

// startFailure replaces Manager.StartAll's error with the module's own.
// StartAll reports only which modules failed, which is right for Core — it
// starts the rest and logs each error — and useless as a harness's entire
// output. The Manager records the real reason against the module; this reads
// it back. See the same function in discordcheck.
func (h *harness) startFailure(err error) error {
	info, ok := h.moduleInfo()
	if !ok || info.Error == "" {
		return err
	}
	return fmt.Errorf("%w — the module reported: %s", err, info.Error)
}

// publishRequest drives the module the way any other part of the system would:
// an event on Core's real bus, which reaches the module over its subscription.
func (h *harness) publishRequest(id string, payload []byte) {
	h.bus.Publish(context.Background(), eventbus.Event{
		ID:        id,
		Topic:     topicRequest,
		Source:    "aicheck",
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	})
}

// resultInStore confirms the module's result was persisted as well as
// delivered — Core's PublishEvent does both, and a consumer that reads
// GET /api/v1/events has to find it there.
func (h *harness) resultInStore(id string) error {
	events, err := h.store.ListEvents(context.Background(), 0)
	if err != nil {
		return fmt.Errorf("list stored events: %w", err)
	}
	for _, e := range events {
		if e.ID == id {
			return nil
		}
	}
	return fmt.Errorf("result event %s reached the bus but not the store", id)
}

// coreStillWorks confirms a module's failure left Core itself intact: the bus
// still delivers and the store still records.
func (h *harness) coreStillWorks() error {
	sub := h.bus.Subscribe("check.*")
	defer h.bus.Unsubscribe(sub)

	evt := eventbus.Event{ID: "check-1", Topic: "check.alive", Source: "aicheck", CreatedAt: time.Now().UTC()}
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

// truncate keeps a live provider's answer to one readable line of output.
func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
