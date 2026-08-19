package config

import (
	"fmt"
	"os"
	"strings"

	"nexuscore/core/internal/module"
)

// ModuleSpec describes one module to register at startup. It is deliberately
// transport-agnostic: main.go turns a spec into either an in-process
// module.Module or a grpcmodule.Proxy fronting an out-of-process one, so
// adding a module is a configuration change rather than an edit to main.go's
// wiring.
type ModuleSpec struct {
	// Name is the module's id — "echo", "discord" — and the identity Core
	// scopes its secrets, records, and event topics to.
	Name string

	// Command, when set, is the out-of-process module's binary and arguments.
	// Core spawns it at Start and shuts it down at Stop. Empty means either
	// an in-process module or one managed out of band (then Addr is required).
	Command []string

	// Addr is the address the module's ModuleService listens on. Empty with a
	// Command set means Core picks a free loopback port and tells the module
	// about it at spawn time.
	Addr string
}

// defaultModules is what Core registers when NEXUSCORE_MODULES is unset:
// nothing.
//
// It used to be "echo", and echo subscribes to "*" and republishes everything
// as "echo.<topic>" — so every deployment that never edited its configuration
// paid a doubled event rate and a doubled store forever, for a demo. A default
// that costs something in production is not a good default. Ask for it by name
// (NEXUSCORE_MODULES=echo) when you want the loop demonstrated.
// docs/KNOWN_BUGS.md KB-5.
const defaultModules = ""

// noModules is an explicit way to say "register nothing", for anyone who finds
// an empty string ambiguous or has tooling that cannot express one.
const noModules = "none"

// loadModules reads the module list from the environment:
//
//	NEXUSCORE_MODULES                    comma-separated ids, default none (KB-5)
//	NEXUSCORE_MODULE_<NAME>_COMMAND      binary + args for an out-of-process module
//	NEXUSCORE_MODULE_<NAME>_ADDR         where that module serves ModuleService
//
// <NAME> is the id upper-cased with every character outside [A-Z0-9]
// replaced by "_", so the discord module reads
// NEXUSCORE_MODULE_DISCORD_COMMAND.
//
// For example, running Core with the built-in echo module plus the
// out-of-process Discord module (bundled, so the command is this binary):
//
//	NEXUSCORE_MODULES=echo,discord
//	NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/nexuscore module discord
func loadModules() ([]ModuleSpec, error) {
	// LookupEnv, not getEnv: an explicitly empty NEXUSCORE_MODULES means "no
	// modules" and must not fall back to the default. It used to, which is why
	// NEXUSCORE_MODULES="" quietly gave you echo back while
	// NEXUSCORE_MODULES=" " — a single space — worked, purely because the
	// parser skipped blank entries after the empty-means-default check. That
	// was folklore, not a setting.
	raw, set := os.LookupEnv("NEXUSCORE_MODULES")
	if !set {
		raw = defaultModules
	}
	if strings.EqualFold(strings.TrimSpace(raw), noModules) {
		raw = ""
	}

	var specs []ModuleSpec
	seen := make(map[string]bool)
	for _, name := range strings.Split(raw, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if err := module.ValidName(name); err != nil {
			return nil, fmt.Errorf("config: NEXUSCORE_MODULES entry %q is not a usable module id: %w", name, err)
		}
		if seen[name] {
			return nil, fmt.Errorf("config: NEXUSCORE_MODULES lists %q more than once", name)
		}
		seen[name] = true

		prefix := "NEXUSCORE_MODULE_" + envName(name) + "_"
		spec := ModuleSpec{
			Name: name,
			Addr: strings.TrimSpace(os.Getenv(prefix + "ADDR")),
		}
		// Fields returns an empty (non-nil) slice for an unset variable;
		// normalise it so "no command" is one value, not two.
		if cmd := strings.Fields(os.Getenv(prefix + "COMMAND")); len(cmd) > 0 {
			spec.Command = cmd
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// envName converts a module id into the environment-variable form used by
// its per-module settings.
func envName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}
