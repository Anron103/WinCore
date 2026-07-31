package config

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Unset NEXUSCORE_MODULES registers **nothing**.
//
// It used to register echo, which subscribes to "*" and republishes
// everything — so every deployment that never edited its configuration paid a
// doubled event rate and a doubled store forever, for a demo. A default that
// costs something in production is not a good default. docs/KNOWN_BUGS.md
// KB-5.
func TestLoadModulesDefault(t *testing.T) {
	t.Setenv("NEXUSCORE_MODULES", "") // t.Setenv then Unsetenv: restored either way
	os.Unsetenv("NEXUSCORE_MODULES")

	got, err := loadModules()
	if err != nil {
		t.Fatalf("loadModules: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("loadModules() = %+v, want no modules by default", got)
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

// "No modules" is expressible, and every spelling of it means the same thing.
//
// It used to be folklore: NEXUSCORE_MODULES="" fell back to the default and
// silently gave you echo, while NEXUSCORE_MODULES=" " — a single space —
// worked, purely because the parser skipped blank entries after the
// empty-means-default check. Nobody who had not read loadModules could have
// known that. docs/KNOWN_BUGS.md KB-5.
func TestLoadModulesNone(t *testing.T) {
	for _, raw := range []string{"", " ", ",", " , ", "none", "NONE", " none "} {
		t.Run(fmt.Sprintf("%q", raw), func(t *testing.T) {
			t.Setenv("NEXUSCORE_MODULES", raw)
			got, err := loadModules()
			if err != nil {
				t.Fatalf("loadModules: %v", err)
			}
			if len(got) != 0 {
				t.Fatalf("loadModules() = %+v, want no modules", got)
			}
		})
	}
}

// A module id that would redraw the topic or secret namespace is refused at
// the point it is configured, naming the setting. docs/KNOWN_BUGS.md KB-18.
func TestLoadModulesRejectsBadIDs(t *testing.T) {
	for _, raw := range []string{"a.b", "UPPER", ".leading", "1digit"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("NEXUSCORE_MODULES", raw)
			if _, err := loadModules(); err == nil {
				t.Fatalf("loadModules accepted the module id %q", raw)
			} else if !strings.Contains(err.Error(), "NEXUSCORE_MODULES") {
				t.Fatalf("the error does not name the setting to fix: %v", err)
			}
		})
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
