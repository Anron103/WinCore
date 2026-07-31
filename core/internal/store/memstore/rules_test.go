package memstore

import (
	"context"
	"errors"
	"testing"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
	"nexuscore/core/internal/store"
)

func publishRule(topic, to string) rules.Rule {
	return rules.Rule{
		Topic:   topic,
		Action:  rules.Action{Kind: rules.ActionPublish, Topic: to},
		Enabled: true,
	}
}

func TestRulesCRUD(t *testing.T) {
	ctx := context.Background()
	s := New()

	if got, err := s.ListRules(ctx); err != nil || len(got) != 0 {
		t.Fatalf("ListRules on an empty store = %v, %v; want empty", got, err)
	}

	first, err := s.CreateRule(ctx, publishRule("webhook.github", "module.ai.completion_request"))
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	if first.ID == "" || first.CreatedAt.IsZero() || first.UpdatedAt.IsZero() {
		t.Fatalf("CreateRule did not assign id/timestamps: %+v", first)
	}

	second, err := s.CreateRule(ctx, publishRule("webhook.stripe", "module.obsidian.write_request"))
	if err != nil {
		t.Fatalf("CreateRule 2: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("two rules got the same id %q", first.ID)
	}

	got, err := s.ListRules(ctx)
	if err != nil {
		t.Fatalf("ListRules: %v", err)
	}
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatalf("ListRules = %+v; want both rules, oldest first", got)
	}

	// Update keeps CreatedAt and moves UpdatedAt.
	first.Enabled = false
	first.Name = "paused"
	updated, err := s.UpdateRule(ctx, first)
	if err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	if updated.Enabled || updated.Name != "paused" {
		t.Fatalf("UpdateRule did not apply the change: %+v", updated)
	}
	if !updated.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("UpdateRule changed CreatedAt: %v -> %v", first.CreatedAt, updated.CreatedAt)
	}
	if updated.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatalf("UpdateRule did not move UpdatedAt forward")
	}

	// A disabled rule is still listed — an admin surface has to see it to
	// switch it back on.
	if got, _ := s.ListRules(ctx); len(got) != 2 {
		t.Fatalf("a disabled rule disappeared from ListRules: %+v", got)
	}

	// Update of something that isn't there is ErrNotFound, not a silent
	// insert.
	missing := publishRule("in", "out")
	missing.ID = "rule-does-not-exist"
	if _, err := s.UpdateRule(ctx, missing); !errors.Is(err, rules.ErrNotFound) {
		t.Fatalf("UpdateRule on a missing rule = %v; want rules.ErrNotFound", err)
	}

	if err := s.DeleteRule(ctx, first.ID); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}
	if err := s.DeleteRule(ctx, first.ID); err != nil {
		t.Fatalf("DeleteRule is meant to be idempotent, got %v", err)
	}
	got, _ = s.ListRules(ctx)
	if len(got) != 1 || got[0].ID != second.ID {
		t.Fatalf("after delete ListRules = %+v; want only the second rule", got)
	}
}

// TestRulesValidateOnWrite covers the store refusing a rule that could never
// fire, rather than accepting it and evaluating it forever.
func TestRulesValidateOnWrite(t *testing.T) {
	ctx := context.Background()
	s := New()

	if _, err := s.CreateRule(ctx, rules.Rule{Action: rules.Action{Kind: rules.ActionPublish, Topic: "x"}}); err == nil {
		t.Fatal("CreateRule accepted a rule with no topic pattern")
	}
	if _, err := s.CreateRule(ctx, rules.Rule{Topic: "*"}); err == nil {
		t.Fatal("CreateRule accepted a rule with no action")
	}

	valid, err := s.CreateRule(ctx, publishRule("in", "out"))
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	valid.Action.Topic = ""
	if _, err := s.UpdateRule(ctx, valid); err == nil {
		t.Fatal("UpdateRule accepted an action with nowhere to publish")
	}
}

// TestRulesAndEventsCoexist is the point of putting both interfaces on one
// type: the rule methods must not disturb the event and record ones.
func TestRulesAndEventsCoexist(t *testing.T) {
	ctx := context.Background()
	s := New()

	if _, err := s.CreateRule(ctx, publishRule("in", "out")); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	if _, err := s.SaveRecord(ctx, store.Record{ModuleID: "mod", RecordType: "note"}); err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}
	if err := s.SaveEvent(ctx, eventbus.Event{ID: "e1", Topic: "in"}); err != nil {
		t.Fatalf("SaveEvent: %v", err)
	}

	if evts, err := s.ListEvents(ctx, 0); err != nil || len(evts) != 1 {
		t.Fatalf("ListEvents = %v, %v; want the one event", evts, err)
	}
	recs, err := s.ListRecords(ctx, "mod", "", 0)
	if err != nil || len(recs) != 1 {
		t.Fatalf("ListRecords = %v, %v; want the one record", recs, err)
	}
	rs, err := s.ListRules(ctx)
	if err != nil || len(rs) != 1 {
		t.Fatalf("ListRules = %v, %v; want the one rule", rs, err)
	}
}
