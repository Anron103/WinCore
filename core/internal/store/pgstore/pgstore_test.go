package pgstore

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store"
)

// TestPgstoreRoundTrip exercises events and module records against a real
// PostgreSQL. It is skipped unless NEXUSCORE_DATABASE_URL is set, so the
// default `go test ./...` stays dependency-free; point it at a database with
// deploy/migrations/0001_init.sql and 0002_module_records.sql already applied
// to run it (the autotest.sh "postgres" path does exactly this).
func TestPgstoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("NEXUSCORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEXUSCORE_DATABASE_URL not set — skipping pgstore integration test")
	}

	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// Unique-per-run identifiers so repeated runs don't collide.
	tag := fmt.Sprintf("pgtest-%d", time.Now().UnixNano())

	// Events.
	evt := eventbus.Event{ID: tag, Topic: "module." + tag + ".started", Source: tag, Payload: []byte(`{"ok":true}`), CreatedAt: time.Now().UTC()}
	if err := s.SaveEvent(ctx, evt); err != nil {
		t.Fatalf("SaveEvent: %v", err)
	}
	// Idempotent on ID.
	if err := s.SaveEvent(ctx, evt); err != nil {
		t.Fatalf("SaveEvent (repeat): %v", err)
	}
	evts, err := s.ListEvents(ctx, 0)
	if err != nil || !containsEvent(evts, tag) {
		t.Fatalf("ListEvents did not return %s: err=%v", tag, err)
	}

	// Records: DB assigns id + created_at.
	rec, err := s.SaveRecord(ctx, store.Record{ModuleID: tag, RecordType: "note", Payload: []byte(`{"n":1}`)})
	if err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}
	if rec.ID == "" || rec.CreatedAt.IsZero() {
		t.Fatalf("expected DB-assigned id/time, got %+v", rec)
	}
	if _, err := s.SaveRecord(ctx, store.Record{ModuleID: tag, RecordType: "config", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("SaveRecord 2: %v", err)
	}

	all, err := s.ListRecords(ctx, tag, "", 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("ListRecords all: want 2, got %d err=%v", len(all), err)
	}
	notes, err := s.ListRecords(ctx, tag, "note", 0)
	if err != nil || len(notes) != 1 || notes[0].RecordType != "note" {
		t.Fatalf("ListRecords filtered: %+v err=%v", notes, err)
	}
	if other, _ := s.ListRecords(ctx, tag+"-nobody", "", 0); len(other) != 0 {
		t.Fatalf("scope leak: %+v", other)
	}
}

func containsEvent(evts []eventbus.Event, id string) bool {
	for _, e := range evts {
		if e.ID == id {
			return true
		}
	}
	return false
}
