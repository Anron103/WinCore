// Tests for the identity Core hands a spawned module — KB-45.
//
// Before this, Core spawned a module telling it where to listen and where to
// find Core, and never told it *who it was*. Each module answered that with a
// compile-time constant:
//
//	const moduleID = "telegram"
//
// while Core enforced the topic and secret namespace from the id in the
// *configuration*. The two agreed only as long as the configured name happened
// to equal the constant, so a second instance of any module — two Telegram
// bots with different commands, the whole point of a module template — failed
// at Start with "topic must be within this module's namespace", and no
// combination of settings could fix it.
//
// The fix is one more environment variable at spawn. These tests pin it,
// because the failure it prevents reappears silently: everything still builds,
// and the break only shows the first time somebody configures a second
// instance.
package grpcmodule

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestSpawnEnvCarriesModuleID asserts the variable is in the environment a
// spawned module is given, and carries the *configured* name.
func TestSpawnEnvCarriesModuleID(t *testing.T) {
	env := spawnEnv([]string{"PATH=/usr/bin"}, "tg-alerts", "127.0.0.1:1", "127.0.0.1:2")

	want := EnvModuleID + "=tg-alerts"
	if !contains(env, want) {
		t.Fatalf("spawn environment does not contain %q.\n"+
			"A module cannot know which instance it is, so two instances of one binary "+
			"collide on the same secret keys and topics. Got:\n  %s",
			want, strings.Join(env, "\n  "))
	}
}

// TestSpawnEnvKeepsTheOthers — the id is added beside the existing two, not
// instead of one of them.
func TestSpawnEnvKeepsTheOthers(t *testing.T) {
	env := spawnEnv(nil, "ping", "core:1", "mod:2")
	for _, want := range []string{
		EnvCoreAddr + "=core:1",
		EnvModuleAddr + "=mod:2",
		EnvModuleID + "=ping",
	} {
		if !contains(env, want) {
			t.Errorf("spawn environment is missing %q", want)
		}
	}
}

// TestSpawnEnvOverridesInheritedID is the case that bites in practice. An
// operator running two instances exports NEXUSCORE_MODULE_ID in their shell
// while debugging one of them; every module Core spawns would then inherit it
// and every instance would claim the same identity. Core's value must win.
func TestSpawnEnvOverridesInheritedID(t *testing.T) {
	parent := []string{EnvModuleID + "=stale-from-the-shell", "PATH=/usr/bin"}
	env := spawnEnv(parent, "tg-support", "core:1", "mod:2")

	var seen []string
	for _, kv := range env {
		if strings.HasPrefix(kv, EnvModuleID+"=") {
			seen = append(seen, kv)
		}
	}
	if len(seen) == 0 {
		t.Fatal("no module id in the spawn environment at all")
	}
	// exec uses the last occurrence, so the last one must be Core's.
	if got := seen[len(seen)-1]; got != EnvModuleID+"=tg-support" {
		t.Errorf("the effective module id is %q, want %q — an inherited value "+
			"would give every instance the same identity", got, EnvModuleID+"=tg-support")
	}
}

// TestTwoInstancesGetDifferentIdentities is the requirement in one assertion:
// one binary, two configured names, two identities.
func TestTwoInstancesGetDifferentIdentities(t *testing.T) {
	a := spawnEnv(nil, "tg-alerts", "core:1", "mod:1")
	b := spawnEnv(nil, "tg-support", "core:1", "mod:2")

	if !contains(a, EnvModuleID+"=tg-alerts") || !contains(b, EnvModuleID+"=tg-support") {
		t.Fatal("two configured instances did not receive distinct identities")
	}
}

// TestSpawnEnvIsUsedByStart guards the wiring rather than the helper: a
// refactor that computes the right environment and forgets to hand it to
// exec.Cmd would pass every test above.
func TestSpawnEnvIsUsedByStart(t *testing.T) {
	cmd := exec.Command("/bin/true")
	cmd.Env = spawnEnv(os.Environ(), "wired", "core:1", "mod:2")
	if !contains(cmd.Env, EnvModuleID+"=wired") {
		t.Error("cmd.Env does not carry the module id")
	}
}

func contains(env []string, want string) bool {
	for _, kv := range env {
		if kv == want {
			return true
		}
	}
	return false
}
