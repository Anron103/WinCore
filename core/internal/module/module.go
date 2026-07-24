// Package module owns every registered Module's lifecycle: registration,
// start, stop, and status reporting for GET /api/v1/modules. It does not
// know what any given module does — that's entirely up to Module
// implementations, starting with echomodule (this package's sibling).
package module

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
)

// Module is the interface every NexusCore module implements — both the
// in-process echomodule this batch ships, and (once the gRPC contract in
// proto/module.proto is wired in — see the consolidated architecture doc
// §4/§11) a thin local proxy standing in for an out-of-process module
// written in Go, C++, or C#.
type Module interface {
	// Name returns the module's unique id, e.g. "echo", "discord". This
	// is the module_id namespacing key used throughout the rest of the
	// system (secrets keys, module_records rows — see the consolidated
	// architecture doc §7 and §9).
	Name() string

	// Start is called once, at Core startup, after every module for this
	// run has been registered. It should return once the module is
	// ready — a long-running module spawns its own goroutines and
	// returns promptly, rather than blocking Start itself.
	Start(ctx context.Context, deps Deps) error

	// Stop is called once, at Core shutdown, and should release
	// everything Start acquired before returning.
	Stop(ctx context.Context) error
}

// Deps is what the Manager hands every module at Start — shared
// infrastructure, rather than each module reaching for package-level
// globals. Extend this struct (not the Module interface) as more
// infrastructure needs to reach modules — e.g. a secrets.Store once
// modules carry real credentials; every existing module keeps compiling
// unchanged when a field is only added, not removed.
type Deps struct {
	Bus     *eventbus.Bus
	Store   store.Store
	Secrets secrets.Store
	Logger  *slog.Logger
}

// Status is a module's lifecycle state.
type Status string

const (
	StatusRegistered Status = "registered"
	StatusRunning    Status = "running"
	StatusStopped    Status = "stopped"
	StatusFailed     Status = "failed"
)

// Info is the read-only snapshot returned by Manager.List, and what GET
// /api/v1/modules serializes.
type Info struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Error  string `json:"error,omitempty"`
}

type entry struct {
	mod    Module
	status Status
	err    error
}

// Manager owns every registered Module's lifecycle.
type Manager struct {
	deps Deps

	mu      sync.RWMutex
	entries map[string]*entry
	order   []string // registration order, so List() output is stable
}

// NewManager creates a Manager that hands deps to every module it starts.
func NewManager(deps Deps) *Manager {
	return &Manager{
		deps:    deps,
		entries: make(map[string]*entry),
	}
}

// Register adds mod to the Manager. It does not start mod — call
// StartAll once every module for this run is registered, so modules that
// publish at startup have subscribers already in place to receive.
func (m *Manager) Register(mod Module) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := mod.Name()
	if name == "" {
		return fmt.Errorf("module: refusing to register a module with an empty Name()")
	}
	if _, exists := m.entries[name]; exists {
		return fmt.Errorf("module: %q is already registered", name)
	}
	m.entries[name] = &entry{mod: mod, status: StatusRegistered}
	m.order = append(m.order, name)
	return nil
}

// StartAll starts every registered module, in registration order. If a
// module fails to start, StartAll records the failure on that module's
// status and continues starting the rest — one broken module shouldn't
// take the whole Core down at startup, matching the isolation principle
// the rest of this system is built around (see docs/architecture-review.md
// problem #1).
func (m *Manager) StartAll(ctx context.Context) error {
	m.mu.RLock()
	order := append([]string(nil), m.order...)
	m.mu.RUnlock()

	var failed []string
	for _, name := range order {
		if err := m.Start(ctx, name); err != nil {
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("module: %d module(s) failed to start: %v", len(failed), failed)
	}
	return nil
}

// Start starts a single already-registered module by name.
func (m *Manager) Start(ctx context.Context, name string) error {
	m.mu.RLock()
	e, ok := m.entries[name]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("module: %q is not registered", name)
	}

	err := e.mod.Start(ctx, m.deps)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.status, e.err = StatusFailed, err
		return fmt.Errorf("module: %q failed to start: %w", name, err)
	}
	e.status, e.err = StatusRunning, nil
	return nil
}

// Stop stops a single already-registered module by name, mirroring Start.
// Stopping a module that isn't running is a no-op success — the caller
// asked for it to be stopped and it is — matching the isNotRunning guard
// StopAll already uses. On a stop error the module's status is left as-is
// (it may well still be running) with the error recorded, the same way
// StopAll treats a module that fails to stop cleanly.
func (m *Manager) Stop(ctx context.Context, name string) error {
	m.mu.RLock()
	e, ok := m.entries[name]
	status := StatusRegistered
	if ok {
		status = e.status
	}
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("module: %q is not registered", name)
	}
	if status != StatusRunning {
		return nil
	}

	err := e.mod.Stop(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.err = err
		return fmt.Errorf("module: %q failed to stop: %w", name, err)
	}
	e.status, e.err = StatusStopped, nil
	return nil
}

// StopAll stops every running module, in reverse registration order.
func (m *Manager) StopAll(ctx context.Context) error {
	m.mu.RLock()
	order := append([]string(nil), m.order...)
	m.mu.RUnlock()

	var failed []string
	for i := len(order) - 1; i >= 0; i-- {
		name := order[i]

		m.mu.RLock()
		e, ok := m.entries[name]
		m.mu.RUnlock()
		if !ok || e.status != StatusRunning {
			continue
		}

		if err := e.mod.Stop(ctx); err != nil {
			failed = append(failed, name)
			m.mu.Lock()
			e.err = err
			m.mu.Unlock()
			continue
		}
		m.mu.Lock()
		e.status = StatusStopped
		m.mu.Unlock()
	}
	if len(failed) > 0 {
		return fmt.Errorf("module: %d module(s) failed to stop cleanly: %v", len(failed), failed)
	}
	return nil
}

// List returns a stable-ordered snapshot of every registered module's
// status, for GET /api/v1/modules.
func (m *Manager) List() []Info {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Info, 0, len(m.order))
	for _, name := range m.order {
		e := m.entries[name]
		info := Info{Name: name, Status: e.status}
		if e.err != nil {
			info.Error = e.err.Error()
		}
		out = append(out, info)
	}
	return out
}
