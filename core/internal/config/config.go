// Package config loads NexusCore's runtime configuration from
// environment variables. There is deliberately no config file format
// yet — one can be layered on top of Config later without changing how
// the rest of the Core consumes it.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"nexuscore/core/internal/cluster"
	"nexuscore/core/internal/sync"
)

// Config holds everything main.go needs to wire the Core up.
type Config struct {
	// ListenAddr is the address the HTTP API listens on, e.g. ":8080".
	ListenAddr string

	// WebhookSecret is the shared secret used to verify inbound webhook
	// signatures (HMAC-SHA256 — see core/internal/api/webhooks.go).
	// Required: the Core refuses to start without it, since an
	// unverified webhook endpoint is an open relay anyone can feed fake
	// events into.
	WebhookSecret string

	// DatabaseURL, if set, points at a PostgreSQL instance and main.go uses
	// pgstore instead of memstore. Unset means memstore, which persists
	// nothing across a restart. pgstore is a separate Go module so the base
	// Core needs no database driver; see docs/ARCHITECTURE.md, "About
	// pgstore".
	//
	// Core does not run migrations. A URL pointing at a database without
	// deploy/migrations applied fails at boot with a message saying so.
	DatabaseURL string

	// CORSOrigins is a comma-separated allowlist of origins the HTTP API
	// echoes back via Access-Control-Allow-Origin. "*" (the default)
	// allows any origin — fine for local development, worth tightening
	// before the API is reachable beyond localhost or your mesh network.
	CORSOrigins string

	// AdminToken is the bearer token required on every admin route — the
	// module start/stop, secrets, and config endpoints (see
	// core/internal/auth and core/internal/api/admin.go). Required, for
	// the same reason WebhookSecret is: those routes can start/stop
	// modules and write credentials, so an unauthenticated admin surface
	// is a remote-control handle for anyone who can reach the port.
	AdminToken string

	// Modules lists the modules to register at startup, in order. main.go
	// builds the module set from this rather than hard-coding it, so an
	// out-of-process module (Discord, Telegram, …) is added by configuration
	// instead of by editing Core's wiring. See modules.go.
	Modules []ModuleSpec

	// RulesEnabled turns on the in-Core rule engine (core/internal/rules).
	// It defaults to **off**, which is a deliberate asymmetry with every
	// other optional component here: a rule can republish an event onto any
	// topic, including a module's inbound "*_request" topics, which is a
	// capability nothing else in a running Core has. An operator should
	// switch that on knowingly. With it off, no rules are loaded and no rule
	// is evaluated, whatever the rules table contains.
	RulesEnabled bool

	// RulesReloadInterval, when > 0, makes the engine re-read its rules from
	// the store on that interval. The engine's primary reload mechanism is an
	// explicit Reload() call; this exists for deployments where rules are
	// written straight into Postgres with nothing in-process to call it.
	// Ignored when RulesEnabled is false.
	RulesReloadInterval time.Duration

	// RulesMaxActionsPerMinute bounds how many actions the rule engine takes
	// per rolling minute across all rules. Zero means the engine's default
	// (rules.DefaultMaxActionsPerMinute); a negative value means unlimited,
	// which has to be asked for explicitly because a rule can publish into a
	// module that charges per event.
	RulesMaxActionsPerMinute int

	// RulesMaxActionsTotal bounds how many actions the rule engine takes for
	// the life of the process. Zero means unlimited. This is the control that
	// survives a burst the per-minute limit merely spreads out.
	RulesMaxActionsTotal uint64

	// SchedulerEnabled turns on the in-Core scheduler
	// (core/internal/scheduler). Like RulesEnabled it defaults to **off**, but
	// for a different reason: a schedule publishes only into "scheduler.*",
	// which nothing acts on until a rule says so, so it is not the capability
	// that needs an operator's consent. It is off because switching it on
	// against a NEXUSCORE_DATABASE_URL that has not had
	// deploy/migrations/0004_schedules.sql applied is a boot failure, and an
	// upgrade that breaks a running Core by default is worse than one that
	// needs a line of configuration.
	SchedulerEnabled bool

	// SchedulerReloadInterval, when > 0, makes the Scheduler re-read its
	// schedules from the store on that interval. The primary reload mechanism
	// is an explicit Reload() call; this exists for deployments where
	// schedules are written straight into Postgres with nothing in-process to
	// call it. Ignored when SchedulerEnabled is false.
	SchedulerReloadInterval time.Duration

	// SchedulerLocation is the time zone every cron expression is evaluated
	// in. nil means time.Local — an operator who writes "0 7 * * *" means
	// their own seven o'clock. It is resolved at load so an unknown zone is a
	// boot error naming the variable rather than a schedule that silently
	// fires in UTC.
	SchedulerLocation *time.Location

	// WorkflowsEnabled turns on the in-Core workflow engine
	// (core/internal/workflows). It defaults to **off**, and both of the earlier
	// reasons apply to it at once — which is why it is off rather than merely
	// off-by-convention.
	//
	// It has the rule engine's capability: a workflow step publishes onto a
	// module's inbound "*_request" topic, so an operator should switch that on
	// knowingly. And it has the scheduler's migration problem: turning it on
	// against a NEXUSCORE_DATABASE_URL that has not had
	// deploy/migrations/0007_workflows.sql applied is a boot failure.
	//
	// Note that a workflow bypasses the rule engine's spend limits entirely —
	// they are counters inside rules.Engine, not a property of the bus — so a
	// workflow whose step targets a module that charges per event is bounded
	// only by WorkflowsMaxConcurrentRuns and by the steps in the workflow.
	// docs/KNOWN_BUGS.md has this as the honest gap in KB-2's fix.
	WorkflowsEnabled bool

	// ScenarioEnabled turns on the in-Core scenario engine
	// (core/internal/scenario). Off by default, for the rule engine's reason
	// and one more of its own: it publishes into a module's inbound namespace
	// *and* it is the only component that builds a payload, driven by a text
	// file anyone with the watched folder can write. That capability needs
	// consent, and a Core that had it on by default would answer messages the
	// moment somebody saved a note.
	//
	// NEXUSCORE_SCENARIO_ENABLED, default false.
	ScenarioEnabled bool

	// SecretsPath is where the encrypted secrets file lives when the file
	// backend is in use. Empty means secrets' own default,
	// "<os.UserConfigDir()>/nexuscore/secrets.enc".
	//
	// It exists because that default is a **shared, machine-wide** location:
	// every Core on the machine, including every one a test harness starts,
	// reads and writes the same file. scenario-test.sh stores credentials for
	// its throwaway instances, so running the suite wrote test values into the
	// developer's real credential store — and, with a fresh random
	// NEXUSCORE_SECRETS_KEY each run, left behind entries nothing can decrypt.
	// secrets.Config documented this field as something config should set; it
	// never did.
	//
	// NEXUSCORE_SECRETS_PATH.
	SecretsPath string

	// SecretsForceFile skips the OS-keyring probe and uses the encrypted file
	// backend directly.
	//
	// secrets.Config says to set this explicitly for headless servers and CI
	// "rather than relying on probe-then-fallback, so a temporarily-flaky
	// keyring probe can never silently switch a real server onto the wrong
	// backend". It is also the other half of SecretsPath: redirecting the file
	// keeps a test out of the developer's *file* store, and on a desktop
	// session the keyring is preferred anyway, so without this a harness still
	// seeds the machine's keyring with its throwaway credentials.
	//
	// NEXUSCORE_SECRETS_FORCE_FILE.
	SecretsForceFile bool

	// ScenarioMaxRepliesPerMinute bounds replies across all scenarios per
	// rolling minute. 0 means the package default, negative means unlimited.
	// Ignored when ScenarioEnabled is false.
	//
	// NEXUSCORE_SCENARIO_MAX_REPLIES_PER_MINUTE.
	ScenarioMaxRepliesPerMinute int

	// ScenarioMaxActionsTotal bounds how many actions the scenario engine takes
	// for the life of the process. Zero means unlimited. It is
	// RulesMaxActionsTotal's other half of the pair the scenario spec asks for
	// by name: the control that survives a burst the per-minute window merely
	// spreads out.
	//
	// NEXUSCORE_SCENARIO_MAX_ACTIONS_TOTAL.
	ScenarioMaxActionsTotal uint64

	// WorkflowsReloadInterval, when > 0, makes the engine re-read its workflows
	// from the store on that interval. The primary reload mechanism is an
	// explicit Reload() call, which the workflows API makes after every write;
	// this exists for deployments where workflows are written straight into
	// Postgres with nothing in-process to call it. Ignored when
	// WorkflowsEnabled is false.
	WorkflowsReloadInterval time.Duration

	// WorkflowsMaxConcurrentRuns bounds how many workflow runs may be in flight
	// at once. Zero means workflows.DefaultMaxConcurrentRuns; a negative value
	// means unlimited, which has to be asked for explicitly because each run
	// holds a goroutine and a bus subscription for as long as its steps take.
	WorkflowsMaxConcurrentRuns int

	// HealthInterval is how often the Manager asks each module whether it is
	// actually working. Zero means module.DefaultHealthInterval; a negative
	// value turns polling off.
	HealthInterval time.Duration

	// Role is this node's part in a multi-node deployment — client-only (the
	// default), server, or server+aggregate. It is resolved to a cluster.Role
	// here rather than carried as a string for the reason SchedulerLocation is:
	// an unrecognized value should stop the Core at boot with the variable
	// named, not travel into the system as something nothing can interpret.
	//
	// Changing it takes a restart, deliberately. See core/internal/cluster.
	Role cluster.Role

	// NodeID names this Core. It distinguishes two Cores that are meant to be
	// different — a laptop and a server, or two deliberately separate
	// instances on one machine — from two copies of the same one, which is
	// the distinction core/internal/instance is built on. Defaults to the
	// hostname, because that is right for the single-Core-per-machine
	// deployment and wrong in a way that is immediately visible for any other.
	NodeID string

	// InstanceLockPath is where the local instance lock lives. Empty means
	// instance.DefaultPath(NodeID). Set NEXUSCORE_INSTANCE_LOCK to "none" to
	// run without one — see InstanceLockDisabled.
	InstanceLockPath string

	// InstanceLockDisabled turns the lock off entirely. It exists because a
	// guard that cannot be switched off gets worked around by deleting its
	// file, which is worse: the workaround then also defeats it in the case
	// it was protecting. Off is a decision someone can write down; a deleted
	// lock file is not. KB-46.
	InstanceLockDisabled bool

	// Peers is the static list of peer addresses, already split and checked
	// for duplicates. Empty — the default — is a single-node Core, which is
	// not a degraded one.
	//
	// From Plan M on, a peer address is a **PostgreSQL connection string** for
	// that peer's database: "postgres://user@host:5432/nexuscore", or libpq
	// keyword form. Part L left the shape deliberately unvalidated, saying it
	// was the transport question the Sync Manager would answer; the answer is
	// logical replication, so the endpoint that has to be reachable is the
	// peer's database and not its HTTP port. Core still dials none of them —
	// the replication connection is made by the local PostgreSQL server.
	//
	// The shape is checked by sync.New, and only when NEXUSCORE_SYNC_ENABLED
	// is set: a node that is not syncing has no use for the address and should
	// not be stopped at boot over the format of something nothing reads.
	Peers []string

	// SyncEnabled turns on the Sync Manager (core/internal/sync), which
	// replicates module_records between nodes with PostgreSQL logical
	// replication.
	//
	// It defaults to **off**, for the scheduler's reason rather than the rule
	// engine's. What needs consent here is not a capability — a replicated row
	// causes nothing to happen — it is that switching it on issues DDL
	// (CREATE PUBLICATION, CREATE SUBSCRIPTION) against the operator's
	// database, and does so against a schema that needs
	// deploy/migrations/0006_module_records_sync.sql applied first. An upgrade
	// that started replicating by itself, on a database that was not ready for
	// it, is exactly the kind of surprise a default should not deliver.
	//
	// With it on, three things must also hold or the Core refuses to start,
	// each naming what is missing: the role must not be client-only, the store
	// must be pgstore, and the local server must have wal_level = logical.
	SyncEnabled bool
}

// Load reads Config from environment variables:
//
//	NEXUSCORE_LISTEN_ADDR     optional, default ":8080"
//	NEXUSCORE_WEBHOOK_SECRET  required
//	NEXUSCORE_ADMIN_TOKEN     required
//	NEXUSCORE_DATABASE_URL    optional
//	NEXUSCORE_CORS_ORIGINS    optional, default "*"
//	NEXUSCORE_MODULES         optional, default "echo" (see modules.go for the
//	                          per-module NEXUSCORE_MODULE_<NAME>_* settings)
//	NEXUSCORE_RULES_ENABLED   optional, default false — the in-Core rule engine
//	NEXUSCORE_RULES_RELOAD_INTERVAL
//	                          optional, default off, e.g. "30s" — poll the rule
//	                          store on this interval as well as on Reload()
//	NEXUSCORE_SCHEDULER_ENABLED
//	                          optional, default false — the in-Core scheduler
//	NEXUSCORE_SCHEDULER_RELOAD_INTERVAL
//	                          optional, default off, e.g. "30s" — poll the
//	                          schedule store as well as on Reload()
//	NEXUSCORE_SCHEDULER_TIMEZONE
//	                          optional, default the host's local zone, e.g.
//	                          "Europe/Prague" — what "0 7 * * *" means
//	NEXUSCORE_WORKFLOWS_ENABLED
//	NEXUSCORE_SECRETS_PATH    optional — where the encrypted secrets file lives.
//	NEXUSCORE_SECRETS_FORCE_FILE
//	                          optional, default false — skip the keyring probe and
//	                          use the encrypted file. Set it on a headless server,
//	                          in CI, and in any harness.
//	                          Default is machine-wide; set it to keep a test or a
//	                          second Core out of your real credential store.
//	NEXUSCORE_SCENARIO_ENABLED
//	                          optional, default false — the in-Core scenario
//	                          engine: notes that tell bots what to answer.
//	NEXUSCORE_SCENARIO_MAX_REPLIES_PER_MINUTE
//	                          optional — actions across all scenarios per minute.
//	NEXUSCORE_SCENARIO_MAX_ACTIONS_TOTAL
//	                          optional, default unlimited — actions across all
//	                          scenarios for the life of the process.
//	                          optional, default false — the in-Core workflow
//	                          engine. Needs deploy/migrations/0007_workflows.sql.
//	NEXUSCORE_WORKFLOWS_RELOAD_INTERVAL
//	                          optional, default off, e.g. "30s" — poll the
//	                          workflow store as well as on Reload()
//	NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS
//	                          optional, default 16; negative means unlimited
//	NEXUSCORE_ROLE            optional, default "client-only" — this node's part
//	                          in a multi-node deployment; also "server" or
//	                          "server+aggregate". Changing it takes a restart.
//	NEXUSCORE_PEERS           optional, default none — comma-separated
//	                          PostgreSQL connection strings for the peer Cores'
//	                          databases, e.g.
//	                          "postgres://nexuscore@10.0.0.2:5432/nexuscore".
//	                          Core dials none of them; the local PostgreSQL
//	                          server does, when NEXUSCORE_SYNC_ENABLED is set.
//	NEXUSCORE_SYNC_ENABLED    optional, default false — replicate module_records
//	                          between nodes. Needs a role other than
//	                          client-only, NEXUSCORE_DATABASE_URL, and
//	                          deploy/migrations/0006_module_records_sync.sql.
func Load() (Config, error) {
	listenAddr, err := getEnv("NEXUSCORE_LISTEN_ADDR", ":8080")
	if err != nil {
		return Config{}, err
	}
	corsOrigins, err := getEnv("NEXUSCORE_CORS_ORIGINS", "*")
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		ListenAddr:    listenAddr,
		WebhookSecret: os.Getenv("NEXUSCORE_WEBHOOK_SECRET"),
		AdminToken:    os.Getenv("NEXUSCORE_ADMIN_TOKEN"),
		DatabaseURL:   os.Getenv("NEXUSCORE_DATABASE_URL"),
		CORSOrigins:   corsOrigins,
	}

	rulesEnabled, err := getBool("NEXUSCORE_RULES_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	cfg.RulesEnabled = rulesEnabled

	reload, err := getDuration("NEXUSCORE_RULES_RELOAD_INTERVAL", 0)
	if err != nil {
		return Config{}, err
	}
	if reload < 0 {
		return Config{}, fmt.Errorf("config: NEXUSCORE_RULES_RELOAD_INTERVAL must not be negative, got %q", reload)
	}
	cfg.RulesReloadInterval = reload

	perMin, err := getInt("NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE", 0)
	if err != nil {
		return Config{}, err
	}
	cfg.RulesMaxActionsPerMinute = perMin

	total, err := getInt("NEXUSCORE_RULES_MAX_ACTIONS_TOTAL", 0)
	if err != nil {
		return Config{}, err
	}
	if total < 0 {
		return Config{}, fmt.Errorf("config: NEXUSCORE_RULES_MAX_ACTIONS_TOTAL must not be negative, got %d", total)
	}
	cfg.RulesMaxActionsTotal = uint64(total)

	schedulerEnabled, err := getBool("NEXUSCORE_SCHEDULER_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	cfg.SchedulerEnabled = schedulerEnabled

	schedReload, err := getDuration("NEXUSCORE_SCHEDULER_RELOAD_INTERVAL", 0)
	if err != nil {
		return Config{}, err
	}
	if schedReload < 0 {
		return Config{}, fmt.Errorf("config: NEXUSCORE_SCHEDULER_RELOAD_INTERVAL must not be negative, got %q", schedReload)
	}
	cfg.SchedulerReloadInterval = schedReload

	// Resolved here rather than in the scheduler so that an unknown zone stops
	// the Core at boot with the variable named, instead of every schedule
	// quietly running in a zone the operator did not choose. A daily summary
	// arriving at the wrong hour is the kind of failure nobody reports as a
	// bug for weeks.
	if tz := strings.TrimSpace(os.Getenv("NEXUSCORE_SCHEDULER_TIMEZONE")); tz != "" {
		loc, err := time.LoadLocation(tz)
		if err != nil {
			return Config{}, fmt.Errorf(
				"config: NEXUSCORE_SCHEDULER_TIMEZONE %q is not a known IANA time zone "+
					"(e.g. \"Europe/Prague\", \"UTC\"): %w", tz, err)
		}
		cfg.SchedulerLocation = loc
	}

	workflowsEnabled, err := getBool("NEXUSCORE_WORKFLOWS_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	cfg.WorkflowsEnabled = workflowsEnabled

	scenarioEnabled, err := getBool("NEXUSCORE_SCENARIO_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	cfg.ScenarioEnabled = scenarioEnabled

	cfg.SecretsPath = strings.TrimSpace(os.Getenv("NEXUSCORE_SECRETS_PATH"))

	secretsForceFile, err := getBool("NEXUSCORE_SECRETS_FORCE_FILE", false)
	if err != nil {
		return Config{}, err
	}
	cfg.SecretsForceFile = secretsForceFile

	scenarioPerMin, err := getInt("NEXUSCORE_SCENARIO_MAX_REPLIES_PER_MINUTE", 0)
	if err != nil {
		return Config{}, err
	}
	cfg.ScenarioMaxRepliesPerMinute = scenarioPerMin

	scenarioTotal, err := getInt("NEXUSCORE_SCENARIO_MAX_ACTIONS_TOTAL", 0)
	if err != nil {
		return Config{}, err
	}
	if scenarioTotal < 0 {
		return Config{}, fmt.Errorf("config: NEXUSCORE_SCENARIO_MAX_ACTIONS_TOTAL must not be negative, got %d", scenarioTotal)
	}
	cfg.ScenarioMaxActionsTotal = uint64(scenarioTotal)

	wfReload, err := getDuration("NEXUSCORE_WORKFLOWS_RELOAD_INTERVAL", 0)
	if err != nil {
		return Config{}, err
	}
	if wfReload < 0 {
		return Config{}, fmt.Errorf("config: NEXUSCORE_WORKFLOWS_RELOAD_INTERVAL must not be negative, got %q", wfReload)
	}
	cfg.WorkflowsReloadInterval = wfReload

	// Not range-checked beyond the sign convention, unlike the two above: a
	// negative value here *means* something (unlimited), exactly as it does for
	// NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE. Refusing it would take away the
	// only way to say so.
	maxRuns, err := getInt("NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS", 0)
	if err != nil {
		return Config{}, err
	}
	cfg.WorkflowsMaxConcurrentRuns = maxRuns

	health, err := getDuration("NEXUSCORE_HEALTH_INTERVAL", 0)
	if err != nil {
		return Config{}, err
	}
	cfg.HealthInterval = health

	// Resolved here rather than in main.go so a typo stops the Core at boot
	// with the variable named — the same reason NEXUSCORE_SCHEDULER_TIMEZONE is
	// resolved here. The failure this avoids is quieter than a bad time zone: a
	// misspelt role that fell back to the default would demote a server to a
	// client, and nobody finds that out until they go looking for data the node
	// was never keeping.
	rawRole, err := getEnv("NEXUSCORE_ROLE", string(cluster.DefaultRole))
	if err != nil {
		return Config{}, err
	}
	role, err := cluster.ParseRole(rawRole)
	if err != nil {
		return Config{}, fmt.Errorf("config: NEXUSCORE_ROLE: %w", err)
	}
	cfg.Role = role

	// The node's name, defaulting to the hostname. It is not validated against
	// a pattern the way a module id is: a module id becomes an environment
	// variable name, a topic prefix and a secret key prefix, so a stray
	// character changes what those mean. A node id becomes a lock filename and
	// a log field, and over-restricting it would refuse perfectly good
	// hostnames — so only the characters that would escape the filename are
	// refused, and the rest is the operator's business.
	host, _ := os.Hostname()
	nodeID, err := getEnv("NEXUSCORE_NODE_ID", host)
	if err != nil {
		return Config{}, err
	}
	cfg.NodeID = strings.TrimSpace(nodeID)
	if strings.ContainsAny(cfg.NodeID, `/\:*?"<>|`) {
		return Config{}, fmt.Errorf(
			"config: NEXUSCORE_NODE_ID %q contains a path separator or a character "+
				"no filesystem accepts; it becomes part of the instance lock's filename", cfg.NodeID)
	}

	// The instance lock. "none" is the documented way off, for the reason
	// stated on Config.InstanceLockDisabled.
	lock := strings.TrimSpace(os.Getenv("NEXUSCORE_INSTANCE_LOCK"))
	if strings.EqualFold(lock, "none") {
		cfg.InstanceLockDisabled = true
	} else {
		cfg.InstanceLockPath = lock
	}

	// Split like NEXUSCORE_CORS_ORIGINS, with duplicates refused like
	// NEXUSCORE_MODULES' — see cluster.ParsePeers for why that pair of choices
	// is not inconsistent.
	peers, err := cluster.ParsePeers(os.Getenv("NEXUSCORE_PEERS"))
	if err != nil {
		return Config{}, fmt.Errorf("config: NEXUSCORE_PEERS: %w", err)
	}
	cfg.Peers = peers

	syncEnabled, err := getBool("NEXUSCORE_SYNC_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	cfg.SyncEnabled = syncEnabled

	// The two things about sync that are answerable from configuration alone
	// are settled here, for the reason NEXUSCORE_ROLE and
	// NEXUSCORE_SCHEDULER_TIMEZONE are: a local mistake should stop the Core
	// before it opens a database connection, not after. The third condition —
	// that the store can actually replicate — needs the store, so it stays in
	// main.go.
	//
	// Both are checked only when sync is on. A node that is not replicating
	// has no use for a peer address, and refusing to boot over the format of a
	// string nothing reads would make Part L's peer list harder to carry than
	// it is worth.
	if cfg.SyncEnabled {
		if cfg.Role == cluster.RoleClientOnly {
			return Config{}, fmt.Errorf(
				"config: NEXUSCORE_SYNC_ENABLED is set but NEXUSCORE_ROLE is %s, which never "+
					"publishes or subscribes: set the role to %s or %s on the machines that hold "+
					"shared data, and leave sync off on the ones that do not",
				cluster.RoleClientOnly, cluster.RoleServer, cluster.RoleServerAggregate)
		}
		for _, p := range cfg.Peers {
			if err := sync.ValidatePeerAddr(p); err != nil {
				return Config{}, fmt.Errorf("config: %w", err)
			}
		}
	}

	if cfg.WebhookSecret == "" {
		return Config{}, fmt.Errorf("config: NEXUSCORE_WEBHOOK_SECRET is required but not set")
	}
	if cfg.AdminToken == "" {
		return Config{}, fmt.Errorf("config: NEXUSCORE_ADMIN_TOKEN is required but not set")
	}

	mods, err := loadModules()
	if err != nil {
		return Config{}, err
	}
	cfg.Modules = mods

	return cfg, nil
}

// getEnv returns key's value, or def when key is not set at all.
//
// A variable that is *set and empty* is an error, not a request for the
// default. Treating "" as unset is the trap loadModules already names as
// folklore and fixed for NEXUSCORE_MODULES — and it was worse here, because it
// compounds with ApplyFile: os.LookupEnv reports an empty variable as set, so
// the settings file is skipped, and then this handed back the default anyway.
// NEXUSCORE_CORS_ORIGINS= — a blank line in a .env, an unset Environment= in a
// unit file — therefore discarded the tightened value in nexuscore.json and
// reverted to "*", which echoes any Origin back with
// Access-Control-Allow-Headers: Authorization.
//
// The difference from NEXUSCORE_MODULES is that there an explicit empty *is* a
// value ("no modules"). For everything read through here it is not one, so the
// answer is a boot error naming the variable rather than a guess.
func getEnv(key, def string) (string, error) {
	v, set := os.LookupEnv(key)
	if !set {
		return def, nil
	}
	if strings.TrimSpace(v) == "" {
		return "", fmt.Errorf("config: %s is set but empty, which is not a value: "+
			"unset it to use the default (%q), or give it one", key, def)
	}
	return v, nil
}

// getBool parses a boolean setting, accepting everything strconv.ParseBool
// does ("1", "t", "true", "TRUE", "0", "false", …). An unparseable value is an
// error rather than a silent false: "NEXUSCORE_RULES_ENABLED=yes" quietly
// meaning "no" is exactly the kind of configuration surprise this refuses.
func getBool(key string, def bool) (bool, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("config: %s must be a boolean (true/false), got %q", key, raw)
	}
	return v, nil
}

// getInt parses an integer setting. Unparseable is an error, for the same
// reason getBool's is.
func getInt(key string, def int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("config: %s must be a whole number, got %q", key, raw)
	}
	return v, nil
}

// getDuration parses a Go duration setting ("30s", "5m"). Unparseable is an
// error, for the same reason getBool's is.
func getDuration(key string, def time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return def, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be a duration such as \"30s\", got %q", key, raw)
	}
	return v, nil
}
