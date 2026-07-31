package cluster

import (
	"strings"
	"testing"
)

func TestRoleValid(t *testing.T) {
	for _, r := range Roles {
		if !r.Valid() {
			t.Fatalf("Roles contains %q but Valid() says no", r)
		}
	}
	// The zero value is not a role. An unset NEXUSCORE_ROLE must not become a
	// claim about the machine.
	for _, r := range []Role{"", "aggregate", "primary", "server-aggregate", "client"} {
		if r.Valid() {
			t.Fatalf("Valid() accepted %q", r)
		}
	}
	if DefaultRole != RoleClientOnly {
		t.Fatalf("DefaultRole = %q; the least privileged role is the safe default", DefaultRole)
	}
}

func TestParseRole(t *testing.T) {
	for raw, want := range map[string]Role{
		"client-only":      RoleClientOnly,
		"  client-only  ":  RoleClientOnly,
		"server":           RoleServer,
		"SERVER":           RoleServer,
		"Server+Aggregate": RoleServerAggregate,
		"server+aggregate": RoleServerAggregate,
	} {
		got, err := ParseRole(raw)
		if err != nil {
			t.Fatalf("ParseRole(%q): %v", raw, err)
		}
		if got != want {
			t.Fatalf("ParseRole(%q) = %q; want %q", raw, got, want)
		}
	}

	// Synonyms are not roles: a second name for a role is a second vocabulary,
	// and an empty value is not silently the default — it is refused where it
	// is read, so the caller decides what unset means.
	for _, bad := range []string{"", "   ", "aggregate", "primary", "server aggregate", "client_only"} {
		if got, err := ParseRole(bad); err == nil {
			t.Fatalf("ParseRole(%q) = %q; want an error", bad, got)
		}
	}
}

func TestParseRoleErrorNamesTheAlternatives(t *testing.T) {
	// A validator that says only "unknown role" leaves the operator guessing at
	// a closed set — the same contract tasks.Task.Validate has.
	_, err := ParseRole("primary")
	if err == nil {
		t.Fatal("ParseRole(\"primary\") did not fail")
	}
	for _, want := range []string{"primary", "client-only", "server", "server+aggregate"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("unknown-role error %q does not mention %q", err, want)
		}
	}
}
