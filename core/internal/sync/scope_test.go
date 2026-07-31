package sync

import (
	"strings"
	"testing"
)

func TestScopeValid(t *testing.T) {
	for _, s := range Scopes {
		if !s.Valid() {
			t.Errorf("Scopes contains %q but Valid() rejects it", s)
		}
	}
	// The zero value is not a scope, for the reason cluster.Role's zero value
	// is not a role.
	if Scope("").Valid() {
		t.Error("the empty Scope reports Valid")
	}
	for _, bad := range []Scope{"local", "private", "node-only", "MODULE-MATCH", "all"} {
		if bad.Valid() {
			t.Errorf("Scope(%q) reports Valid; the three scopes are a closed set", bad)
		}
	}
}

func TestParseScope(t *testing.T) {
	for raw, want := range map[string]Scope{
		"module-match":   ScopeModuleMatch,
		"global":         ScopeGlobal,
		"local-only":     ScopeLocalOnly,
		"  GLOBAL  ":     ScopeGlobal,
		"Local-Only":     ScopeLocalOnly,
		" module-match ": ScopeModuleMatch,
	} {
		got, err := ParseScope(raw)
		if err != nil {
			t.Errorf("ParseScope(%q): %v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("ParseScope(%q) = %q, want %q", raw, got, want)
		}
	}
}

// The empty string is DefaultScope rather than an error — the one place this is
// more forgiving than cluster.ParseRole, because a row written before the
// column existed genuinely has no scope and the migration's DEFAULT already
// says what it is.
func TestParseScopeEmptyIsDefault(t *testing.T) {
	got, err := ParseScope("")
	if err != nil {
		t.Fatalf("ParseScope(\"\"): %v", err)
	}
	if got != DefaultScope {
		t.Fatalf("ParseScope(\"\") = %q, want %q", got, DefaultScope)
	}
	if DefaultScope != ScopeModuleMatch {
		t.Fatalf("DefaultScope = %q; the migration's DEFAULT is 'module-match' and the two must agree", DefaultScope)
	}
}

// A synonym is a second vocabulary for the same thing, which is what the closed
// set exists to prevent. The error has to name the value and list the three.
func TestParseScopeRefusesSynonyms(t *testing.T) {
	for _, bad := range []string{"local", "private", "node-only", "module", "everywhere"} {
		_, err := ParseScope(bad)
		if err == nil {
			t.Errorf("ParseScope(%q) was accepted", bad)
			continue
		}
		for _, want := range []string{bad, "module-match", "global", "local-only"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("ParseScope(%q) error %q does not mention %q", bad, err, want)
			}
		}
	}
}
