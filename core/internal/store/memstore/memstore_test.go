package memstore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store"
)

func TestEventsRoundTripNewestFirst(t *testing.T) {
	s := New()
	ctx := context.Background()
	base := time.Now().UTC()

	for i, topic := range []string{"a", "b", "c"} {
		if err := s.SaveEvent(ctx, eventbus.Event{
			ID: topic, Topic: topic, CreatedAt: base.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("SaveEvent: %v", err)
		}
	}

	got, err := s.ListEvents(ctx, 0)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(got) != 3 || got[0].ID != "c" || got[2].ID != "a" {
		t.Fatalf("want newest-first [c b a], got %v", ids(got))
	}

	limited, _ := s.ListEvents(ctx, 2)
	if len(limited) != 2 || limited[0].ID != "c" {
		t.Fatalf("limit=2 want [c b], got %v", ids(limited))
	}
}

func TestSaveRecordAssignsIDAndTimestamp(t *testing.T) {
	s := New()
	ctx := context.Background()

	got, err := s.SaveRecord(ctx, store.Record{ModuleID: "ping", RecordType: "note", Payload: []byte(`{"x":1}`)})
	if err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}
	if got.ID == "" {
		t.Fatal("expected an assigned ID")
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("expected an assigned CreatedAt")
	}
	if got.ModuleID != "ping" || got.RecordType != "note" {
		t.Fatalf("unexpected record echoed back: %+v", got)
	}

	// A caller-supplied ID/time is preserved.
	when := time.Unix(1000, 0).UTC()
	kept, _ := s.SaveRecord(ctx, store.Record{ID: "fixed", ModuleID: "ping", RecordType: "note", CreatedAt: when})
	if kept.ID != "fixed" || !kept.CreatedAt.Equal(when) {
		t.Fatalf("supplied ID/time not preserved: %+v", kept)
	}
}

func TestListRecordsScopeFilterAndOrder(t *testing.T) {
	s := New()
	ctx := context.Background()
	base := time.Now().UTC()

	// ping/note x2 (t0, t2), ping/config (t1), discord/note (t3)
	must := func(r store.Record) {
		if _, err := s.SaveRecord(ctx, r); err != nil {
			t.Fatalf("SaveRecord: %v", err)
		}
	}
	must(store.Record{ModuleID: "ping", RecordType: "note", CreatedAt: base})
	must(store.Record{ModuleID: "ping", RecordType: "config", CreatedAt: base.Add(1 * time.Second)})
	must(store.Record{ModuleID: "ping", RecordType: "note", CreatedAt: base.Add(2 * time.Second)})
	must(store.Record{ModuleID: "discord", RecordType: "note", CreatedAt: base.Add(3 * time.Second)})

	// Scoped to ping, all types, newest first.
	all, _ := s.ListRecords(ctx, "ping", "", 0)
	if len(all) != 3 {
		t.Fatalf("ping records: want 3, got %d", len(all))
	}
	if !all[0].CreatedAt.After(all[1].CreatedAt) || !all[1].CreatedAt.After(all[2].CreatedAt) {
		t.Fatal("ping records not newest-first")
	}

	// Filtered by record_type.
	notes, _ := s.ListRecords(ctx, "ping", "note", 0)
	if len(notes) != 2 {
		t.Fatalf("ping/note: want 2, got %d", len(notes))
	}

	// A module never sees another module's records.
	discord, _ := s.ListRecords(ctx, "discord", "", 0)
	if len(discord) != 1 || discord[0].ModuleID != "discord" {
		t.Fatalf("discord scope leak: %+v", discord)
	}

	// limit is honored.
	one, _ := s.ListRecords(ctx, "ping", "", 1)
	if len(one) != 1 {
		t.Fatalf("limit=1: want 1, got %d", len(one))
	}
}

func ids(evts []eventbus.Event) []string {
	out := make([]string, len(evts))
	for i, e := range evts {
		out[i] = e.ID
	}
	return out
}

// BUG-14: sort.Slice is documented as not stable, and both listings ordered on
// CreatedAt alone. tasks.go:340 already spells out why that is not enough —
// "time.Now… resolution on Windows is coarse enough that tasks created in one
// call share a timestamp to the last digit" — so a burst of events in one clock
// tick made GET /api/v1/events?limit=N return a different subset on identical
// consecutive calls, and memstore and pgstore disagreed with each other about
// which.
func TestEventListingIsStableWithinOneClockTick(t *testing.T) {
	st := New()
	at := time.Now().UTC()
	for i := range 60 {
		if err := st.SaveEvent(context.Background(), eventbus.Event{
			ID: fmt.Sprintf("evt-%02d", i), Topic: "t", Source: "s", CreatedAt: at,
		}); err != nil {
			t.Fatalf("save: %v", err)
		}
	}

	first, err := st.ListEvents(context.Background(), 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for range 40 {
		again, err := st.ListEvents(context.Background(), 10)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		for i := range first {
			if again[i].ID != first[i].ID {
				t.Fatalf("two identical calls returned different pages: %v then %v",
					ids(first), ids(again))
			}
		}
	}
	// And the order is the one pgstore's ", id DESC" produces, so the two
	// backends answer the same question the same way.
	if first[0].ID != "evt-59" || first[9].ID != "evt-50" {
		t.Errorf("page = %v, want evt-59 down to evt-50", ids(first))
	}
}

// The same for records, which had the same gap.
func TestRecordListingIsStableWithinOneClockTick(t *testing.T) {
	st := New()
	at := time.Now().UTC()
	for i := range 60 {
		st.mu.Lock()
		st.records = append(st.records, store.Record{
			ID: fmt.Sprintf("rec-%02d", i), ModuleID: "m", RecordType: "t", CreatedAt: at,
		})
		st.mu.Unlock()
	}
	first, err := st.ListRecords(context.Background(), "m", "t", 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for range 40 {
		again, _ := st.ListRecords(context.Background(), "m", "t", 10)
		for i := range first {
			if again[i].ID != first[i].ID {
				t.Fatalf("two identical calls returned different pages")
			}
		}
	}
	if first[0].ID != "rec-59" {
		t.Errorf("newest record is %q, want rec-59", first[0].ID)
	}
}
