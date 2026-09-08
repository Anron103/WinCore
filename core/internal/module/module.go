// Package module owns every registered Module's lifecycle: registration,
// start, stop, and status reporting for GET /api/v1/modules. It does not
// know what any given module does — that's entirely up to Module
// implementations, starting with echomodule (this package's sibling).
package module

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"nexuscore/core/internal/enginekit"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/tasks"
)

// Module is the interface every NexusCore module implements — both the
// in-process echomodule this batch ships, and (once the gRPC contract in
// proto/module.proto is wired in — see docs/ARCHITECTURE.md §4 and §11) a thin local proxy standing in for an out-of-process module
// written in Go, C++, or C#.
type Module interface {
	// Name returns the module's unique id, e.g. "echo", "discord". This
	// is the module_id namespacing key used throughout the rest of the
	// system (secrets keys, module_records rows — see docs/ARCHITECTURE.md
	// §7 and §9).
	Name() string

	// Start is called once, at Core startup, after every module for this
	// run has been registered. It should return once the module is
	// ready — a long-running module spawns its own goroutines and
	// returns promptly, rather than blocking Start itself.
	//
	// ctx bounds *starting up*, not the module's lifetime. It is a
	// process-lifetime context today from both callers (main.go and the
	// admin start route), but a module must not assume that: derive
	// anything long-lived from context.Background() and cancel it in
	// Stop, which is what every out-of-process module does. Deriving a
	// watch loop from this ctx is how an in-process module ends up
	// reporting "running" while doing nothing — see docs/KNOWN_BUGS.md
	// KB-13, which is exactly this mistake made once already.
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

	// Tasks backs CoreService.ReportTaskStatus: the record of slow work a
	// module has in flight (core/internal/tasks). It is nil when the active
	// store does not persist tasks, and a nil here is not a failure — a module
	// that never reports task status never touches it, and one that does gets
	// a clean Unavailable rather than a panic. This is the field being added,
	// rather than the Module interface growing a method, that this struct's
	// comment above is about.
	Tasks tasks.Store
}

// Status is a module's lifecycle state.
type Status string

const (
	StatusRegistered Status = "registered"
	StatusRunning    Status = "running"
	StatusStopped    Status = "stopped"
	StatusFailed     Status = "failed"

	// StatusStarting is "Start has been claimed and has not returned yet".
	//
	// It does two jobs, and the second is why it exists. Start's guard refuses
	// it, which is what makes claiming a start *actually* exclusive — the claim
	// used to be written as StatusRegistered, the status every module begins
	// life in, so the guard let a second concurrent Start straight through.
	// And it is readable: `registered` meant both "never asked to start" and
	// "starting right now", so GET /api/v1/modules could not distinguish a
	// module nobody had started from one that was three seconds into a slow
	// spawn. Spawning a process and dialling gRPC is slow enough on Windows for
	// that window to be the one an operator sees.
	StatusStarting Status = "starting"

	// StatusUnhealthy is "started, still running, and not working" — the
	// module's own HealthCheck says no. It is deliberately distinct from
	// StatusFailed (never got going) and from StatusRunning (Start returned
	// nil), because those two used to be the only answers available and a
	// dead Gateway or an unmounted folder looked exactly like a healthy
	// module. See Manager.StartHealthPolling.
	StatusUnhealthy Status = "unhealthy"
)

// HealthChecker is implemented by a module that can be asked whether it is
// actually working, as opposed to merely started. It is an optional interface
// rather than a Module method on purpose: adding a method to Module would
// force every in-process module to answer a question it may have no way to
// answer, and the honest default for such a module is "don't ask me" rather
// than a hardcoded true.
//
// Every out-of-process module answers it — grpcmodule.Proxy implements this by
// calling the module's HealthCheck RPC — so in practice this covers everything
// except echomodule.
type HealthChecker interface {
	// HealthCheck reports whether the module is working right now. An error
	// means the question could not be asked (the module is unreachable),
	// which the Manager treats the same as unhealthy but reports differently.
	HealthCheck(ctx context.Context) (bool, error)
}

// Info is the read-only snapshot returned by Manager.List, and what GET
// /api/v1/modules serializes.
type Info struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Error  string `json:"error,omitempty"`

	// HealthCheckedAt is when the Manager last asked this module whether it
	// was working, RFC3339, or empty if it never has (health polling off, or
	// the module does not implement HealthChecker). Additive field: a client
	// that does not know about it is unaffected.
	HealthCheckedAt string `json:"health_checked_at,omitempty"`
}

type entry struct {
	mod    Module
	status Status
	err    error

	// started records that Start was called and the module was not
	// subsequently stopped. Stop acts on this rather than on status,
	// because a module whose Start failed partway may still have left a
	// process running — the case that used to make Stop a no-op lie.
	started bool

	healthAt time.Time
}

// Manager owns every registered Module's lifecycle.
type Manager struct {
	deps Deps

	mu      sync.RWMutex
	entries map[string]*entry
	order   []string // registration order, so List() output is stable

	pollOnce     sync.Once
	pollStopOnce sync.Once
	polling      atomic.Bool
	pollStop     chan struct{}
	pollDone     chan struct{}
}

// NewManager creates a Manager that hands deps to every module it starts.
func NewManager(deps Deps) *Manager {
	return &Manager{
		deps:     deps,
		entries:  make(map[string]*entry),
		pollStop: make(chan struct{}),
		pollDone: make(chan struct{}),
	}
}

// ValidName reports whether name is a usable module id, with an error naming
// what is wrong when it is not. Called from config (so a bad id is a boot
// error naming the setting) and from Register (so no other path can slip one
// past).
//
// The shape is enginekit.NameRE's: lowercase letters, digits and hyphens,
// starting with a letter. It matters because the id is not just a label — it is
// interpolated into environment variable names
// (NEXUSCORE_MODULE_<NAME>_COMMAND), event topic prefixes (module.<id>.), and
// secret key prefixes (<id>.). A dot in an id would silently redraw the topic
// namespace it is meant to scope ("a.b" publishing "module.a.b.thing" is
// indistinguishable from module "a" publishing "b.thing"), and an empty or
// leading-dot id produces keys that do not mean what they look like. The id is
// operator-supplied through NEXUSCORE_MODULES, so "nobody would do that" is not
// a guarantee.
func ValidName(name string) error {
	if name == "" {
		return fmt.Errorf("module: id is empty")
	}
	if !enginekit.ValidName(name) {
		return fmt.Errorf(
			"module: id %q is not usable: it must be 1-64 characters of lowercase "+
				"letters, digits and hyphens, starting with a letter. The id becomes an "+
				"environment variable name, an event topic prefix (module.%s.) and a "+
				"secret key prefix (%s.), so a dot or an uppercase letter would change "+
				"what those mean", name, name, name)
	}
	return nil
}

// Register adds mod to the Manager. It does not start mod — call
// StartAll once every module for this run is registered, so modules that
// publish at startup have subscribers already in place to receive.
func (m *Manager) Register(mod Module) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := mod.Name()
	if err := ValidName(name); err != nil {
		return err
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
// the rest of this system is built around (see docs/ARCHITECTURE.md
// problem #1).
func (m *Manager) StartAll(ctx context.Context) error {
	m.mu.RLock()
	order := append([]string(nil), m.order...)
	m.mu.RUnlock()

	var failed []string
	for _, name := range order {
		if err := m.Start(ctx, name); err != nil {
			failed = append(failed, name)
			// Log the *reason*, here, once per failure. The aggregate below
			// names which modules failed and cannot say why, and the reason was
			// otherwise only readable from GET /api/v1/modules — so an operator
			// reading the log saw "obsidian failed to start" and had to go and
			// ask the API what for. A module refusing a folder another module
			// already watches (KB-9) says exactly what to do about it, and that
			// sentence is worth nothing if nobody sees it.
			if m.deps.Logger != nil {
				m.deps.Logger.Error("module: failed to start", "module", name, "error", err)
			}
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("module: %d module(s) failed to start: %v", len(failed), failed)
	}
	return nil
}

// ErrAlreadyRunning is returned by Start when the module is already running.
// It is its own error so the admin route can answer 409 Conflict rather than
// 500 — the request was understood and refused, not broken.
var ErrAlreadyRunning = errors.New("module: already running")

// ErrStillStarting reports that the module has not finished coming up.
//
// Stop returns it rather than stopping the module, for the reason Start refuses
// StatusStarting: a Start that is in flight is holding a spawn-and-dial that
// takes seconds, and tearing it down from underneath leaves Start's tail to
// write its result over the teardown. Two admin requests were enough.
var ErrStillStarting = errors.New("module: still starting")

// Start starts a single already-registered module by name.
//
// Starting a module that is already running is **refused**, not attempted.
// Without this guard the second Start stands up a second CoreService listener
// and spawns a second process, overwrites the references to the first, then
// fails (the running module answers "already started") — and the unwind kills
// the second while leaking the first, leaving the module marked failed with
// its original process still running and unreachable through the API. That was
// docs/KNOWN_BUGS.md KB-13's sibling KB-4, and it had no recovery short of
// restarting Core.
func (m *Manager) Start(ctx context.Context, name string) error {
	m.mu.Lock()
	e, ok := m.entries[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("module: %q is not registered", name)
	}
	if e.status == StatusRunning || e.status == StatusUnhealthy || e.status == StatusStarting {
		// The status is copied before the unlock, not read after it while
		// formatting. StopAll writes e.status under this same mutex, so reading
		// it here unlocked is a data race — and `Status` is a string, whose
		// header is two words: a torn read is a crash, not a wrong word in a
		// message. Found by the first test this package ever had.
		was := e.status
		m.mu.Unlock()
		hint := "; stop it first"
		if was == StatusStarting {
			hint = "; wait for it to finish"
		}
		return fmt.Errorf("%w: %q is already %s%s", ErrAlreadyRunning, name, was, hint)
	}
	// Claim the start before releasing the lock, so two concurrent Starts
	// cannot both get past the guard.
	//
	// This used to write StatusRegistered, which is the status a module *starts
	// life in* — so the guard above, which refuses only running and unhealthy,
	// let a second Start straight through and the comment described a protection
	// the code did not provide. Two Starts then both spawned a process and both
	// overwrote the references to the other: KB-4's failure mode, which had no
	// recovery short of restarting Core.
	//
	// StatusStarting is a real claim because the guard refuses it. It also
	// closes an observability gap that cost a Windows run: `registered` meant
	// both "never started" and "starting right now", so an operator reading
	// GET /api/v1/modules during a slow start could not tell a module that had
	// not been asked to start from one that was busy doing it.
	e.status = StatusStarting
	e.started = true
	m.mu.Unlock()

	err := e.mod.Start(ctx, m.deps)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		// started stays true: a Start that failed partway may have left a
		// process behind, and Stop is how it gets cleaned up.
		e.status, e.err = StatusFailed, err
		return fmt.Errorf("module: %q failed to start: %w", name, err)
	}
	if !e.started {
		// StopAll ran while this Start was in flight and has already stopped
		// the module — which is the right thing for it to do at shutdown, since
		// it acts on `started` and `started` was true. Writing StatusRunning
		// here would leave the pair contradicting itself: List() says running,
		// `started` says no, and the next StopAll walks straight past a process
		// that is still alive.
		return nil
	}
	e.status, e.err = StatusRunning, nil
	return nil
}

// Stop stops a single already-registered module by name, mirroring Start.
//
// It acts on whether the module was ever **started**, not on its recorded
// status. Guarding on status made Stop a no-op — returning
// {"status":"stopped"} — for a module recorded as failed whose process was
// still running, which is precisely the state a partly-failed Start leaves
// behind and precisely when an operator needs Stop to work. Module.Stop is
// required to be safe on a module that is not running (both echomodule and
// grpcmodule.Proxy already are), so the worst case of calling it once too
// often is that it does nothing.
//
// Stopping a module that was never started is still a no-op success — the
// caller asked for it to be stopped and it is.
func (m *Manager) Stop(ctx context.Context, name string) error {
	m.mu.RLock()
	e, ok := m.entries[name]
	started, status := false, Status("")
	if ok {
		started, status = e.started, e.status
	}
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("module: %q is not registered", name)
	}
	if status == StatusStarting {
		return fmt.Errorf("%w: %q is still starting; wait for it to finish, then stop it", ErrStillStarting, name)
	}
	if !started {
		return nil
	}

	err := e.mod.Stop(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.err = err
		return fmt.Errorf("module: %q failed to stop: %w", name, err)
	}
	e.status, e.err, e.started = StatusStopped, nil, false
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

		// `started` is copied **inside** the lock, the way Stop does it three
		// functions up. Reading e.started after the RUnlock is a data race
		// against Start, which writes it under m.mu — and the losing outcome is
		// not a garbled bool but a *skipped stop*: a module whose Start had just
		// finished reads as not-started, StopAll walks past it, and the process
		// is left running with Core gone. That is KB-7's symptom arriving by a
		// route KB-7's fix cannot cover, because the job object is only closed
		// when Core exits and this is Core deciding not to stop something first.
		m.mu.RLock()
		e, ok := m.entries[name]
		started := ok && e.started
		m.mu.RUnlock()
		// Same rule as Stop: anything that was started gets stopped, even if
		// its recorded status says it failed — that is the case where a
		// process is most likely to have been left behind.
		if !started {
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
		e.status, e.started = StatusStopped, false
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
		if !e.healthAt.IsZero() {
			info.HealthCheckedAt = e.healthAt.UTC().Format(time.RFC3339)
		}
		out = append(out, info)
	}
	return out
}

// DefaultHealthInterval is how often StartHealthPolling asks each module
// whether it is working, when no other interval is given. Fast enough that a
// dead Gateway or an unmounted folder shows up while someone is still looking
// at the dashboard; slow enough that it is not itself a load.
const DefaultHealthInterval = 15 * time.Second

// healthTimeout bounds one HealthCheck call. A module that cannot answer in
// this long is not working, whatever it would eventually have said.
const healthTimeout = 5 * time.Second

// StartHealthPolling asks every running module that implements HealthChecker
// whether it is actually working, every interval, and moves it between
// StatusRunning and StatusUnhealthy accordingly. It returns immediately; call
// StopHealthPolling (or cancel ctx) to end it. Calling it twice is a no-op.
//
// This exists because "running" used to mean only "Start returned nil, once",
// which is a memory rather than an observation: five modules implement
// HealthCheck against real state — a live Gateway, a poll loop, a provider, a
// watch loop plus a stat of the folder — and nothing in Core ever asked.
// docs/KNOWN_BUGS.md KB-3.
//
// What it deliberately does not do is act on the answer. An unhealthy module
// is reported, not restarted: restart policy needs a failure budget and a
// definition of dead, and bolting it on here would make every transient blip
// a restart. That is KB-15, and this is its prerequisite.
func (m *Manager) StartHealthPolling(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultHealthInterval
	}
	m.pollOnce.Do(func() {
		// Set before the goroutine, not inside it: StopHealthPolling reads this
		// to decide whether there is anything to wait for, and a Stop that
		// arrives after Do has committed must wait rather than walk away.
		m.polling.Store(true)
		go func() {
			defer close(m.pollDone)
			t := time.NewTicker(interval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-m.pollStop:
					return
				case <-t.C:
					m.CheckHealth(ctx)
				}
			}
		}()
	})
}

// StopHealthPolling ends the poll loop started by StartHealthPolling and waits
// for it to exit. Safe to call when polling was never started, and safe to call
// from several goroutines — both of which the comment claimed before the code
// did.
func (m *Manager) StopHealthPolling() {
	if !m.polling.Load() {
		// Polling was never started, so there is no goroutine to signal and
		// nothing to wait for. This used to close the channel anyway and then
		// wait out healthTimeout + 1s — six seconds on every early exit path in
		// main.go, including the "HTTP port already taken" one, where Core
		// appeared wedged while reporting a bind error.
		return
	}
	// A sync.Once, not select-then-close: the check and the close were two
	// steps, so two concurrent callers could both find the channel open and
	// both close it, which panics.
	m.pollStopOnce.Do(func() { close(m.pollStop) })
	select {
	case <-m.pollDone:
	case <-time.After(healthTimeout + time.Second):
		// The loop is inside a HealthCheck that is not coming back. Nothing
		// useful to do but stop waiting; the process is going away anyway.
	}
}

// CheckHealth runs one round of health checks immediately, and reports how
// many modules were asked. Exported so a caller can force a round (a test, a
// harness, or a future GET /api/v1/modules?refresh=1) rather than waiting for
// the tick.
func (m *Manager) CheckHealth(ctx context.Context) int {
	m.mu.RLock()
	type target struct {
		name string
		hc   HealthChecker
	}
	var targets []target
	for _, name := range m.order {
		e := m.entries[name]
		if e.status != StatusRunning && e.status != StatusUnhealthy {
			continue
		}
		hc, ok := e.mod.(HealthChecker)
		if !ok {
			continue
		}
		targets = append(targets, target{name: name, hc: hc})
	}
	m.mu.RUnlock()

	for _, t := range targets {
		callCtx, cancel := context.WithTimeout(ctx, healthTimeout)
		healthy, err := t.hc.HealthCheck(callCtx)
		cancel()

		m.mu.Lock()
		e, ok := m.entries[t.name]
		if !ok {
			m.mu.Unlock()
			continue
		}
		// Do not overwrite a status that changed underneath us — a module
		// stopped while its health check was in flight is stopped, not
		// unhealthy.
		if e.status != StatusRunning && e.status != StatusUnhealthy {
			m.mu.Unlock()
			continue
		}
		e.healthAt = time.Now()
		switch {
		case err != nil:
			e.status = StatusUnhealthy
			e.err = fmt.Errorf("health check failed: %w", err)
		case !healthy:
			e.status = StatusUnhealthy
			e.err = errors.New("module reports it is not working")
		default:
			e.status = StatusRunning
			e.err = nil
		}
		newStatus, newErr := e.status, e.err
		m.mu.Unlock()

		if m.deps.Logger != nil && newStatus == StatusUnhealthy {
			m.deps.Logger.Warn("module: unhealthy", "module", t.name, "error", newErr)
		}
	}
	return len(targets)
}
