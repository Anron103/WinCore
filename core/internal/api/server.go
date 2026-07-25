// Package api implements NexusCore's HTTP surface: health check, module
// status, event history, signed webhook ingestion, CORS, and a live SSE
// event stream. See handlers.go, webhooks.go, sse.go, and ids.go for the
// individual endpoints; this file wires them onto one *http.ServeMux and
// wraps it with CORS and logging middleware.
package api

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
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
}

// Server holds everything the HTTP handlers need.
type Server struct {
	bus     *eventbus.Bus
	st      store.Store
	modules *module.Manager
	secrets secrets.Store

	webhookSecret  string
	allowedOrigins []string

	// Reported by GET /api/v1/config; see Config.
	listenAddr     string
	corsOrigins    string
	database       string
	secretsBackend string

	logger    *slog.Logger
	startedAt time.Time
}

// New builds a Server. Call Handler to get the http.Handler to serve.
// secretsStore backs the /api/v1/secrets routes; pass secrets.Unavailable
// if no backend is configured, and those routes will fail cleanly rather
// than panic.
func New(bus *eventbus.Bus, st store.Store, modules *module.Manager, secretsStore secrets.Store, cfg Config, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		bus:            bus,
		st:             st,
		modules:        modules,
		secrets:        secretsStore,
		webhookSecret:  cfg.WebhookSecret,
		allowedOrigins: parseOrigins(cfg.CORSOrigins),
		listenAddr:     cfg.ListenAddr,
		corsOrigins:    cfg.CORSOrigins,
		database:       cfg.Database,
		secretsBackend: cfg.SecretsBackend,
		logger:         logger,
		startedAt:      time.Now().UTC(),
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
