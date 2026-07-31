package rules

import (
	"context"
	"errors"
)

// ErrNotFound is returned by UpdateRule when the rule being updated is not in
// the store. Every backend normalizes its own "no such row" to this one, so
// callers use errors.Is(err, rules.ErrNotFound) regardless of which is
// active — the same contract secrets.ErrNotFound has.
var ErrNotFound = errors.New("rules: rule not found")

// Store is this package's own persistence, one small interface for one
// concern — the same shape as store.Store and secrets.Store, and
// deliberately *not* an extension of store.Store.
//
// The reason is the one already recorded against store.Store: it carries
// events and module records, so a backend that wants either must implement
// both, and pgstore's compile-time assertion breaks the build until it does.
// Widening it a third time would make that worse. A separate interface means
// a backend can implement rule persistence without touching the event path,
// and a caller that only needs rules (the Engine) can say so in its
// signature. memstore.Store and pgstore.Store each satisfy both interfaces,
// which is why the methods are named *Rule(s) rather than the bare
// Create/List/Update/Delete this package would otherwise use — on those types
// a bare List would sit next to ListEvents and ListRecords and read as a
// riddle.
type Store interface {
	// CreateRule validates and persists r, assigning ID, CreatedAt and
	// UpdatedAt, and returns the stored rule.
	CreateRule(ctx context.Context, r Rule) (Rule, error)

	// ListRules returns every rule, enabled or not, oldest first. The engine
	// filters on Enabled itself; an admin surface needs to see disabled rules
	// in order to re-enable them.
	ListRules(ctx context.Context) ([]Rule, error)

	// UpdateRule replaces the stored rule with r.ID, setting UpdatedAt, and
	// returns the stored rule. It returns ErrNotFound if no such rule exists.
	UpdateRule(ctx context.Context, r Rule) (Rule, error)

	// DeleteRule removes the rule with this id. Deleting a rule that does not
	// exist is not an error, matching secrets.Store.Delete — a caller that
	// wanted it gone gets what it wanted either way.
	DeleteRule(ctx context.Context, id string) error
}
