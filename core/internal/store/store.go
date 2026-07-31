// Package store defines the Store interface NexusCore's HTTP API uses to
// persist and read back events. It intentionally has no implementation of
// its own — see the memstore subpackage (in-memory, wired into main.go
// today) and, later, a separate pgstore module (see
// docs/ARCHITECTURE.md, "About pgstore").
//
// Store depends on eventbus.Event rather than defining its own duplicate
// type: the two packages already agree on what an event looks like, and a
// second type would just mean a conversion function with no real
// behavioral difference to justify it.
package store

import (
	"context"
	"time"

	"nexuscore/core/internal/eventbus"
)

// Record is one typed, module-scoped row — the application-level "typed
// dataset" the docs/ARCHITECTURE.md §7 calls module_records. Like
// eventbus.Event, Payload is opaque bytes (typically JSON): the store doesn't
// interpret a module's data shape. "Typed" is the (ModuleID, RecordType) pair,
// not a Go type per module — that's what keeps a new module from needing a new
// table (or a new Store method) every time one ships. A module reaches these
// through CoreService.SaveRecord/ListRecords, never the store directly (see
// core/internal/module/grpcmodule).
type Record struct {
	ID         string    `json:"id"`
	ModuleID   string    `json:"module_id"`
	RecordType string    `json:"record_type"`
	Payload    []byte    `json:"payload,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// EventStore is the event half of persistence: the bus's history.
//
// It is stated separately from RecordStore because they are unrelated
// responsibilities that happened to arrive in one interface. A backend that
// only wants to persist events should be able to say so, and a caller that
// only reads events should be able to ask for only that — the rule engine's
// EventSaver is exactly this shape, arrived at independently.
// docs/KNOWN_BUGS.md KB-19.
type EventStore interface {
	// SaveEvent persists evt. Called by the HTTP API right after
	// Publish, so what GET /api/v1/events returns matches what the SSE
	// stream announced, even for a client that connects after the fact.
	SaveEvent(ctx context.Context, evt eventbus.Event) error

	// ListEvents returns up to limit of the most recently saved events,
	// newest first. limit <= 0 means "no limit."
	ListEvents(ctx context.Context, limit int) ([]eventbus.Event, error)
}

// RecordStore is the typed-dataset half: module-scoped rows a module writes
// through CoreService.SaveRecord.
type RecordStore interface {
	// SaveRecord persists rec. rec.ID and rec.CreatedAt may be left zero;
	// the Store assigns them and returns the stored record, mirroring how
	// the caller already holds the event it hands SaveEvent.
	SaveRecord(ctx context.Context, rec Record) (Record, error)

	// ListRecords returns up to limit of the most recently saved records
	// for moduleID, newest first. An empty recordType matches every type
	// for that module. limit <= 0 means "no limit."
	ListRecords(ctx context.Context, moduleID, recordType string, limit int) ([]Record, error)
}

// Store is what Core asks for today: both halves. Composing it from the two
// interfaces above rather than declaring four methods here means the next
// responsibility is a *new interface*, not a fifth method every backend has to
// grow in lockstep — which is what happened when records were added and
// pgstore's compile-time assertion broke the build until it caught up. Rules
// took the new-interface route deliberately (see core/internal/rules.Store).
type Store interface {
	EventStore
	RecordStore
}
