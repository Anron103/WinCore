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

	// HealthInterval is how often the Manager asks each module whether it is
	// actually working. Zero means module.DefaultHealthInterval; a negative
	// value turns polling off.
	HealthInterval time.Duration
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
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:    getEnv("NEXUSCORE_LISTEN_ADDR", ":8080"),
		WebhookSecret: os.Getenv("NEXUSCORE_WEBHOOK_SECRET"),
		AdminToken:    os.Getenv("NEXUSCORE_ADMIN_TOKEN"),
		DatabaseURL:   os.Getenv("NEXUSCORE_DATABASE_URL"),
		CORSOrigins:   getEnv("NEXUSCORE_CORS_ORIGINS", "*"),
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

	health, err := getDuration("NEXUSCORE_HEALTH_INTERVAL", 0)
	if err != nil {
		return Config{}, err
	}
	cfg.HealthInterval = health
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

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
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
