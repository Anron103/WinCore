// Package store defines the Store interface NexusCore's HTTP API uses to
// persist and read back events. It intentionally has no implementation of
// its own — see the memstore subpackage (in-memory, wired into main.go
// today) and, later, a separate pgstore module (see
// docs/NexusCore_Consolidated_Architecture.md, "About pgstore").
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
// dataset" the consolidated architecture doc §7 calls module_records. Like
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

// Store persists events and module records, and reads them back.
type Store interface {
	// SaveEvent persists evt. Called by the HTTP API right after
	// Publish, so what GET /api/v1/events returns matches what the SSE
	// stream announced, even for a client that connects after the fact.
	SaveEvent(ctx context.Context, evt eventbus.Event) error

	// ListEvents returns up to limit of the most recently saved events,
	// newest first. limit <= 0 means "no limit."
	ListEvents(ctx context.Context, limit int) ([]eventbus.Event, error)

	// SaveRecord persists rec. rec.ID and rec.CreatedAt may be left zero;
	// the Store assigns them and returns the stored record, mirroring how
	// the caller already holds the event it hands SaveEvent.
	SaveRecord(ctx context.Context, rec Record) (Record, error)

	// ListRecords returns up to limit of the most recently saved records
	// for moduleID, newest first. An empty recordType matches every type
	// for that module. limit <= 0 means "no limit."
	ListRecords(ctx context.Context, moduleID, recordType string, limit int) ([]Record, error)
}
