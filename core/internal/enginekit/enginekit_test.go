package enginekit

import "testing"

// The lifetime ceiling is the half that went missing when this limiter was
// copied by hand, so it is the half with a test. The window is exercised
// heavily by rules and scenario; what nothing checked was that both halves
// travel together.
func TestLimiterEnforcesBothHalves(t *testing.T) {
	// A generous window and a tight ceiling: only the ceiling can be what stops
	// it, which is the case a per-minute limit alone cannot cover.
	l := NewLimiter(1000, 30, 3)
	for i := range 3 {
		if ok, reason := l.Allow(); !ok {
			t.Fatalf("action %d refused: %s", i+1, reason)
		}
	}
	ok, reason := l.Allow()
	if ok {
		t.Fatal("a fourth action was allowed past a ceiling of three")
	}
	if reason != "total action ceiling reached" {
		t.Errorf("reason = %q, want the ceiling", reason)
	}

	actions, refused, inLastMinute := l.Counts()
	if actions != 3 || refused != 1 || inLastMinute != 3 {
		t.Errorf("Counts() = %d actions, %d refused, %d in the last minute; want 3, 1, 3",
			actions, refused, inLastMinute)
	}

	// The other half, on its own.
	l = NewLimiter(2, 30, 0)
	l.Allow()
	l.Allow()
	if ok, reason := l.Allow(); ok || reason != "per-minute rate limit reached" {
		t.Errorf("third action: ok=%v reason=%q, want refused by the window", ok, reason)
	}
}

// Zero means "use the fallback" and negative means "off", which is the
// convention every NEXUSCORE_*_PER_MINUTE setting is documented with. Getting
// it backwards would silently unlimit an engine.
func TestLimiterFallbackConvention(t *testing.T) {
	if perMin, _ := NewLimiter(0, 30, 0).Limits(); perMin != 30 {
		t.Errorf("zero gave %d, want the fallback 30", perMin)
	}
	if perMin, _ := NewLimiter(-1, 30, 0).Limits(); perMin != 0 {
		t.Errorf("negative gave %d, want 0 (unlimited)", perMin)
	}
	if perMin, _ := NewLimiter(5, 30, 0).Limits(); perMin != 5 {
		t.Errorf("explicit gave %d, want 5", perMin)
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"a", "discord", "note-taker", "a1-2"} {
		if !ValidName(ok) {
			t.Errorf("%q was refused", ok)
		}
	}
	// The two that matter: a dot adds a topic segment, a "*" makes the topic a
	// pattern. Both silently change what a name means.
	for _, bad := range []string{"", "a.b", "a*", "A", "1a", "-a", "a b"} {
		if ValidName(bad) {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestNewEventIDIsDistinctAndHex(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := NewEventID()
		if len(id) != 32 {
			t.Fatalf("id %q is %d chars, want 32", id, len(id))
		}
		if seen[id] {
			t.Fatalf("id %q came back twice", id)
		}
		seen[id] = true
	}
}
