// Package modulekit is the code every NexusCore module needs and none of them
// may import from Core.
//
// A module runs in its own process and may not import `core/internal/*` — that
// ban is what keeps modules genuinely out-of-process (docs/ARCHITECTURE.md,
// "Why modules are separate processes"). The consequence was that six modules
// each carried their own copy of the same twenty lines: the spawn env-var
// names, the "who am I" resolution, and a `main` that listens and serves. Every
// cross-cutting fix had to be made six times and drifted. docs/KNOWN_BUGS.md
// KB-20.
//
// `proto/` is the one place both sides may import, so this lives here. It is a
// **separate package** from the generated stubs on purpose: `proto/gen/` is
// regenerated and must stay machine-owned, and hand-written code beside it
// would eventually be overwritten by somebody running the generator.
//
// # What is here and what is not
//
// Only the things that are identical in every module and that a module cannot
// get from Core: the environment contract, the entry point, and — in runtime.go
// — the run-state guard Stop needs, reading a secret, scrubbing a credential
// out of somebody else's error text, and the 429 retry. A module's own
// behaviour stays in the module.
//
// The rule is "identical in *every* module", and it is a rule rather than a
// habit because one shared package that grows without one becomes the dumping
// ground the import ban was trying to prevent.
//
// The folder-watching helper is the worked example of that rule being applied,
// not an exception to it: it is identical in the two folder modules and absent
// from the other four, so it is its own package — folderkit, in this directory.
// This paragraph used to say it was "deliberately not here". That was written
// before it arrived and left standing beside it, which is how a boundary
// becomes folklore.
package modulekit

import (
	"log"
	"net"
	"os"
	"strings"

	"google.golang.org/grpc"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// The three variables Core sets when it spawns a module. They are read from the
// environment at spawn time and never over gRPC, which is the convention
// docs/ARCHITECTURE.md states: live calls go over the wire, wiring does not.
const (
	// EnvCoreAddr is where to reach CoreService.
	EnvCoreAddr = "NEXUSCORE_CORE_ADDR"

	// EnvModuleAddr is where this module must serve ModuleService.
	EnvModuleAddr = "NEXUSCORE_MODULE_ADDR"

	// EnvModuleID is the id Core registered this process under.
	//
	// It exists because **a module's identity is configuration, never code**
	// (KB-45). Core enforces the "module.<id>." namespace from the name in its
	// configuration; a module that answered "who am I" with a compile-time
	// constant agreed with Core only while the two happened to match, and a
	// second instance of any module could not start at all.
	EnvModuleID = "NEXUSCORE_MODULE_ID"
)

// ModuleID is this process's id: EnvModuleID when Core set it, otherwise
// fallback — the module's historical name, for a process nobody named.
//
// The fallback is not politeness. A module started by hand, or by a Core that
// predates EnvModuleID, must behave exactly as it did before, and
// scenario-test.sh step 8 holds that.
func ModuleID(fallback string) string {
	if id := strings.TrimSpace(os.Getenv(EnvModuleID)); id != "" {
		return id
	}
	return fallback
}

// SettingName is the environment variable one module instance reads for one of
// its own settings: NEXUSCORE_<MODULE ID>_<SETTING>.
//
// The id is upper-cased with every character outside [A-Z0-9] replaced by "_",
// which is exactly what `core/internal/config.envName` does for
// NEXUSCORE_MODULE_<NAME>_COMMAND. The two must agree — an operator who wrote
// NEXUSCORE_NOTES_A_COMMAND to spawn an instance expects
// NEXUSCORE_NOTES_A_FOLDER_PATH to configure the same one — and this is the
// only other place that rule is written down.
func SettingName(moduleID, setting string) string {
	return "NEXUSCORE_" + envName(moduleID) + "_" + strings.ToUpper(setting)
}

// Setting reads one of this instance's settings, falling back to the module's
// historical variable name when the per-instance one is not set.
//
// # Why the fallback, and why this function exists at all
//
// KB-45 made a module's *identity* configuration. Its *settings* were left
// compiled in: every module read a constant like
// NEXUSCORE_NOTEPADPP_FOLDER_PATH, so two instances of one template read one
// value. Two folder watchers ended up on the same folder — publishing every
// save twice, each seeing the other's writes as external edits — and two AI
// instances could not have different providers. Confirmed by running it, not by
// reading it: with NEXUSCORE_NOTES_A_FOLDER_PATH and
// NEXUSCORE_NOTES_B_FOLDER_PATH both set, both instances watched folder A.
//
// So: NEXUSCORE_<THIS INSTANCE>_<SETTING> wins, and the historical name is the
// fallback. The fallback keeps every existing deployment and every existing
// check working unchanged — for a module running under its own name the two
// names are the same string anyway — while a renamed instance finally gets its
// own configuration.
//
// fallbackID is the module's historical id (the same value passed to ModuleID),
// not a value. It returns the resolved value and the variable name it came
// from, because the name is what an error message has to say: "X is not set" is
// useless when the reader cannot tell which X was looked for.
func Setting(moduleID, fallbackID, setting string) (value, from string) {
	return SettingFrom(os.Getenv, moduleID, fallbackID, setting)
}

// SettingFrom is Setting reading from getenv instead of the process
// environment. Every module that loads configuration already takes a getenv so
// its tests can supply one without mutating the process; this keeps that
// working rather than forcing those tests to set real variables.
func SettingFrom(getenv func(string) string, moduleID, fallbackID, setting string) (value, from string) {
	name := SettingName(moduleID, setting)
	if v := strings.TrimSpace(getenv(name)); v != "" {
		return v, name
	}
	historical := SettingName(fallbackID, setting)
	if historical != name {
		if v := strings.TrimSpace(getenv(historical)); v != "" {
			return v, historical
		}
	}
	// Nothing set: report the *per-instance* name, because that is the one the
	// operator should be setting from now on.
	return "", name
}

// envName converts a module id into its environment-variable form. It is
// core/internal/config.envName, and the two are a matched pair — see
// SettingName.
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

// Serve is a module's whole main: read the two addresses Core supplied, listen,
// register the server newServer builds, and serve until the process ends.
//
// It never returns. Every failure here is fatal by design — a module that could
// not listen has no way to be asked to do anything, and exiting is what lets
// Core notice and report it. name is the module's own name, used only in log
// lines, so the six modules' logs read exactly as they did before.
func Serve(name string, newServer func(coreAddr string) modulev1.ModuleServiceServer) {
	moduleAddr := os.Getenv(EnvModuleAddr)
	if moduleAddr == "" {
		log.Fatalf("%s: %s is not set", name, EnvModuleAddr)
	}
	coreAddr := os.Getenv(EnvCoreAddr)
	if coreAddr == "" {
		log.Fatalf("%s: %s is not set", name, EnvCoreAddr)
	}

	lis, err := net.Listen("tcp", moduleAddr)
	if err != nil {
		log.Fatalf("%s: listen %s: %v", name, moduleAddr, err)
	}

	s := grpc.NewServer()
	modulev1.RegisterModuleServiceServer(s, newServer(coreAddr))
	log.Printf("%s: ModuleService listening on %s, CoreService at %s", name, moduleAddr, coreAddr)
	if err := s.Serve(lis); err != nil {
		log.Fatalf("%s: serve: %v", name, err)
	}
}
