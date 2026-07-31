package cluster

import (
	"reflect"
	"testing"
	"time"
)

func TestNewHoldsRoleAndPeers(t *testing.T) {
	m, err := New(Config{Role: RoleServerAggregate, Peers: []string{"10.0.0.2:8080", "10.0.0.3:8080"}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if m.Role() != RoleServerAggregate {
		t.Fatalf("Role() = %q; want %q", m.Role(), RoleServerAggregate)
	}

	want := []Node{
		{ID: "10.0.0.2:8080", Addr: "10.0.0.2:8080"},
		{ID: "10.0.0.3:8080", Addr: "10.0.0.3:8080"},
	}
	if got := m.Peers(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Peers() = %+v; want %+v", got, want)
	}
	if got, want := m.PeerAddrs(), []string{"10.0.0.2:8080", "10.0.0.3:8080"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("PeerAddrs() = %v; want %v", got, want)
	}

	// A configured peer's role and last-seen are unknown, not defaulted:
	// nothing has asked the peer anything, and there is nothing in this part
	// that could.
	for _, p := range m.Peers() {
		if p.Role != "" {
			t.Fatalf("peer %q has role %q; a statically configured peer's role is not known", p.Addr, p.Role)
		}
		if p.Seen() || !p.LastSeen.IsZero() {
			t.Fatalf("peer %q reports last-seen %v; nothing contacts a peer in this part", p.Addr, p.LastSeen)
		}
	}
}

func TestNewSingleNodeHasNoPeers(t *testing.T) {
	m, err := New(Config{Role: DefaultRole})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(m.Peers()) != 0 {
		t.Fatalf("Peers() = %+v; a single-node Core has none", m.Peers())
	}
	if len(m.PeerAddrs()) != 0 {
		t.Fatalf("PeerAddrs() = %v; a single-node Core has none", m.PeerAddrs())
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no role":         {},
		"unknown role":    {Role: "primary"},
		"empty peer":      {Role: RoleServer, Peers: []string{"10.0.0.2:8080", "  "}},
		"duplicate peer":  {Role: RoleServer, Peers: []string{"10.0.0.2:8080", "10.0.0.2:8080"}},
		"role not parsed": {Role: "SERVER"}, // ParseRole normalises case; New takes a Role, not a string
	} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("New accepted %s: %+v", name, cfg)
		}
	}
}

func TestPeersIsACopy(t *testing.T) {
	m, err := New(Config{Role: RoleServer, Peers: []string{"a:1", "b:2"}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// An admin surface that sorts or annotates the list must not reorder the
	// Manager's own out from under everything else reading it.
	got := m.Peers()
	got[0] = Node{ID: "tampered", Addr: "tampered", Role: RoleServerAggregate, LastSeen: time.Now()}

	again := m.Peers()
	if again[0].Addr != "a:1" || again[0].Role != "" || !again[0].LastSeen.IsZero() {
		t.Fatalf("mutating the returned slice changed the Manager: %+v", again[0])
	}

	addrs := m.PeerAddrs()
	addrs[0] = "tampered"
	if m.PeerAddrs()[0] != "a:1" {
		t.Fatalf("mutating the returned addresses changed the Manager: %v", m.PeerAddrs())
	}
}

func TestParsePeers(t *testing.T) {
	for raw, want := range map[string][]string{
		"":                       nil,
		"   ":                    nil,
		"10.0.0.2:8080":          {"10.0.0.2:8080"},
		" a:1 , b:2 ":            {"a:1", "b:2"},
		"a:1,,b:2,":              {"a:1", "b:2"},
		"core.local:8080,b:8080": {"core.local:8080", "b:8080"},
	} {
		got, err := ParsePeers(raw)
		if err != nil {
			t.Fatalf("ParsePeers(%q): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ParsePeers(%q) = %v; want %v", raw, got, want)
		}
	}

	// Deduplicating would hide the typo; keeping both would have Part M open
	// two connections to one node and count it twice. Refuse instead.
	if got, err := ParsePeers("a:1, b:2, a:1"); err == nil {
		t.Fatalf("ParsePeers accepted a repeated address: %v", got)
	}
}
