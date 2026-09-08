package config

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"nexuscore/core/internal/cluster"
)

// setRequired sets the two variables Core refuses to start without, so a test
// about anything else is not really a test about those.
func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("NEXUSCORE_WEBHOOK_SECRET", "test-secret")
	t.Setenv("NEXUSCORE_ADMIN_TOKEN", "test-token")
	t.Setenv("NEXUSCORE_MODULES", "none")
}

// An unset NEXUSCORE_ROLE is client-only and no peers: the single-node
// deployment is the one that needs no configuration to be correct.
func TestLoadRoleDefault(t *testing.T) {
	setRequired(t)
	// Unset, not empty: an empty NEXUSCORE_ROLE is now a boot error naming the
	// variable, which is the point — "" was never a role, it was a typo that
	// looked like a default. t.Setenv first so the cleanup still restores
	// whatever the developer had.
	t.Setenv("NEXUSCORE_ROLE", "placeholder")
	os.Unsetenv("NEXUSCORE_ROLE")
	t.Setenv("NEXUSCORE_PEERS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Role != cluster.RoleClientOnly {
		t.Fatalf("Role = %q; want %q by default", cfg.Role, cluster.RoleClientOnly)
	}
	if len(cfg.Peers) != 0 {
		t.Fatalf("Peers = %v; want none by default", cfg.Peers)
	}
}

func TestLoadRoleAndPeers(t *testing.T) {
	setRequired(t)
	t.Setenv("NEXUSCORE_ROLE", " Server+Aggregate ")
	t.Setenv("NEXUSCORE_PEERS", " 10.0.0.2:8080 ,10.0.0.3:8080, ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Role != cluster.RoleServerAggregate {
		t.Fatalf("Role = %q; want %q", cfg.Role, cluster.RoleServerAggregate)
	}
	want := []string{"10.0.0.2:8080", "10.0.0.3:8080"}
	if !reflect.DeepEqual(cfg.Peers, want) {
		t.Fatalf("Peers = %v; want %v", cfg.Peers, want)
	}
}

// A misspelt role is a boot error naming the variable, not a silent demotion
// to the default — the failure it prevents is a node that was meant to serve
// coming up client-only and nobody noticing until data is missing.
func TestLoadRejectsUnknownRole(t *testing.T) {
	setRequired(t)
	t.Setenv("NEXUSCORE_ROLE", "primary")

	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted NEXUSCORE_ROLE=primary")
	}
	for _, want := range []string{"NEXUSCORE_ROLE", "primary", "client-only", "server", "server+aggregate"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
}

func TestLoadRejectsDuplicatePeer(t *testing.T) {
	setRequired(t)
	t.Setenv("NEXUSCORE_PEERS", "10.0.0.2:8080,10.0.0.2:8080")

	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted a peer listed twice")
	}
	if !strings.Contains(err.Error(), "NEXUSCORE_PEERS") {
		t.Fatalf("error %q does not name the variable", err)
	}
}
