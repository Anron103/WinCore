// Package config loads NexusCore's runtime configuration from
// environment variables. There is deliberately no config file format
// yet — one can be layered on top of Config later without changing how
// the rest of the Core consumes it.
package config

import (
	"fmt"
	"os"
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

	// DatabaseURL, if set, points at a PostgreSQL instance. main.go
	// currently refuses to start when this is set: pgstore exists as its
	// own module but isn't wired in yet, and starting anyway would
	// silently hand you an in-memory store when you asked for
	// persistence. See docs/NexusCore_Consolidated_Architecture.md,
	// "About pgstore."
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
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:    getEnv("NEXUSCORE_LISTEN_ADDR", ":8080"),
		WebhookSecret: os.Getenv("NEXUSCORE_WEBHOOK_SECRET"),
		AdminToken:    os.Getenv("NEXUSCORE_ADMIN_TOKEN"),
		DatabaseURL:   os.Getenv("NEXUSCORE_DATABASE_URL"),
		CORSOrigins:   getEnv("NEXUSCORE_CORS_ORIGINS", "*"),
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

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
