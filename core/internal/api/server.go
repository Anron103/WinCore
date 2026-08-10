// Package api implements NexusCore's HTTP surface: health check, module
// status, event history, signed webhook ingestion, CORS, and a live SSE
// event stream. See handlers.go, webhooks.go, sse.go, and ids.go for the
// individual endpoints; this file wires them onto one *http.ServeMux and
// wraps it with CORS and logging middleware.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"nexuscore/core/internal/dashboard"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/scenario"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/workflows"
)

// Config is what New needs beyond the shared infrastructure — kept
// separate from core/internal/config.Config so this package doesn't
// depend on the top-level config package; only main.go should read
// environment variables directly.
type Config struct {
	WebhookSecret string
	// CORSOrigins is a comma-separated allowlist, or "*" for any origin.
	CORSOrigins string

	// The fields below are reported verbatim by GET /api/v1/config so an
	// admin client (Part C) can show how the running Core is configured.
	// They're descriptive only — nothing here changes behavior.

	// ListenAddr is the address the HTTP API listens on, e.g. ":8080".
	ListenAddr string
	// Database is "postgres" or "memory", reflecting which store is active.
	Database string
	// SecretsBackend is "keyring", "file", or "unavailable" — see
	// secrets.BackendName.
	SecretsBackend string

	// BaseContext is a process-lifetime context. The module start route uses
	// it rather than the HTTP request's, because Module.Start's ctx bounds
	// starting up and an in-process module that derives long-running work
	// from it would otherwise die the moment the response is written — which
	// is exactly what echomodule did. Nil falls back to context.Background(),
	// which has the same lifetime but no shutdown signal.
	// docs/KNOWN_BUGS.md KB-13.
	BaseContext context.Context

	// Rules and RuleEngine wire up /api/v1/rules. Both nil (the default, and
	// what you get without NEXUSCORE_RULES_ENABLED) makes those routes answer
	// 503 with instructions rather than 404.
	Rules rules.Store

	// Scenario wires up /api/v1/scenarios. nil (the default) makes every
	// scenario route answer 503 with how to switch the engine on.
	Scenario   *scenario.Engine
	RuleEngine *rules.Engine

	// Workflows and WorkflowEngine wire up /api/v1/workflows, the same way and
	// with the same nil behaviour: without NEXUSCORE_WORKFLOWS_ENABLED those
	// routes answer 503 saying how to switch it on.
	Workflows      workflows.Store
	WorkflowEngine *workflows.Engine
}

// Server holds everything the HTTP handlers need.
type Server struct {
	bus     *eventbus.Bus
	st      store.Store
	modules *module.Manager
	secrets secrets.Store

	ruleStore      rules.Store
	scenarioEngine *scenario.Engine
	ruleEngine     *rules.Engine

	workflowStore  workflows.Store
	workflowEngine *workflows.Engine

	baseCtx        context.Context
	webhookSecret  string
	allowedOrigins []string

	// Reported by GET /api/v1/config; see Config.
	listenAddr     string
	corsOrigins    string
	database       string
	secretsBackend string

	logger    *slog.Logger
	startedAt time.Time

	// Open SSE streams, so shutdown can end them rather than wait for them.
	// An SSE response is a connection that never finishes on its own, so
	// http.Server.Shutdown waits for it until the whole shutdown budget is
	// gone and modules get killed instead of stopped. CloseStreams is how
	// main.go ends them first. docs/KNOWN_BUGS.md KB-6.
	streamsMu   sync.Mutex
	streams     map[uint64]chan struct{}
	nextStream  uint64
	streamsShut bool
}

// New builds a Server. Call Handler to get the http.Handler to serve.
// secretsStore backs the /api/v1/secrets routes; pass secrets.Unavailable
// if no backend is configured, and those routes will fail cleanly rather
// than panic.
func New(bus *eventbus.Bus, st store.Store, modules *module.Manager, secretsStore secrets.Store, cfg Config, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	baseCtx := cfg.BaseContext
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	return &Server{
		bus:            bus,
		st:             st,
		modules:        modules,
		secrets:        secretsStore,
		ruleStore:      cfg.Rules,
		scenarioEngine: cfg.Scenario,
		ruleEngine:     cfg.RuleEngine,
		workflowStore:  cfg.Workflows,
		workflowEngine: cfg.WorkflowEngine,
		baseCtx:        baseCtx,
		webhookSecret:  cfg.WebhookSecret,
		allowedOrigins: parseOrigins(cfg.CORSOrigins),
		listenAddr:     cfg.ListenAddr,
		corsOrigins:    cfg.CORSOrigins,
		database:       cfg.Database,
		secretsBackend: cfg.SecretsBackend,
		logger:         logger,
		startedAt:      time.Now().UTC(),
		streams:        make(map[uint64]chan struct{}),
	}
}

// CloseStreams ends every open SSE stream. Call it immediately before
// http.Server.Shutdown: Shutdown waits for active connections to finish, and
// an event stream never finishes on its own, so without this one open
// dashboard tab consumes the entire shutdown budget and every module gets
// killed rather than stopped. Idempotent; a stream opened after this returns
// is closed immediately.
func (s *Server) CloseStreams() int {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()

	n := len(s.streams)
	for id, done := range s.streams {
		close(done)
		delete(s.streams, id)
	}
	s.streamsShut = true
	return n
}

// OpenStreams reports how many SSE streams are currently attached. Exposed so
// a harness can tell "the stream is registered" from "the stream has not
// started yet" without sleeping and hoping.
func (s *Server) OpenStreams() int {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	return len(s.streams)
}

// registerStream adds a stream to the shutdown set and returns its channel
// plus a release function. A nil channel means the server is already shutting
// down and the caller should return at once.
func (s *Server) registerStream() (<-chan struct{}, func()) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()

	if s.streamsShut {
		closed := make(chan struct{})
		close(closed)
		return closed, func() {}
	}
	s.nextStream++
	id := s.nextStream
	done := make(chan struct{})
	s.streams[id] = done
	return done, func() {
		s.streamsMu.Lock()
		defer s.streamsMu.Unlock()
		if _, ok := s.streams[id]; ok {
			close(done)
			delete(s.streams, id)
		}
	}
}

// Handler returns the fully-routed, CORS-wrapped http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/v1/modules", s.handleListModules)
	mux.HandleFunc("GET /api/v1/events", s.handleListEvents)
	mux.HandleFunc("GET /api/v1/events/stream", s.handleEventStream)
	mux.HandleFunc("POST /api/v1/webhooks/{source}", s.handleWebhook)

	// Admin routes (see admin.go). Authentication is applied in main.go by
	// wrapping this whole handler with auth.Middleware, not here — these
	// are registered exactly like the rest.
	mux.HandleFunc("POST /api/v1/modules/{name}/start", s.handleStartModule)
	mux.HandleFunc("POST /api/v1/modules/{name}/stop", s.handleStopModule)
	mux.HandleFunc("GET /api/v1/secrets", s.handleListSecrets)
	mux.HandleFunc("PUT /api/v1/secrets/{key}", s.handlePutSecret)
	mux.HandleFunc("DELETE /api/v1/secrets/{key}", s.handleDeleteSecret)
	mux.HandleFunc("GET /api/v1/config", s.handleGetConfig)

	// The stored settings file, which is what a browser edits. Separate from
	// GET /api/v1/config above: that reports what the running Core resolved to.
	mux.HandleFunc("GET /api/v1/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/v1/settings", s.handlePutSettings)

	// The rule engine's admin surface (see rules.go). "budget" is registered
	// before "{id}" only for readability — ServeMux prefers the more specific
	// pattern regardless.
	mux.HandleFunc("GET /api/v1/bus", s.handleBusStats)

	mux.HandleFunc("GET /api/v1/scenarios", s.handleListScenarios)
	mux.HandleFunc("POST /api/v1/scenarios", s.handleCreateScenario)
	mux.HandleFunc("GET /api/v1/scenarios/stats", s.handleScenarioStats)
	mux.HandleFunc("DELETE /api/v1/scenarios/{name}", s.handleDeleteScenario)

	mux.HandleFunc("GET /api/v1/rules", s.handleListRules)
	mux.HandleFunc("POST /api/v1/rules", s.handleCreateRule)
	mux.HandleFunc("GET /api/v1/rules/budget", s.handleRulesBudget)
	mux.HandleFunc("PUT /api/v1/rules/{id}", s.handleUpdateRule)
	mux.HandleFunc("DELETE /api/v1/rules/{id}", s.handleDeleteRule)

	// The workflow engine's admin surface (see workflows.go). Writable for the
	// workflows, read-only for the runs: the engine is the only thing that may
	// say a run happened.
	//
	// "runs" and "stats" are literal segments under the same prefix as
	// "{id}", so "GET /api/v1/workflows/runs" and "GET /api/v1/workflows/{id}"
	// both match a request for .../runs. ServeMux prefers the literal, which is
	// what makes this safe — and it is also why no workflow id can ever be the
	// string "runs" or "stats": ids are assigned by the store, never chosen by
	// a caller.
	mux.HandleFunc("GET /api/v1/workflows", s.handleListWorkflows)
	mux.HandleFunc("POST /api/v1/workflows", s.handleCreateWorkflow)
	mux.HandleFunc("GET /api/v1/workflows/stats", s.handleWorkflowsStats)
	mux.HandleFunc("GET /api/v1/workflows/runs", s.handleListRuns)
	mux.HandleFunc("GET /api/v1/workflows/runs/{id}", s.handleGetRun)
	mux.HandleFunc("GET /api/v1/workflows/{id}", s.handleGetWorkflow)
	mux.HandleFunc("PUT /api/v1/workflows/{id}", s.handleUpdateWorkflow)
	mux.HandleFunc("DELETE /api/v1/workflows/{id}", s.handleDeleteWorkflow)

	// The dashboard, last and least specific. ServeMux prefers a more specific
	// pattern, so every /api/ and /healthz route above still wins; this catches
	// what is left. Registered here rather than wrapped around this handler so
	// there is one mux and one place routing is decided.
	mux.Handle("GET /", dashboard.Handler())

	return s.withLogging(s.withCORS(mux))
}

// withCORS echoes back the request's Origin header when it's on the
// allowlist, rather than ever emitting a literal comma-separated list in
// Access-Control-Allow-Origin (which browsers don't accept — that header
// must be "*" or exactly one origin). "*" in NEXUSCORE_CORS_ORIGINS means
// "allow anything," matched via allowOrigin below.
//
// The allowed methods and headers cover the full admin surface, not just the
// read routes: the Part C browser dashboard (see web/) calls PUT and DELETE on
// /api/v1/secrets/{key} and sends an Authorization: Bearer header on every
// authenticated request. Each of those triggers a CORS preflight, so
// Access-Control-Allow-Methods must include PUT/DELETE and
// Access-Control-Allow-Headers must include Authorization — otherwise the
// browser blocks the real request before it is ever sent. (In dev the
// dashboard uses a same-origin Vite proxy and skips preflight entirely; this
// is what makes a cross-origin static build work too.)
func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); allowOrigin(s.allowedOrigins, origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, "+webhookSignatureHeader)

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.logger.Info("http request",
			"method", r.Method, "path", r.URL.Path, "duration", time.Since(start))
	})
}

func parseOrigins(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func allowOrigin(allowed []string, origin string) bool {
	if origin == "" {
		return false
	}
	for _, a := range allowed {
		if a == "*" || a == origin {
			return true
		}
	}
	return false
}
