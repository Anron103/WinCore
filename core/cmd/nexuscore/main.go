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
	"nexuscore/core/internal/cluster"
	"nexuscore/core/internal/config"
	"nexuscore/core/internal/dashboard"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/instance"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/echomodule"
	"nexuscore/core/internal/module/grpcmodule"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/scenario"
	"nexuscore/core/internal/scheduler"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/store/pgstore"
	"nexuscore/core/internal/sync"
	"nexuscore/core/internal/tasks"
	"nexuscore/core/internal/workflows"
)

func main() {
	// `nexuscore module <id>` runs one bundled module in this process and never
	// returns. First, before logging or configuration: a module is a different
	// program that happens to ship in the same file.
	if runBundledModule(os.Args[1:]) {
		return
	}

	// `nexuscore setup` prepares the machine and exits. Also before logging and
	// configuration, and for the same reason twice over: it runs when the
	// configuration it would load does not exist yet, and its output is a
	// procedure for a person to read rather than a log for a machine to parse.
	if runSetup(os.Args[1:]) {
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("nexuscore: fatal", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	// The settings file, before anything reads the environment. It sets only
	// what is unset, so an environment variable still wins — see
	// config.ApplyFile for why that ordering is not negotiable.
	configPath := config.FilePath()
	applied, err := config.ApplyFile(configPath)
	if err != nil {
		return err
	}

	// Returned unwrapped: the config package already labels its own errors,
	// and wrapping produced "config: config: NEXUSCORE_ADMIN_TOKEN is
	// required". docs/KNOWN_BUGS.md KB-21.
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if applied > 0 {
		logger.Info("nexuscore: settings file applied", "path", configPath, "settings", applied)
	}

	// Membership before anything external is touched: this is local state and
	// a bad NEXUSCORE_ROLE should be refused before a database connection is
	// opened, not after. Nothing here dials a peer, and that stayed true when
	// the Sync Manager arrived: replication connects the local PostgreSQL to
	// the peer's, never this process. The whole cost of a multi-node
	// configuration on a single-node Core is still this log line.
	//
	// It is logged rather than merely held because a node's role is invisible
	// otherwise: a machine that was meant to be a server and came up
	// client-only looks identical from the outside until somebody goes looking
	// for data it was never keeping. See core/internal/cluster and
	// docs/ARCHITECTURE.md §6.
	clusterMgr, err := cluster.New(cluster.Config{Role: cfg.Role, Peers: cfg.Peers})
	if err != nil {
		return err
	}

	// Am I already running? Asked here — after configuration is valid, before
	// a database is opened, a port is bound or a module is spawned — because
	// every one of those has a side effect a second copy should not be having.
	//
	// Two Cores from one configuration do not fail; they *work twice*. Two
	// Telegram bots sharing a token both answer every message, two AI modules
	// both bill for every completion, two folder watchers race to write the
	// same file. Nothing errors and nothing in a log says why, which is what
	// makes it worth a boot-time refusal rather than a warning. KB-46.
	if !cfg.InstanceLockDisabled {
		lockPath := cfg.InstanceLockPath
		if lockPath == "" {
			lockPath = instance.DefaultPath(cfg.NodeID, cfg.ListenAddr)
		}
		lock, lockErr := instance.Acquire(lockPath, instance.Record{
			NodeID:     cfg.NodeID,
			ListenAddr: cfg.ListenAddr,
		})
		if lockErr != nil {
			// Returned, not logged-and-continued: continuing is the thing this
			// exists to prevent. The error names the holder and how to proceed.
			return lockErr
		}
		// Released on every ordinary exit. An ungraceful one leaves the file,
		// which the next start reclaims once it sees the pid is gone — that
		// asymmetry is deliberate, because a lock that needs manual cleanup
		// teaches people to delete lock files, which defeats it permanently.
		defer func() {
			if err := lock.Release(); err != nil {
				logger.Warn("nexuscore: could not release the instance lock", "error", err)
			}
		}()
		logger.Info("nexuscore: instance lock held", "node", cfg.NodeID, "path", lockPath, "pid", lock.Record().PID)
	} else {
		logger.Warn("nexuscore: instance lock disabled (NEXUSCORE_INSTANCE_LOCK=none) — " +
			"nothing will stop a second copy of this configuration running the same modules")
	}
	// Redacted, because Plan M changed what a peer address is. Part L logged
	// host and port; a peer address is now a PostgreSQL connection string, and
	// those routinely carry a credential — so the log line that made a
	// wrongly-configured node visible would also have written a database
	// password into every collected log. The line still says how many peers
	// there are and where they are, which is what it was for.
	peerAddrs := sync.RedactPeerAddrs(clusterMgr.PeerAddrs())
	logger.Info("nexuscore: cluster membership",
		"role", clusterMgr.Role(),
		"peers", len(peerAddrs),
		"peer_addrs", strings.Join(peerAddrs, ","))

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
	secretsStore, err := secrets.New(ctxProbe, secrets.Config{
		FilePath:  cfg.SecretsPath,
		ForceFile: cfg.SecretsForceFile,
	})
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

	// The workflow engine is the third component that is off unless asked for,
	// and it is the first for which *both* earlier reasons apply at once. It
	// has the rule engine's capability — a step publishes onto a module's
	// inbound "*_request" topic — and the scheduler's migration problem, since
	// turning it on against a database without 0007_workflows.sql fails at
	// boot. See core/internal/workflows and NEXUSCORE_WORKFLOWS_ENABLED.
	//
	// It is constructed after the rule engine and the scheduler on purpose:
	// both are event sources a workflow may legitimately trigger on, and an
	// engine that subscribes before they exist would still be correct but would
	// make the startup log read as though it could not be.
	//
	// It takes the store under two interfaces for the reason the two before it
	// do: workflows.Store for the workflows and their runs, store.Store (as
	// workflows.EventSaver) so the step requests it publishes are persisted like
	// every other event.
	var (
		workflowStore  workflows.Store
		workflowEngine *workflows.Engine
	)
	if cfg.WorkflowsEnabled {
		ws, ok := st.(workflows.Store)
		if !ok {
			return fmt.Errorf(
				"NEXUSCORE_WORKFLOWS_ENABLED is set but the active store (%s) does not persist workflows", database)
		}
		workflowStore = ws
		workflowEngine, err = workflows.New(workflows.Config{
			Bus:               bus,
			Store:             ws,
			Events:            st,
			ReloadInterval:    cfg.WorkflowsReloadInterval,
			MaxConcurrentRuns: cfg.WorkflowsMaxConcurrentRuns,
			Logger:            logger,
		})
		if err != nil {
			return fmt.Errorf(
				"starting the workflow engine (with NEXUSCORE_DATABASE_URL set, did you run "+
					"deploy/migrations/0007_workflows.sql against it?): %w", err)
		}
		// Deferred before the modules are started, so it stops before them: a
		// step dispatched into a module that has already gone is a request
		// nothing will answer, and Close failing those runs with "the Core is
		// shutting down" is a better record than a timeout that implies the
		// module was broken.
		defer workflowEngine.Close()
	}

	// The scenario engine is the fourth orchestration component and the only
	// one that builds a payload — see core/internal/scenario for why that does
	// not reopen what the other three closed. It takes the store as a
	// store.RecordStore (captures) and as an EventSaver (the replies it
	// publishes), both of which every backend already satisfies, so unlike the
	// three above it needs no migration of its own: a capture is a
	// module_records row, which has existed since 0002.
	var scenarioEngine *scenario.Engine
	if cfg.ScenarioEnabled {
		scenarioEngine, err = scenario.New(scenario.Config{
			Bus:                 bus,
			Records:             st,
			Events:              st,
			MaxRepliesPerMinute: cfg.ScenarioMaxRepliesPerMinute,
			MaxActionsTotal:     cfg.ScenarioMaxActionsTotal,
			Logger:              logger,
		})
		if err != nil {
			return fmt.Errorf("starting the scenario engine: %w", err)
		}
		// Said out loud, because the failure is otherwise silent and looks like
		// a bug in the feature: a capture written to memstore is gone at the
		// next restart, so a `give` answers with nothing and the note that
		// wrote it looks broken. Everything else in memstore is rebuilt from
		// configuration on boot; captures are the one kind of data that is
		// *only* here.
		if database == "memory" {
			logger.Warn("scenario: captures are being written to the in-memory store, " +
				"so everything a require/store directive files is lost on restart and a " +
				"give will answer with nothing. Set NEXUSCORE_DATABASE_URL (and apply " +
				"deploy/migrations/*.sql) for captures that outlive the process")
		}
		defer scenarioEngine.Close()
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

	// The Sync Manager replicates module_records between nodes
	// (core/internal/sync, docs/ARCHITECTURE.md §7). Off unless asked for, and
	// when asked for, every way it cannot work is a boot failure naming what
	// is wrong — because unlike task reporting, something was switched on, and
	// a node that was told to replicate and quietly did not is a node whose
	// data nobody notices is missing until they go looking for it.
	//
	// It runs here, after the store and before the modules start, for two
	// reasons. It needs the store, obviously; less obviously, it must run
	// before this node starts producing rows, so that a row written in the
	// first second of uptime is inside the publication rather than a special
	// case nobody thought about.
	//
	// Note what is *not* happening: Core is not dialling a peer to replicate.
	// It reads one catalog table on each peer to find out which publications
	// exist — see sync.Manager.Wants for why a subscription must not name one
	// that does not — and the replication connection itself is made by the
	// local PostgreSQL server. Part L's constraint that Core dials no peer
	// survives this part intact, which is why clustercheck's check of it is
	// still a real check and was not inverted.
	if cfg.SyncEnabled {
		syncMgr, err := sync.New(sync.Config{
			Role:    clusterMgr.Role(),
			Modules: moduleNames(cfg.Modules),
			Peers:   clusterMgr.Peers(),
		})
		if err != nil {
			return err
		}
		// config.Load already refused a client-only node with sync on, before
		// the database connection was opened. This is the belt to those
		// braces, for cluster.New's stated reason: a Manager that agreed to
		// replicate on a node that must not is a bug whose symptom appears on
		// another machine.
		if !syncMgr.Participates() {
			return fmt.Errorf(
				"NEXUSCORE_SYNC_ENABLED is set but NEXUSCORE_ROLE is %s, which never publishes "+
					"or subscribes", clusterMgr.Role())
		}
		applier, ok := st.(sync.Applier)
		if !ok {
			return fmt.Errorf(
				"NEXUSCORE_SYNC_ENABLED is set but the active store (%s) cannot replicate: "+
					"set NEXUSCORE_DATABASE_URL to a PostgreSQL 15 or newer server with "+
					"wal_level = logical", database)
		}

		syncCtx, cancelSync := context.WithTimeout(context.Background(), syncSetupTimeout)
		report, err := syncMgr.Apply(syncCtx, applier)
		cancelSync()

		// The publications are logged whatever happened, because they are what
		// this node offers and they are created before any peer is contacted —
		// so on the failure path they are the half that did work.
		logger.Info("nexuscore: sync manager",
			"role", report.Role,
			"publishes", strings.Join(report.PublicationsOffered, ","),
			"created", strings.Join(report.PublicationsCreated, ","),
			"dropped", strings.Join(report.PublicationsDropped, ","))
		for _, p := range report.Peers {
			// The peer's address is a connection string and can carry a
			// password, so the subscription name is logged instead. It is what
			// pg_stat_subscription shows, which is where an operator looks next.
			logger.Info("nexuscore: sync peer",
				"subscription", p.Name,
				"action", p.Action,
				"subscribes", strings.Join(p.Publications, ","))
			if len(p.MissingModules) > 0 {
				logger.Warn(
					"nexuscore: this peer publishes nothing for some modules this node runs; "+
						"either it does not run them, or it has not restarted since sync was enabled",
					"subscription", p.Name, "modules", strings.Join(p.MissingModules, ","))
			}
		}

		// A peer that could not be reached is reported, not fatal — the same
		// call StartAll makes about a module that will not start. One node
		// being down must not stop the others from serving, and PostgreSQL
		// retries the replication connection on its own once a subscription
		// exists.
		if err != nil {
			logger.Error("nexuscore: some peers could not be set up; Core is serving without them",
				"error", err)
		}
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
		// Asked of the module rather than of the spec. A bundled module has an
		// empty spec.Command and is still a separate process — Core spawns
		// itself — so reading the spec here logged out_of_process=false for
		// every module in the one-binary build.
		_, inProcess := inProcessModules[spec.Name]
		logger.Info("nexuscore: module registered", "module", spec.Name, "out_of_process", !inProcess)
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
		Scenario:       scenarioEngine,
		RuleEngine:     ruleEngine,
		Workflows:      workflowStore,
		WorkflowEngine: workflowEngine,
	}, logger)

	// Every route is behind the admin bearer token except the two the
	// middleware lets through: GET /healthz (an unauthenticated liveness
	// probe — see api.handleHealthz) and CORS preflight (OPTIONS requests
	// carry no Authorization header, so they must reach the CORS handler
	// rather than be rejected here).
	handler := auth.Middleware(cfg.AdminToken, func(r *http.Request) bool {
		// Plus the dashboard itself. It is a static page that asks the operator
		// for the token; behind the token it could never be loaded to ask.
		return r.Method == http.MethodOptions || r.URL.Path == "/healthz" ||
			dashboard.IsStatic(r)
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

// syncSetupTimeout bounds the whole Sync Manager startup: the readiness check,
// the publications, and one catalog read plus one CREATE SUBSCRIPTION per peer.
//
// It has to be generous, because CREATE SUBSCRIPTION creates a replication slot
// on the peer and that is a round trip to another machine, and it has to exist
// at all, because without it an unreachable peer makes Core hang before opening
// its listener — the failure KB-14 was about, arriving by a new route.
const syncSetupTimeout = 30 * time.Second

// moduleNames is the module id list the Sync Manager filters by: the same
// NEXUSCORE_MODULES the Manager registers, in the same order.
//
// It is derived from cfg.Modules rather than from the running module.Manager on
// purpose. A module that failed to start is still a module this node is
// configured to run, and its records should still replicate here — otherwise a
// module that is briefly down changes what this node keeps, and restarting it
// would not bring back the rows that arrived while it was.
func moduleNames(specs []config.ModuleSpec) []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Name)
	}
	return out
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

	command := spec.Command
	// A module bundled into this binary needs no command: Core spawns itself.
	// This is the only place a spec becomes a module, so it is the only place
	// the default has to exist. NEXUSCORE_MODULE_<NAME>_COMMAND still wins, so
	// an out-of-tree build of the same module is configured exactly as before.
	if len(command) == 0 && spec.Addr == "" {
		if _, bundled := bundledModules[spec.Name]; bundled {
			var err error
			if command, err = selfCommand(spec.Name); err != nil {
				return nil, err
			}
		}
	}

	addr := spec.Addr
	if addr == "" {
		if len(command) == 0 {
			return nil, fmt.Errorf(
				"module %q is not in this binary (have: %s), so Core cannot spawn it: set "+
					"NEXUSCORE_MODULE_%s_COMMAND to a module binary, or NEXUSCORE_MODULE_%s_ADDR "+
					"to reach one already running",
				spec.Name, bundledModuleList(), strings.ToUpper(spec.Name), strings.ToUpper(spec.Name))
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
		Command:     command,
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
