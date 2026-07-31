package pgstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/scheduler"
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

// TestPgstoreRulesRoundTrip exercises rules.Store against a real PostgreSQL.
// Skipped without NEXUSCORE_DATABASE_URL, like the test above; the database it
// points at also needs deploy/migrations/0003_rules.sql applied.
func TestPgstoreRulesRoundTrip(t *testing.T) {
	dsn := os.Getenv("NEXUSCORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEXUSCORE_DATABASE_URL not set — skipping pgstore rules integration test")
	}

	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	tag := fmt.Sprintf("pgrules-%d", time.Now().UnixNano())
	created, err := s.CreateRule(ctx, rules.Rule{
		Name:    tag,
		Topic:   "webhook." + tag,
		Field:   "action",
		Equals:  "opened",
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: "module.ai.completion_request"},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	defer s.DeleteRule(ctx, created.ID) //nolint:errcheck // best-effort cleanup

	if created.ID == "" || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("expected DB-assigned id/timestamps, got %+v", created)
	}

	// Every field survives the round trip — the condition and the action are
	// the two the engine reads on every event, so a column mapped to the
	// wrong field would be a rule that silently does something else.
	found := findRule(t, s, created.ID)
	if found.Name != tag || found.Topic != "webhook."+tag || found.Field != "action" || found.Equals != "opened" {
		t.Fatalf("condition did not round-trip: %+v", found)
	}
	if found.Action.Kind != rules.ActionPublish || found.Action.Topic != "module.ai.completion_request" {
		t.Fatalf("action did not round-trip: %+v", found.Action)
	}
	if !found.Enabled {
		t.Fatalf("enabled did not round-trip: %+v", found)
	}

	// Update: the change lands, CreatedAt is kept, UpdatedAt moves.
	found.Enabled = false
	found.Equals = "closed"
	updated, err := s.UpdateRule(ctx, found)
	if err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	if updated.Enabled || updated.Equals != "closed" {
		t.Fatalf("UpdateRule did not apply the change: %+v", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("UpdateRule changed CreatedAt: %v -> %v", created.CreatedAt, updated.CreatedAt)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Fatalf("UpdateRule did not move UpdatedAt forward: %v", updated.UpdatedAt)
	}

	// A disabled rule is still listed.
	if r := findRule(t, s, created.ID); r.Enabled {
		t.Fatalf("disabled rule came back enabled")
	}

	missing := found
	missing.ID = "00000000-0000-0000-0000-000000000000"
	if _, err := s.UpdateRule(ctx, missing); !errors.Is(err, rules.ErrNotFound) {
		t.Fatalf("UpdateRule on a missing rule = %v; want rules.ErrNotFound", err)
	}

	if err := s.DeleteRule(ctx, created.ID); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}
	if err := s.DeleteRule(ctx, created.ID); err != nil {
		t.Fatalf("DeleteRule is meant to be idempotent, got %v", err)
	}
	all, err := s.ListRules(ctx)
	if err != nil {
		t.Fatalf("ListRules: %v", err)
	}
	for _, r := range all {
		if r.ID == created.ID {
			t.Fatalf("rule %s survived delete", created.ID)
		}
	}
}

// TestPgstoreSchedulesRoundTrip exercises scheduler.Store against a real
// PostgreSQL. Skipped without NEXUSCORE_DATABASE_URL, like the two tests above;
// the database it points at also needs deploy/migrations/0004_schedules.sql
// applied.
func TestPgstoreSchedulesRoundTrip(t *testing.T) {
	dsn := os.Getenv("NEXUSCORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEXUSCORE_DATABASE_URL not set — skipping pgstore schedules integration test")
	}

	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// The schedules table has a UNIQUE name, so the per-run tag has to be a
	// legal schedule name too: lowercase letters, digits and hyphens.
	tag := fmt.Sprintf("pgsched-%d", time.Now().UnixNano())
	created, err := s.CreateSchedule(ctx, scheduler.Schedule{
		Name:    tag,
		Cron:    "0 7 * * *",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	defer s.DeleteSchedule(ctx, created.ID) //nolint:errcheck // best-effort cleanup

	if created.ID == "" || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("expected DB-assigned id/timestamps, got %+v", created)
	}

	// Every field survives the round trip. The name matters twice over here —
	// it is the identity *and* the event topic, so a column mapped to the wrong
	// field would be a schedule firing on a topic nothing is listening to.
	found := findSchedule(t, s, created.ID)
	if found.Name != tag || found.Cron != "0 7 * * *" || !found.Enabled {
		t.Fatalf("schedule did not round-trip: %+v", found)
	}
	if found.Topic() != "scheduler."+tag+".fired" {
		t.Fatalf("topic did not survive the round trip: %q", found.Topic())
	}

	// Update: the change lands, CreatedAt is kept, UpdatedAt moves.
	found.Enabled = false
	found.Cron = "@daily"
	updated, err := s.UpdateSchedule(ctx, found)
	if err != nil {
		t.Fatalf("UpdateSchedule: %v", err)
	}
	if updated.Enabled || updated.Cron != "@daily" {
		t.Fatalf("UpdateSchedule did not apply the change: %+v", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("UpdateSchedule changed CreatedAt: %v -> %v", created.CreatedAt, updated.CreatedAt)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Fatalf("UpdateSchedule did not move UpdatedAt forward: %v", updated.UpdatedAt)
	}

	// A disabled schedule is still listed.
	if sc := findSchedule(t, s, created.ID); sc.Enabled {
		t.Fatal("disabled schedule came back enabled")
	}

	// The name is UNIQUE, because it is the topic: two schedules sharing one
	// would be two triggers nothing downstream could tell apart.
	if _, err := s.CreateSchedule(ctx, scheduler.Schedule{Name: tag, Cron: "@daily", Enabled: true}); err == nil {
		t.Fatal("CreateSchedule accepted a duplicate name")
	}

	missing := found
	missing.ID = "00000000-0000-0000-0000-000000000000"
	if _, err := s.UpdateSchedule(ctx, missing); !errors.Is(err, scheduler.ErrNotFound) {
		t.Fatalf("UpdateSchedule on a missing schedule = %v; want scheduler.ErrNotFound", err)
	}

	if err := s.DeleteSchedule(ctx, created.ID); err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if err := s.DeleteSchedule(ctx, created.ID); err != nil {
		t.Fatalf("DeleteSchedule is meant to be idempotent, got %v", err)
	}
	all, err := s.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("ListSchedules: %v", err)
	}
	for _, sc := range all {
		if sc.ID == created.ID {
			t.Fatalf("schedule %s survived delete", created.ID)
		}
	}
}

func findSchedule(t *testing.T, s *Store, id string) scheduler.Schedule {
	t.Helper()
	all, err := s.ListSchedules(context.Background())
	if err != nil {
		t.Fatalf("ListSchedules: %v", err)
	}
	for _, sc := range all {
		if sc.ID == id {
			return sc
		}
	}
	t.Fatalf("schedule %s not in ListSchedules", id)
	return scheduler.Schedule{}
}

func findRule(t *testing.T, s *Store, id string) rules.Rule {
	t.Helper()
	all, err := s.ListRules(context.Background())
	if err != nil {
		t.Fatalf("ListRules: %v", err)
	}
	for _, r := range all {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("rule %s not in ListRules", id)
	return rules.Rule{}
}

func containsEvent(evts []eventbus.Event, id string) bool {
	for _, e := range evts {
		if e.ID == id {
			return true
		}
	}
	return false
}
