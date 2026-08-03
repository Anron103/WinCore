package memstore

import (
	"context"
	"fmt"
	"sort"
	"time"

	"nexuscore/core/internal/rules"
)

var _ rules.Store = (*Store)(nil) // compile-time check: Store satisfies the rule engine's own store

// Rules live in the same Store as events and records, and are lost on restart
// with everything else — which for rules is a sharper trade-off than it is for
// events, because a rule is configuration rather than history. That is the
// memstore bargain, not a rules-specific one: an operator who wants rules to
// survive a restart wants pgstore, which is exactly what
// NEXUSCORE_DATABASE_URL selects.

// CreateRule validates r, assigns an id and timestamps, and stores it.
func (s *Store) CreateRule(_ context.Context, r rules.Rule) (rules.Rule, error) {
	if err := r.Validate(); err != nil {
		return rules.Rule{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.ruleSeq++
	if r.ID == "" {
		r.ID = fmt.Sprintf("rule-%d", s.ruleSeq)
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	s.rules = append(s.rules, r)
	return r, nil
}

// ListRules returns every rule, oldest first.
func (s *Store) ListRules(_ context.Context) ([]rules.Rule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]rules.Rule, len(s.rules))
	copy(out, s.rules)
	// created_at ASC, id ASC — see ListTasks in tasks.go.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdateRule replaces the rule with r.ID, keeping its original CreatedAt.
func (s *Store) UpdateRule(_ context.Context, r rules.Rule) (rules.Rule, error) {
	if err := r.Validate(); err != nil {
		return rules.Rule{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.rules {
		if existing.ID != r.ID {
			continue
		}
		r.CreatedAt = existing.CreatedAt
		r.UpdatedAt = time.Now().UTC()
		s.rules[i] = r
		return r, nil
	}
	return rules.Rule{}, fmt.Errorf("%w: %s", rules.ErrNotFound, r.ID)
}

// DeleteRule removes the rule with this id. Deleting one that isn't there is
// not an error.
func (s *Store) DeleteRule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, existing := range s.rules {
		if existing.ID == id {
			s.rules = append(s.rules[:i], s.rules[i+1:]...)
			return nil
		}
	}
	return nil
}
