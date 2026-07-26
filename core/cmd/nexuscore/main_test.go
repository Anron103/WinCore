package main

import (
	"strings"
	"testing"

	"nexuscore/core/internal/config"
	"nexuscore/core/internal/module/grpcmodule"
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
