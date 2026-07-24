// Package memstore is an in-memory store.Store implementation.
// Everything it holds is lost on restart — that trade-off is intentional
// and enforced at the config layer (main.go refuses to start with
// NEXUSCORE_DATABASE_URL set, specifically so nobody mistakes this for
// persistence). It exists so the Core is runnable before pgstore is
// wired in.
package memstore

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store"
)

// Store is a goroutine-safe, in-memory implementation of store.Store.
type Store struct {
	mu      sync.RWMutex
	events  []eventbus.Event
	records []store.Record
	seq     uint64
}

// New returns an empty Store.
func New() *Store {
	return &Store{}
}

// SaveEvent appends evt. There is no size cap — this is an in-memory dev
// store, not a production persistence layer; that's exactly what pgstore
// is for.
func (s *Store) SaveEvent(_ context.Context, evt eventbus.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, evt)
	return nil
}

// ListEvents returns up to limit events, newest (by CreatedAt) first.
func (s *Store) ListEvents(_ context.Context, limit int) ([]eventbus.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]eventbus.Event, len(s.events))
	copy(out, s.events)
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SaveRecord assigns an id and timestamp if unset, appends the record, and
// returns it as stored.
func (s *Store) SaveRecord(_ context.Context, rec store.Record) (store.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("rec-%d", s.seq)
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	s.records = append(s.records, rec)
	return rec, nil
}

// ListRecords returns up to limit records for moduleID (optionally filtered by
// recordType), newest (by CreatedAt) first.
func (s *Store) ListRecords(_ context.Context, moduleID, recordType string, limit int) ([]store.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]store.Record, 0, len(s.records))
	for _, r := range s.records {
		if r.ModuleID != moduleID {
			continue
		}
		if recordType != "" && r.RecordType != recordType {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
