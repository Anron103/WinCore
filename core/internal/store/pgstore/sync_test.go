package pgstore

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nexuscore/core/internal/cluster"
	"nexuscore/core/internal/store"
	coresync "nexuscore/core/internal/sync"
)

// TestPgstoreSyncApplier exercises the single-database half of the Sync
// Manager's Applier against a real PostgreSQL: the readiness check, creating
// and dropping this node's own publications, and reading back a subscription
// that is not there.
//
// The two-node half — a row written on node A arriving on node B, or not —
// cannot be tested from here, because it needs a second database and a second
// Core. That is core/cmd/synccheck's job, for the same reason the module
// contracts are proved by a harness that spawns a real module rather than by a
// unit test: some claims are only true across a process boundary.
//
// Skipped without NEXUSCORE_DATABASE_URL, like every other test in this
// package; the database it points at also needs
// deploy/migrations/0006_module_records_sync.sql applied and wal_level =
// logical.
func TestPgstoreSyncApplier(t *testing.T) {
	dsn := os.Getenv("NEXUSCORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEXUSCORE_DATABASE_URL not set — skipping pgstore sync integration test")
	}

	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	if err := s.LogicalReplicationReady(ctx); err != nil {
		t.Skipf("this server cannot do logical replication, so there is nothing to test here: %v", err)
	}

	// Publications are global to the database and this test creates real ones,
	// so it puts them back however it exits. A leftover publication would make
	// the next run's "created" list wrong, which is the assertion that matters.
	existingBefore := publicationSet(t, s)
	defer func() {
		var keep []coresync.Publication
		for name := range existingBefore {
			keep = append(keep, coresync.Publication{Name: name, Where: "sync_scope = 'global'"})
		}
		if _, _, err := s.EnsurePublications(context.Background(), keep); err != nil {
			t.Errorf("restoring publications: %v", err)
		}
	}()

	mgr, err := coresync.New(coresync.Config{
		Role:    cluster.RoleServer,
		Modules: []string{"discord", "obsidian"},
	})
	if err != nil {
		t.Fatalf("sync.New: %v", err)
	}

	created, _, err := s.EnsurePublications(ctx, mgr.Publications())
	if err != nil {
		t.Fatalf("EnsurePublications: %v", err)
	}
	after := publicationSet(t, s)
	for _, p := range mgr.Publications() {
		if !after[p.Name] {
			t.Fatalf("publication %q was not created", p.Name)
		}
	}
	if len(created) == 0 && len(existingBefore) == 0 {
		t.Fatal("EnsurePublications reported creating nothing on a database that had none")
	}

	// Re-running must create nothing: a Core restarting is not a schema
	// change, and a publication dropped and re-made is a moment in which a
	// subscriber's stream is broken.
	created, dropped, err := s.EnsurePublications(ctx, mgr.Publications())
	if err != nil {
		t.Fatalf("EnsurePublications (again): %v", err)
	}
	if len(created) != 0 || len(dropped) != 0 {
		t.Fatalf("re-running EnsurePublications created %v and dropped %v; it should do nothing", created, dropped)
	}

	// Removing a module from NEXUSCORE_MODULES has to remove its publication,
	// or this node goes on offering a module it no longer runs and a
	// subscriber's rows stop arriving with nothing saying why.
	fewer, err := coresync.New(coresync.Config{Role: cluster.RoleServer, Modules: []string{"discord"}})
	if err != nil {
		t.Fatalf("sync.New: %v", err)
	}
	_, dropped, err = s.EnsurePublications(ctx, fewer.Publications())
	if err != nil {
		t.Fatalf("EnsurePublications (fewer modules): %v", err)
	}
	if strings.Join(dropped, ",") != coresync.ModulePublication("obsidian") {
		t.Fatalf("dropped %v, want just %q", dropped, coresync.ModulePublication("obsidian"))
	}
	if publicationSet(t, s)[coresync.ModulePublication("obsidian")] {
		t.Fatal("the dropped module's publication is still there")
	}

	// A subscription that does not exist reads as absent rather than as an
	// error, which is what makes Apply's idempotency check possible.
	pubs, exists, err := s.SubscriptionPublications(ctx, "nexuscore_from_definitelynot")
	if err != nil {
		t.Fatalf("SubscriptionPublications: %v", err)
	}
	if exists || pubs != nil {
		t.Fatalf("a subscription that was never created reads as existing with %v", pubs)
	}

	// The peer catalog read is the one call that leaves the machine. Pointed
	// at this same database it is still a real round trip through the driver,
	// and it must see what was just created here.
	peerPubs, err := s.PeerPublications(ctx, dsn)
	if err != nil {
		t.Fatalf("PeerPublications: %v", err)
	}
	if !containsName(peerPubs, coresync.PubAll) {
		t.Fatalf("PeerPublications = %v, want it to include %q", peerPubs, coresync.PubAll)
	}
	// An unreachable peer is an error, not an empty list — an empty list would
	// read as "that node offers nothing", which is a different fact.
	if _, err := s.PeerPublications(ctx, "host=127.0.0.1 port=1 dbname=nexuscore connect_timeout=2"); err == nil {
		t.Fatal("PeerPublications returned no error for an unreachable peer")
	}
}

// TestPgstoreRecordSyncColumns checks that a record round-trips its scope and
// its updated_at, and that a record saved without a scope comes back with the
// migration's default rather than with an empty string — the same value
// memstore assigns, so the two backends agree about a row they both hold.
func TestPgstoreRecordSyncColumns(t *testing.T) {
	dsn := os.Getenv("NEXUSCORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEXUSCORE_DATABASE_URL not set — skipping pgstore record scope test")
	}

	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	tag := fmt.Sprintf("pgscope-%d", time.Now().UnixNano())

	unset, err := s.SaveRecord(ctx, store.Record{ModuleID: tag, RecordType: "note", Payload: []byte(`{"n":1}`)})
	if err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}
	if unset.SyncScope != string(coresync.DefaultScope) {
		t.Fatalf("a record saved without a scope came back as %q, want %q", unset.SyncScope, coresync.DefaultScope)
	}
	if unset.UpdatedAt.IsZero() {
		t.Fatal("updated_at was not assigned")
	}

	local, err := s.SaveRecord(ctx, store.Record{
		ModuleID: tag, RecordType: "note", Payload: []byte(`{"n":2}`),
		SyncScope: string(coresync.ScopeLocalOnly),
	})
	if err != nil {
		t.Fatalf("SaveRecord (local-only): %v", err)
	}
	if local.SyncScope != string(coresync.ScopeLocalOnly) {
		t.Fatalf("scope came back as %q", local.SyncScope)
	}

	back, err := s.ListRecords(ctx, tag, "", 0)
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("ListRecords returned %d records, want 2", len(back))
	}
	for _, r := range back {
		if r.SyncScope == "" || r.UpdatedAt.IsZero() {
			t.Fatalf("record %s came back without a scope or an updated_at: %+v", r.ID, r)
		}
		if _, err := coresync.ParseScope(r.SyncScope); err != nil {
			t.Fatalf("record %s carries a scope the Go side cannot read: %v", r.ID, err)
		}
	}

	// The CHECK constraint closes the set in the schema as well, so a
	// hand-written INSERT cannot put a scope in here that no publication
	// carries and nothing can read back.
	if _, err := s.SaveRecord(ctx, store.Record{
		ModuleID: tag, RecordType: "note", SyncScope: "everywhere",
	}); err == nil {
		t.Fatal("the database accepted a sync_scope outside the closed set")
	}
}

func publicationSet(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	names, err := s.ownPublications(context.Background())
	if err != nil {
		t.Fatalf("listing publications: %v", err)
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

func containsName(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}
