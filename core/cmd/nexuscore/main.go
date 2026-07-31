// Command nexuscore is NexusCore's Core binary: it loads configuration,
// wires up the event bus, the module manager, a store (memstore or
// pgstore, depending on NEXUSCORE_DATABASE_URL), a secrets backend, and
// the HTTP API, then serves until interrupted.
//
// See docs/ARCHITECTURE.md §11 for what comes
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
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/scheduler"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/store/pgstore"
	"nexuscore/core/internal/tasks"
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
	// Returned unwrapped: the config package already labels its own errors,
	// and wrapping produced "config: config: NEXUSCORE_ADMIN_TOKEN is
	// required". docs/KNOWN_BUGS.md KB-21.
	cfg, err := config.Load()
	if err != nil {
		return err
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
	// The bus drops for a subscriber that falls behind rather than blocking
	// the publisher. Giving it a logger is what makes that visible instead of
	// silent. docs/KNOWN_BUGS.md KB-8.
	bus.SetLogger(logger)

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

	// The rule engine is the one component here that is off unless asked for.
	// It can republish an event onto any topic — including a module's inbound
	// "*_request" topics, which nothing else in a running Core can reach — so
	// switching it on is a decision, not a default. See
	// core/internal/rules and NEXUSCORE_RULES_ENABLED.
	//
	// It takes the store twice under two different interfaces: rules.Store
	// for the rules themselves, store.Store (as rules.EventSaver) so the
	// events it publishes are persisted like every other event. Both
	// memstore and pgstore satisfy both, so the type assertion is a
	// belt-and-braces check against a future third backend, not a live
	// branch.
	var (
		ruleStore  rules.Store
		ruleEngine *rules.Engine
	)
	if cfg.RulesEnabled {
		rs, ok := st.(rules.Store)
		if !ok {
			return fmt.Errorf(
				"NEXUSCORE_RULES_ENABLED is set but the active store (%s) does not persist rules", database)
		}
		ruleStore = rs
		ruleEngine, err = rules.New(rules.Config{
			Bus:                 bus,
			Store:               ruleStore,
			Events:              st,
			ReloadInterval:      cfg.RulesReloadInterval,
			MaxActionsPerMinute: cfg.RulesMaxActionsPerMinute,
			MaxActionsTotal:     cfg.RulesMaxActionsTotal,
			Logger:              logger,
		})
		if err != nil {
			return fmt.Errorf(
				"starting the rule engine (with NEXUSCORE_DATABASE_URL set, did you run "+
					"deploy/migrations/0003_rules.sql against it?): %w", err)
		}
		defer ruleEngine.Close()
	}

	// The scheduler is the other component that is off unless asked for, but
	// not for the rule engine's reason. A schedule can only publish into
	// "scheduler.<its name>.fired", which nothing acts on until a rule says so
	// — so the capability is not what needs consent. It is off because turning
	// it on against a database that has not had 0004_schedules.sql applied is
	// a boot failure, and an upgrade should not break a running Core by
	// default. See core/internal/scheduler and NEXUSCORE_SCHEDULER_ENABLED.
	//
	// It takes the store under two interfaces for the same reason the engine
	// does: scheduler.Store for the schedules, store.Store (as
	// scheduler.EventSaver) so the events it fires are persisted like every
	// other event.
	if cfg.SchedulerEnabled {
		ss, ok := st.(scheduler.Store)
		if !ok {
			return fmt.Errorf(
				"NEXUSCORE_SCHEDULER_ENABLED is set but the active store (%s) does not persist schedules", database)
		}
		sched, err := scheduler.New(scheduler.Config{
			Bus:            bus,
			Store:          ss,
			Events:         st,
			Location:       cfg.SchedulerLocation,
			ReloadInterval: cfg.SchedulerReloadInterval,
			Logger:         logger,
		})
		if err != nil {
			return fmt.Errorf(
				"starting the scheduler (with NEXUSCORE_DATABASE_URL set, did you run "+
					"deploy/migrations/0004_schedules.sql against it?): %w", err)
		}
		defer sched.Stop()
	}

	// Task reporting is the one component here with no switch, and that is a
	// decision rather than an oversight. The rule engine is off because it can
	// publish anywhere; the scheduler is off because enabling it against a
	// database missing 0004_schedules.sql fails at boot. Neither argument
	// applies to tasks: a task record causes nothing to happen, and nothing
	// loads tasks at startup — a Core pointed at a database without
	// 0005_tasks.sql boots and serves, and the missing table surfaces on the
	// first module that reports, to that module only. Opt-in here is the
	// module's, expressed by calling CoreService.ReportTaskStatus at all.
	//
	// A store that does not persist tasks leaves Deps.Tasks nil, which
	// ReportTaskStatus answers as Unavailable. Both backends satisfy the
	// interface today, so this is the belt-and-braces check the rules wiring
	// documents, not a live branch — the difference is that here it degrades
	// instead of refusing to start, because nothing has been switched on to
	// disappoint.
	taskStore, _ := st.(tasks.Store)
	if taskStore == nil {
		logger.Warn("nexuscore: the active store does not persist tasks; modules that report task status will get an error",
			"database", database)
	}

	modules := module.NewManager(module.Deps{Bus: bus, Store: st, Secrets: secretsStore, Tasks: taskStore, Logger: logger})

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

	// Whatever happens from here on, every module that was started gets
	// stopped. This used to be reachable only on the normal shutdown path, so
	// a Core that exited early — the HTTP port already taken being the sharp
	// case — returned from run() with its spawned module processes still
	// running, still holding their ports. docs/KNOWN_BUGS.md KB-7.
	//
	// StopAll gets its own budget rather than the remainder of a shared one.
	// See the shutdown block below for why that matters.
	defer func() {
		modules.StopHealthPolling()
		stopCtx, cancel := context.WithTimeout(context.Background(), moduleStopTimeout)
		defer cancel()
		if err := modules.StopAll(stopCtx); err != nil {
			logger.Error("nexuscore: module shutdown error", "error", err)
		}
	}()

	srv := api.New(bus, st, modules, secretsStore, api.Config{
		WebhookSecret:  cfg.WebhookSecret,
		CORSOrigins:    cfg.CORSOrigins,
		ListenAddr:     cfg.ListenAddr,
		Database:       database,
		SecretsBackend: secrets.BackendName(secretsStore),
		BaseContext:    ctx,
		Rules:          ruleStore,
		RuleEngine:     ruleEngine,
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

	// The listener opens **before** modules are started, not after.
	//
	// Startup used to be strictly serial with the listener last, so N modules
	// that each burn their 15s dial timeout meant N × 15 seconds before the
	// port answered anything — including /healthz, which is the one thing a
	// supervisor asks during a slow boot and the one thing that should always
	// answer. Opening first costs nothing: the API is usable, modules appear
	// as they come up, and a module that is not up yet reads as "registered"
	// rather than as a Core that is down. docs/KNOWN_BUGS.md KB-14.
	//
	// The listener is opened synchronously so a bind failure is reported here
	// — with the port named — rather than racing the rest of startup.
	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listening on %s (is another Core already running?): %w", cfg.ListenAddr, err)
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("nexuscore: listening", "addr", listener.Addr().String())
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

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

	// Ask each module whether it is actually working, rather than assuming it
	// still is because Start returned nil once. A module that goes unhealthy
	// is reported, not restarted — restart policy needs a failure budget and
	// a definition of dead, which is a plan of its own.
	// docs/KNOWN_BUGS.md KB-3.
	if cfg.HealthInterval != 0 {
		interval := cfg.HealthInterval
		if interval < 0 {
			logger.Info("nexuscore: module health polling disabled by configuration")
		} else {
			modules.StartHealthPolling(ctx, interval)
			logger.Info("nexuscore: polling module health", "interval", interval)
		}
	} else {
		modules.StartHealthPolling(ctx, module.DefaultHealthInterval)
	}

	select {
	case <-ctx.Done():
		logger.Info("nexuscore: shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
	}

	// Shutdown, in the order that makes each step's budget its own.
	//
	// The SSE streams are ended first, explicitly. http.Server.Shutdown waits
	// for active connections to finish and an event stream never finishes on
	// its own, so a single open dashboard tab used to consume the entire
	// shared 10s budget — after which StopAll ran with an already-expired
	// context, every module's graceful Stop RPC failed instantly, and the
	// Proxy fell through to SIGINT and then SIGKILL. Modules died rather than
	// unwinding, and the leftover .tmp files in watched folders were the
	// visible trace. docs/KNOWN_BUGS.md KB-6.
	if n := srv.CloseStreams(); n > 0 {
		logger.Info("nexuscore: closing event streams for shutdown", "streams", n)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("nexuscore: http shutdown error", "error", err)
	}

	// StopAll runs in the deferred block above, with its own budget.
	return nil
}

// Shutdown budgets. They are separate on purpose: sharing one meant whatever
// the HTTP side spent came out of the modules' allowance, which is how one
// open stream turned into six killed modules.
const (
	httpShutdownTimeout = 10 * time.Second
	moduleStopTimeout   = 10 * time.Second
)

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
