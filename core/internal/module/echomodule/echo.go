// Package echomodule proves the Manager/EventBus/Store wiring works end
// to end — subscribe in, publish and persist out — with no external
// dependency and no real integration. It is not a template to copy for
// real modules once gRPC modules exist (see proto/module.proto and the
// docs/ARCHITECTURE.md §4 and §11); it predates that design and
// stays in-process on purpose, as the cheapest possible proof the core
// loop works.
package echomodule

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/store"
)

// Module subscribes to every event on the bus and republishes a short
// summary of each one under "echo.<original-topic>", persisting that
// summary the same way the HTTP webhook handler persists its own events.
// Hitting the webhook endpoint and then checking either GET
// /api/v1/events (history) or GET /api/v1/events/stream (live) is enough
// to see the whole loop — HTTP handler -> Publish + SaveEvent -> this
// module's Subscribe -> this module's own Publish + SaveEvent -> API
// handlers — fire in a single pass. This exercises both halves of Deps
// (Bus and Store), which is the actual point of this module: proving a
// real module can both react to events and record its own.
type Module struct {
	bus    *eventbus.Bus
	st     store.Store
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns an unstarted echo Module, ready to hand to Manager.Register.
func New() *Module {
	return &Module{}
}

func (m *Module) Name() string { return "echo" }

func (m *Module) Start(ctx context.Context, deps module.Deps) error {
	m.bus = deps.Bus
	m.st = deps.Store
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.done = make(chan struct{})

	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	sub := m.bus.Subscribe("*")

	go func() {
		defer close(m.done)
		defer m.bus.Unsubscribe(sub)
		for {
			select {
			case <-runCtx.Done():
				return
			case evt, ok := <-sub.C():
				if !ok {
					return
				}
				if evt.Source == "echo" {
					continue // don't echo our own output back to ourselves
				}
				m.handle(runCtx, evt, logger)
			}
		}
	}()

	return nil
}

func (m *Module) handle(ctx context.Context, evt eventbus.Event, logger *slog.Logger) {
	summary := struct {
		OriginalTopic string          `json:"original_topic"`
		OriginalID    string          `json:"original_id"`
		Payload       json.RawMessage `json:"payload,omitempty"`
	}{
		OriginalTopic: evt.Topic,
		OriginalID:    evt.ID,
	}
	if json.Valid(evt.Payload) {
		summary.Payload = evt.Payload
	}

	payload, err := json.Marshal(summary)
	if err != nil {
		logger.Error("echomodule: failed to marshal echo payload", "error", err)
		return
	}

	echoEvt := eventbus.Event{
		ID:        evt.ID + "-echo",
		Topic:     "echo." + evt.Topic,
		Source:    "echo",
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}

	if m.st != nil {
		if err := m.st.SaveEvent(ctx, echoEvt); err != nil {
			logger.Error("echomodule: failed to save echo event", "error", err)
			// Not fatal — still publish so live SSE subscribers see it
			// even if persistence failed.
		}
	}
	m.bus.Publish(ctx, echoEvt)
}

func (m *Module) Stop(ctx context.Context) error {
	if m.done == nil {
		// Never started, so there is no loop to wait for. Receiving from a nil
		// channel blocks forever, so without this a Stop that precedes Start
		// waits out the caller's context. Unreachable through Manager, which
		// guards on `started` — a latent edge, and one line.
		return nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	select {
	case <-m.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}
