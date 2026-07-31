package memstore

import (
	"context"
	"errors"
	"testing"

	"nexuscore/core/internal/scheduler"
)

func daily(name, expr string) scheduler.Schedule {
	return scheduler.Schedule{Name: name, Cron: expr, Enabled: true}
}

func TestSchedulesCRUD(t *testing.T) {
	ctx := context.Background()
	s := New()

	if got, err := s.ListSchedules(ctx); err != nil || len(got) != 0 {
		t.Fatalf("ListSchedules on an empty store = %v, %v; want empty", got, err)
	}

	first, err := s.CreateSchedule(ctx, daily("morning-summary", "0 7 * * *"))
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if first.ID == "" || first.CreatedAt.IsZero() || first.UpdatedAt.IsZero() {
		t.Fatalf("CreateSchedule did not assign id/timestamps: %+v", first)
	}
	if got, want := first.Topic(), "scheduler.morning-summary.fired"; got != want {
		t.Fatalf("Topic() = %q; want %q", got, want)
	}

	second, err := s.CreateSchedule(ctx, daily("hourly-poll", "@hourly"))
	if err != nil {
		t.Fatalf("CreateSchedule 2: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("two schedules got the same id %q", first.ID)
	}

	got, err := s.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("ListSchedules: %v", err)
	}
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatalf("ListSchedules = %+v; want both schedules, oldest first", got)
	}

	// Update keeps CreatedAt and moves UpdatedAt.
	first.Enabled = false
	first.Cron = "30 6 * * *"
	updated, err := s.UpdateSchedule(ctx, first)
	if err != nil {
		t.Fatalf("UpdateSchedule: %v", err)
	}
	if updated.Enabled || updated.Cron != "30 6 * * *" {
		t.Fatalf("UpdateSchedule did not apply the change: %+v", updated)
	}
	if !updated.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("UpdateSchedule changed CreatedAt: %v -> %v", first.CreatedAt, updated.CreatedAt)
	}
	if updated.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatalf("UpdateSchedule did not move UpdatedAt forward")
	}

	// A disabled schedule is still listed — an admin surface has to see it to
	// switch it back on.
	if got, _ := s.ListSchedules(ctx); len(got) != 2 {
		t.Fatalf("a disabled schedule disappeared from ListSchedules: %+v", got)
	}

	// Update of something that isn't there is ErrNotFound, not a silent insert.
	missing := daily("nowhere", "@daily")
	missing.ID = "schedule-does-not-exist"
	if _, err := s.UpdateSchedule(ctx, missing); !errors.Is(err, scheduler.ErrNotFound) {
		t.Fatalf("UpdateSchedule on a missing schedule = %v; want scheduler.ErrNotFound", err)
	}

	if err := s.DeleteSchedule(ctx, first.ID); err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if err := s.DeleteSchedule(ctx, first.ID); err != nil {
		t.Fatalf("DeleteSchedule is meant to be idempotent, got %v", err)
	}
	got, _ = s.ListSchedules(ctx)
	if len(got) != 1 || got[0].ID != second.ID {
		t.Fatalf("after delete ListSchedules = %+v; want only the second schedule", got)
	}
}

// TestSchedulesValidateOnWrite covers the store refusing a schedule that could
// never fire, rather than accepting it and logging it on every reload forever.
func TestSchedulesValidateOnWrite(t *testing.T) {
	ctx := context.Background()
	s := New()

	if _, err := s.CreateSchedule(ctx, daily("", "@daily")); err == nil {
		t.Fatal("CreateSchedule accepted a schedule with no name")
	}
	if _, err := s.CreateSchedule(ctx, daily("nightly", "")); err == nil {
		t.Fatal("CreateSchedule accepted a schedule with no cron expression")
	}
	if _, err := s.CreateSchedule(ctx, daily("nightly", "not a cron expression")); err == nil {
		t.Fatal("CreateSchedule accepted an unparseable cron expression")
	}
	// The name becomes a topic, so one that would redraw the namespace is
	// refused at the point it is written.
	if _, err := s.CreateSchedule(ctx, daily("nightly.summary", "@daily")); err == nil {
		t.Fatal("CreateSchedule accepted a name with a dot in it")
	}

	valid, err := s.CreateSchedule(ctx, daily("nightly", "@daily"))
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	valid.Cron = "61 * * * *"
	if _, err := s.UpdateSchedule(ctx, valid); err == nil {
		t.Fatal("UpdateSchedule accepted an out-of-range cron field")
	}
}

// TestSchedulesRulesAndEventsCoexist is the point of putting a third interface
// on one type: the schedule methods must not disturb the event, record or rule
// ones.
func TestSchedulesRulesAndEventsCoexist(t *testing.T) {
	ctx := context.Background()
	s := New()

	if _, err := s.CreateSchedule(ctx, daily("nightly", "@daily")); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if _, err := s.CreateRule(ctx, publishRule("scheduler.nightly.fired", "module.ai.completion_request")); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	if scs, err := s.ListSchedules(ctx); err != nil || len(scs) != 1 {
		t.Fatalf("ListSchedules = %v, %v; want the one schedule", scs, err)
	}
	if rs, err := s.ListRules(ctx); err != nil || len(rs) != 1 {
		t.Fatalf("ListRules = %v, %v; want the one rule", rs, err)
	}
}
