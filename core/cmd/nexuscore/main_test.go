package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"nexuscore/core/internal/config"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/grpcmodule"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
)

// The built-in module still resolves by name, so the default configuration
// registers exactly what Core registered before the seam existed.
func TestBuildModuleInProcess(t *testing.T) {
	mod, err := buildModule(config.ModuleSpec{Name: "echo"})
	if err != nil {
		t.Fatalf("buildModule: %v", err)
	}
	if mod.Name() != "echo" {
		t.Fatalf("Name() = %q, want echo", mod.Name())
	}
	if _, ok := mod.(*grpcmodule.Proxy); ok {
		t.Fatal("echo was built as a gRPC proxy; it is in-process")
	}
}

// Anything not compiled into Core becomes a grpcmodule.Proxy — the path every
// module from the Discord module onwards takes.
func TestBuildModuleOutOfProcessSpawned(t *testing.T) {
	mod, err := buildModule(config.ModuleSpec{Name: "discord", Command: []string{"./bin/discord"}})
	if err != nil {
		t.Fatalf("buildModule: %v", err)
	}
	if mod.Name() != "discord" {
		t.Fatalf("Name() = %q, want discord", mod.Name())
	}
	if _, ok := mod.(*grpcmodule.Proxy); !ok {
		t.Fatalf("discord was built as %T, want *grpcmodule.Proxy", mod)
	}
}

func TestBuildModuleOutOfProcessByAddr(t *testing.T) {
	mod, err := buildModule(config.ModuleSpec{Name: "discord", Addr: "127.0.0.1:9100"})
	if err != nil {
		t.Fatalf("buildModule: %v", err)
	}
	if _, ok := mod.(*grpcmodule.Proxy); !ok {
		t.Fatalf("built %T, want *grpcmodule.Proxy", mod)
	}
}

// An unknown module with neither a command nor an address is a configuration
// mistake Core should name precisely, not start and fail obscurely.
func TestBuildModuleUnknownNeedsCommandOrAddr(t *testing.T) {
	_, err := buildModule(config.ModuleSpec{Name: "discord"})
	if err == nil {
		t.Fatal("buildModule = nil error for an unknown module with no command or address")
	}
	if !strings.Contains(err.Error(), "NEXUSCORE_MODULE_DISCORD_COMMAND") {
		t.Errorf("error does not name the setting to fix: %v", err)
	}
}

// Pointing a built-in module at a binary is a mistake too — silently ignoring
// the setting would leave the operator believing it took effect.
func TestBuildModuleBuiltInRejectsCommand(t *testing.T) {
	_, err := buildModule(config.ModuleSpec{Name: "echo", Command: []string{"./bin/echo"}})
	if err == nil {
		t.Fatal("buildModule = nil error for a built-in module given a command")
	}
}

// A module that fails to start is reported, not fatal — so the startup log
// has to be able to name which ones failed. This is the reporting half of
// that behaviour; grpcmodule's TestManagerIsolatesOneFailingModule covers the
// isolation half.
func TestFailedModules(t *testing.T) {
	mgr := module.NewManager(module.Deps{
		Bus:     eventbus.New(0),
		Store:   memstore.New(),
		Secrets: secrets.Unavailable(errors.New("test: no secrets")),
		Logger:  slog.Default(),
	})

	// An out-of-process module pointed at a binary that does not exist: it
	// fails to start, and Core must survive it.
	broken, err := buildModule(config.ModuleSpec{
		Name:    "broken",
		Command: []string{"/nonexistent/nexuscore-module-binary"},
	})
	if err != nil {
		t.Fatalf("buildModule: %v", err)
	}
	if err := mgr.Register(broken); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := mgr.Register(mustBuild(t, config.ModuleSpec{Name: "echo"})); err != nil {
		t.Fatalf("register echo: %v", err)
	}

	if err := mgr.StartAll(context.Background()); err == nil {
		t.Fatal("StartAll = nil error with a module that cannot start")
	}

	got := failedModules(mgr)
	if len(got) != 1 || got[0] != "broken" {
		t.Fatalf("failedModules() = %v, want [broken]", got)
	}

	// The healthy module still started, which is the point of not being fatal.
	for _, info := range mgr.List() {
		if info.Name == "echo" && info.Status != module.StatusRunning {
			t.Errorf("echo status = %s, want running", info.Status)
		}
	}
	if err := mgr.StopAll(context.Background()); err != nil {
		t.Errorf("StopAll: %v", err)
	}
}

func mustBuild(t *testing.T, spec config.ModuleSpec) module.Module {
	t.Helper()
	m, err := buildModule(spec)
	if err != nil {
		t.Fatalf("buildModule(%q): %v", spec.Name, err)
	}
	return m
}

func TestFreeLoopbackAddr(t *testing.T) {
	addr, err := freeLoopbackAddr()
	if err != nil {
		t.Fatalf("freeLoopbackAddr: %v", err)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("addr = %q, want a 127.0.0.1 address", addr)
	}
	if strings.HasSuffix(addr, ":0") {
		t.Fatalf("addr = %q, want a concrete port", addr)
	}
}
