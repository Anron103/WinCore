// Command nexuscore is NexusCore's Core binary: it loads configuration,
// wires up the event bus, the module manager, a store (memstore or
// pgstore, depending on NEXUSCORE_DATABASE_URL), a secrets backend, and
// the HTTP API, then serves until interrupted.
//
// See docs/NexusCore_Consolidated_Architecture.md §11 for what comes
// after this: gRPC modules and the rest of the v1 module set.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nexuscore/core/internal/api"
	"nexuscore/core/internal/auth"
	"nexuscore/core/internal/config"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/echomodule"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/store/pgstore"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("nexuscore: fatal", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	// memstore by default; pgstore (a separate Go module — see this
	// repo's README, "About pgstore") when NEXUSCORE_DATABASE_URL is set.
	// Either way, everything downstream only ever sees the store.Store
	// interface, so nothing else in main.go branches on which one is active.
	var st store.Store
	database := "memory" // reported by GET /api/v1/config
	if cfg.DatabaseURL != "" {
		pg, err := pgstore.Open(context.Background(), cfg.DatabaseURL)
		if err != nil {
			return fmt.Errorf(
				"connecting to NEXUSCORE_DATABASE_URL (did you run "+
					"deploy/migrations/0001_init.sql against it first?): %w", err,
			)
		}
		defer pg.Close()
		st = pg
		database = "postgres"
		logger.Info("nexuscore: using pgstore (PostgreSQL)")
	} else {
		st = memstore.New()
		logger.Info("nexuscore: using memstore (in-memory — nothing persists across restarts; " +
			"set NEXUSCORE_DATABASE_URL to use pgstore instead)")
	}

	bus := eventbus.New(0)

	// A working secrets backend isn't required to run the base Core —
	// echomodule needs no credentials — but any module that does need one
	// should fail loudly when it tries to use Deps.Secrets, not get a nil
	// pointer. See secrets.Unavailable.
	ctxProbe, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
	secretsStore, err := secrets.New(ctxProbe, secrets.Config{})
	cancelProbe()
	if err != nil {
		logger.Warn(
			"nexuscore: no working secrets backend — modules that need stored credentials "+
				"will fail to start until this is resolved (see core/internal/secrets/README.md)",
			"error", err,
		)
		secretsStore = secrets.Unavailable(err)
	}

	modules := module.NewManager(module.Deps{Bus: bus, Store: st, Secrets: secretsStore, Logger: logger})

	if err := modules.Register(echomodule.New()); err != nil {
		return fmt.Errorf("registering echomodule: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := modules.StartAll(ctx); err != nil {
		return fmt.Errorf("starting modules: %w", err)
	}

	srv := api.New(bus, st, modules, secretsStore, api.Config{
		WebhookSecret:  cfg.WebhookSecret,
		CORSOrigins:    cfg.CORSOrigins,
		ListenAddr:     cfg.ListenAddr,
		Database:       database,
		SecretsBackend: secrets.BackendName(secretsStore),
	}, logger)

	// Every route is behind the admin bearer token except the two the
	// middleware lets through: GET /healthz (an unauthenticated liveness
	// probe — see api.handleHealthz) and CORS preflight (OPTIONS requests
	// carry no Authorization header, so they must reach the CORS handler
	// rather than be rejected here).
	handler := auth.Middleware(cfg.AdminToken, func(r *http.Request) bool {
		return r.Method == http.MethodOptions || r.URL.Path == "/healthz"
	})(srv.Handler())

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("nexuscore: listening", "addr", cfg.ListenAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	select {
	case <-ctx.Done():
		logger.Info("nexuscore: shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("nexuscore: http shutdown error", "error", err)
	}
	if err := modules.StopAll(shutdownCtx); err != nil {
		logger.Error("nexuscore: module shutdown error", "error", err)
	}

	return nil
}
