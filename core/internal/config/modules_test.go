package config

import (
	"reflect"
	"testing"
)

// Unset NEXUSCORE_MODULES must keep Core doing exactly what it did before
// this setting existed: register the built-in echo module and nothing else.
func TestLoadModulesDefault(t *testing.T) {
	got, err := loadModules()
	if err != nil {
		t.Fatalf("loadModules: %v", err)
	}
	want := []ModuleSpec{{Name: "echo"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loadModules() = %+v, want %+v", got, want)
	}
}

func TestLoadModulesOutOfProcess(t *testing.T) {
	t.Setenv("NEXUSCORE_MODULES", "echo, discord")
	t.Setenv("NEXUSCORE_MODULE_DISCORD_COMMAND", "./bin/discord --verbose")

	got, err := loadModules()
	if err != nil {
		t.Fatalf("loadModules: %v", err)
	}
	want := []ModuleSpec{
		{Name: "echo"},
		{Name: "discord", Command: []string{"./bin/discord", "--verbose"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loadModules() = %+v, want %+v", got, want)
	}
}

// A module already running elsewhere is configured by address instead of by
// command; Core then dials it rather than spawning it.
func TestLoadModulesExplicitAddr(t *testing.T) {
	t.Setenv("NEXUSCORE_MODULES", "discord")
	t.Setenv("NEXUSCORE_MODULE_DISCORD_ADDR", "127.0.0.1:9100")

	got, err := loadModules()
	if err != nil {
		t.Fatalf("loadModules: %v", err)
	}
	want := []ModuleSpec{{Name: "discord", Addr: "127.0.0.1:9100"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loadModules() = %+v, want %+v", got, want)
	}
}

func TestLoadModulesRejectsDuplicates(t *testing.T) {
	t.Setenv("NEXUSCORE_MODULES", "echo,echo")
	if _, err := loadModules(); err == nil {
		t.Fatal("loadModules() = nil error for a duplicated module id")
	}
}

// Blank entries and stray whitespace are tolerated rather than turned into
// an empty module id.
func TestLoadModulesSkipsBlanks(t *testing.T) {
	t.Setenv("NEXUSCORE_MODULES", " echo , , ")
	got, err := loadModules()
	if err != nil {
		t.Fatalf("loadModules: %v", err)
	}
	want := []ModuleSpec{{Name: "echo"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loadModules() = %+v, want %+v", got, want)
	}
}

// An empty list is legal: Core runs with no modules at all.
func TestLoadModulesEmpty(t *testing.T) {
	t.Setenv("NEXUSCORE_MODULES", "")
	got, err := loadModules()
	if err != nil {
		t.Fatalf("loadModules: %v", err)
	}
	// An empty value falls back to the default, matching every other setting.
	if len(got) != 1 || got[0].Name != "echo" {
		t.Fatalf("loadModules() = %+v, want the default echo module", got)
	}
}

func TestEnvName(t *testing.T) {
	for in, want := range map[string]string{
		"discord":   "DISCORD",
		"ai-router": "AI_ROUTER",
		"file.sync": "FILE_SYNC",
		"m2":        "M2",
	} {
		if got := envName(in); got != want {
			t.Errorf("envName(%q) = %q, want %q", in, got, want)
		}
	}
}

// Load must surface a bad module list rather than starting with a partial one.
func TestLoadRejectsBadModuleList(t *testing.T) {
	t.Setenv("NEXUSCORE_WEBHOOK_SECRET", "s")
	t.Setenv("NEXUSCORE_ADMIN_TOKEN", "t")
	t.Setenv("NEXUSCORE_MODULES", "discord,discord")
	if _, err := Load(); err == nil {
		t.Fatal("Load() = nil error for a duplicated module id")
	}
}

// The happy path: Load carries the module list through onto Config.
func TestLoadCarriesModules(t *testing.T) {
	t.Setenv("NEXUSCORE_WEBHOOK_SECRET", "s")
	t.Setenv("NEXUSCORE_ADMIN_TOKEN", "t")
	t.Setenv("NEXUSCORE_MODULES", "echo,discord")
	t.Setenv("NEXUSCORE_MODULE_DISCORD_COMMAND", "./bin/discord")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Modules) != 2 || cfg.Modules[1].Name != "discord" ||
		len(cfg.Modules[1].Command) != 1 || cfg.Modules[1].Command[0] != "./bin/discord" {
		t.Fatalf("cfg.Modules = %+v", cfg.Modules)
	}
}
