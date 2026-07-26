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
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"nexuscore/core/internal/api"
	"nexuscore/core/internal/auth"
	"nexuscore/core/internal/config"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/echomodule"
	"nexuscore/core/internal/module/grpcmodule"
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

	// The module set comes from configuration, not from wiring here: each
	// spec becomes either an in-process module or a grpcmodule.Proxy fronting
	// an out-of-process one. Adding the next module is a NEXUSCORE_MODULES
	// entry, not an edit to this file.
	for _, spec := range cfg.Modules {
		mod, err := buildModule(spec)
		if err != nil {
			return err
		}
		if err := modules.Register(mod); err != nil {
			return fmt.Errorf("registering module %q: %w", spec.Name, err)
		}
		logger.Info("nexuscore: module registered", "module", spec.Name, "out_of_process", len(spec.Command) > 0 || spec.Addr != "")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// A module that fails to start is reported, not fatal. Manager.StartAll
	// already isolates the failure and starts the rest; treating its
	// aggregate error as fatal here would undo that and let one module —
	// say, Discord with no bot token stored yet — take the whole Core down.
	// The failure is visible on GET /api/v1/modules as status "failed", and
	// POST /api/v1/modules/{name}/start retries it once the cause is fixed.
	if err := modules.StartAll(ctx); err != nil {
		logger.Error("nexuscore: some modules failed to start; Core is serving without them",
			"error", err, "modules", failedModules(modules))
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

// failedModules names the modules currently in the failed state, so the
// startup log says which ones need attention rather than only how many.
func failedModules(mgr *module.Manager) []string {
	var names []string
	for _, info := range mgr.List() {
		if info.Status == module.StatusFailed {
			names = append(names, info.Name)
		}
	}
	return names
}

// inProcessModules maps the id of a module compiled into Core to its
// constructor. Everything not listed here is out-of-process and reached
// through grpcmodule over the proto contract — which is where every module
// from the Discord module onwards lives, so that Core never links a module's
// code.
var inProcessModules = map[string]func() module.Module{
	"echo": func() module.Module { return echomodule.New() },
}

// moduleDialTimeout bounds how long Core waits for an out-of-process module
// to come up and accept its Start call. A module that misses it is reported
// as failed by the Manager; it does not stop Core or the other modules.
const moduleDialTimeout = 15 * time.Second

// buildModule turns one config.ModuleSpec into a registerable module.
func buildModule(spec config.ModuleSpec) (module.Module, error) {
	if newModule, ok := inProcessModules[spec.Name]; ok {
		if len(spec.Command) > 0 || spec.Addr != "" {
			return nil, fmt.Errorf(
				"module %q is built into Core, so it takes no NEXUSCORE_MODULE_%s_COMMAND or _ADDR",
				spec.Name, strings.ToUpper(spec.Name))
		}
		return newModule(), nil
	}

	addr := spec.Addr
	if addr == "" {
		if len(spec.Command) == 0 {
			return nil, fmt.Errorf(
				"module %q is not built into Core: set NEXUSCORE_MODULE_%s_COMMAND to the module "+
					"binary for Core to spawn, or NEXUSCORE_MODULE_%s_ADDR to reach one already running",
				spec.Name, strings.ToUpper(spec.Name), strings.ToUpper(spec.Name))
		}
		// Core spawns it, so Core may as well choose the port and tell the
		// module about it over the environment at spawn time.
		var err error
		if addr, err = freeLoopbackAddr(); err != nil {
			return nil, fmt.Errorf("module %q: pick a listen address: %w", spec.Name, err)
		}
	}

	return grpcmodule.New(grpcmodule.Config{
		Name:        spec.Name,
		ModuleAddr:  addr,
		Command:     spec.Command,
		DialTimeout: moduleDialTimeout,
	}), nil
}

// freeLoopbackAddr returns a currently-free 127.0.0.1 address. There is a
// small window between closing this listener and the module opening its own,
// which is acceptable for a loopback port Core hands to a process it spawned
// itself.
func freeLoopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}
