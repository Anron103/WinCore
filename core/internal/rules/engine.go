package rules

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
)

// SourceName is the Source stamped on every event the engine publishes. It is
// a fixed string rather than a rule id so that a subscriber can say "this came
// from a rule" with one comparison; which rule is in the log line.
const SourceName = "rules"

// DefaultMaxChainDepth bounds how far a rule-produced event may itself go on
// to trigger rules. Chaining is allowed — "a file changed" → "ask the model"
// → "write the answer" is the whole point — but a rule whose action topic
// matches its own pattern (the easiest one to write is pattern "*") would
// otherwise republish forever at whatever rate the bus can carry.
//
// Depth 0 is an event from outside the engine. An event the engine published
// while handling a depth-N event is depth N+1, and the engine ignores any
// event already at the limit. Three hops is enough for the chains this is
// for and short enough that a loop stops before it is a problem.
const DefaultMaxChainDepth = 3

// EventSaver is the slice of store.Store the engine needs: persisting the
// events it publishes. It is stated as its own one-method interface rather
// than taking a store.Store so that this package does not depend on the
// events/records store at all — store.Store satisfies it as-is.
//
// It matters that the engine saves: store.Store documents that SaveEvent is
// called right after Publish "so what GET /api/v1/events returns matches what
// the SSE stream announced". A rule-published event that reached the stream
// but not the history would quietly break that.
type EventSaver interface {
	SaveEvent(ctx context.Context, evt eventbus.Event) error
}

// NotifyFunc receives a match whose action is ActionNotify. Returning an
// error only logs it — there is nothing to retry against and nowhere to
// report it to.
type NotifyFunc func(ctx context.Context, moduleName string, evt eventbus.Event) error

// Config configures New.
type Config struct {
	// Bus is the event bus to subscribe to and publish on. Required.
	Bus *eventbus.Bus

	// Store is where rules are loaded from. Required.
	Store Store

	// Events, when non-nil, persists events the engine publishes, exactly as
	// the HTTP and gRPC publish paths do. nil means publish-only.
	Events EventSaver

	// Notify handles ActionNotify matches. nil means such a match is logged
	// and otherwise ignored.
	Notify NotifyFunc

	// ReloadInterval, when > 0, re-reads the rule set from the Store every
	// interval. 0 (the default) means the rule set only changes when someone
	// calls Reload.
	ReloadInterval time.Duration

	// MaxChainDepth overrides DefaultMaxChainDepth. A negative value disables
	// chaining entirely (a rule-published event triggers no further rules).
	MaxChainDepth *int

	// MaxActionsPerMinute bounds how many actions the engine will take across
	// all rules, per rolling minute. Zero means DefaultMaxActionsPerMinute;
	// a negative value means unlimited, which has to be asked for explicitly.
	//
	// This is the flow control. See Engine's doc comment for why an engine
	// that can publish into a paid module's namespace does not ship without
	// one.
	MaxActionsPerMinute int

	// MaxActionsTotal bounds how many actions the engine will take for the
	// life of the process. Zero means unlimited. This is the blast-radius
	// control, and it is the one that survives a burst the rate limit merely
	// spreads out — a folder restore replaying 50,000 files is under any
	// sane per-minute limit for a long time.
	MaxActionsTotal uint64

	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// DefaultMaxActionsPerMinute is the engine's default flow limit. It is
// deliberately not "unlimited": a rule can publish into
// module.ai.completion_request, which costs money per event, and the two
// modules that most plausibly feed such a rule are folder watchers — an
// unbounded event source, because restoring a backup or checking out a branch
// rewrites thousands of files at once. 60/minute is generous for the routing
// this exists for and small enough that a runaway is a bill you notice rather
// than one you discover. docs/KNOWN_BUGS.md KB-2.
const DefaultMaxActionsPerMinute = 60

// Engine subscribes to every event on the bus, evaluates the loaded rules
// against each one, and acts on the matches.
//
// Reload policy, which the plan left open: **explicit Reload, plus an
// optional poll.** New loads the rule set once; Reload re-reads it on demand,
// which is what a rules CRUD surface should call after a write; and
// Config.ReloadInterval additionally polls for deployments where rules are
// written straight into the database with nothing to call Reload. The
// explicit call is the mechanism and the poll is the fallback, not the other
// way round — a poll alone would mean every rule change has a staleness
// window nobody can shorten.
//
// On not blocking Publish: the engine is an ordinary subscriber, so
// evaluation happens on the engine's own goroutine draining its own
// subscription channel, and Bus.Publish drops for a subscriber that falls
// behind rather than waiting for one. That is deliberately the same bargain
// every other subscriber gets (eventbus.Publish explains why) and it is why
// the engine may safely do slow work — a Store write, a NotifyFunc — inline:
// the cost of falling behind is the engine's own dropped events, never a
// stalled webhook handler. It is also why the engine publishing while
// draining its own channel cannot deadlock.
type Engine struct {
	bus     *eventbus.Bus
	store   Store
	events  EventSaver
	notify  NotifyFunc
	logger  *slog.Logger
	maxHops int

	sub eventbus.Subscription

	mu       sync.RWMutex
	rules    []Rule
	matches  uint64
	dropped  uint64
	limited  uint64
	actions  uint64
	minute   []time.Time
	perMin   int
	maxTotal uint64

	depths *chainDepths

	stopOnce sync.Once
	stopPoll chan struct{}
	done     chan struct{}
}

// New builds an Engine, loads the current rule set, subscribes to every topic
// on the bus, and starts evaluating. Call Close to stop it.
//
// It subscribes before the first rule evaluation and returns an error if the
// initial load fails: an engine that silently came up with no rules would
// look identical to one whose rules all stopped matching.
func New(cfg Config) (*Engine, error) {
	if cfg.Bus == nil {
		return nil, fmt.Errorf("rules: Config.Bus is required")
	}
	if cfg.Store == nil {
		return nil, fmt.Errorf("rules: Config.Store is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	maxHops := DefaultMaxChainDepth
	if cfg.MaxChainDepth != nil {
		maxHops = *cfg.MaxChainDepth
	}

	perMin := cfg.MaxActionsPerMinute
	switch {
	case perMin == 0:
		perMin = DefaultMaxActionsPerMinute
	case perMin < 0:
		perMin = 0 // explicitly unlimited
	}

	e := &Engine{
		bus:      cfg.Bus,
		store:    cfg.Store,
		events:   cfg.Events,
		notify:   cfg.Notify,
		logger:   logger,
		maxHops:  maxHops,
		perMin:   perMin,
		maxTotal: cfg.MaxActionsTotal,
		depths:   newChainDepths(chainDepthMemory),
		stopPoll: make(chan struct{}),
		done:     make(chan struct{}),
	}

	if err := e.Reload(context.Background()); err != nil {
		return nil, err
	}

	// "*" — the bus's own match-everything pattern. The engine cannot
	// subscribe per rule instead: the rule set changes at runtime, and a
	// subscription per rule would multiply delivery of one event by the
	// number of rules watching it.
	e.sub = cfg.Bus.Subscribe("*")
	go e.run()

	if cfg.ReloadInterval > 0 {
		go e.poll(cfg.ReloadInterval)
	}

	e.logger.Info("rules: engine started",
		"rules", len(e.snapshot()), "max_chain_depth", maxHops,
		"reload_interval", cfg.ReloadInterval,
		"max_actions_per_minute", perMin, "max_actions_total", cfg.MaxActionsTotal)
	return e, nil
}

// allow reports whether the engine may take one more action now, applying the
// rolling per-minute limit and the process-lifetime ceiling.
//
// The window is a plain slice of timestamps rather than a token bucket because
// the honest question here is "how many actions in the last 60 seconds", and a
// bucket answers a subtly different one — it permits a full-bucket burst after
// an idle period, which is precisely the shape of the failure this is here to
// stop (a folder quiet all night, then a restore at 3am). At 60/minute the
// slice is 60 entries.
func (e *Engine) allow() (ok bool, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.maxTotal > 0 && e.actions >= e.maxTotal {
		return false, "total action ceiling reached"
	}
	if e.perMin > 0 {
		cutoff := time.Now().Add(-time.Minute)
		kept := e.minute[:0]
		for _, t := range e.minute {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		e.minute = kept
		if len(e.minute) >= e.perMin {
			return false, "per-minute rate limit reached"
		}
		e.minute = append(e.minute, time.Now())
	}
	e.actions++
	return true, ""
}

// Reload re-reads the rule set from the Store and swaps it in atomically. A
// rules CRUD surface should call it after every write. It is safe to call
// concurrently with evaluation; an event in flight is evaluated against
// either the old set or the new one, never a mixture.
func (e *Engine) Reload(ctx context.Context) error {
	loaded, err := e.store.ListRules(ctx)
	if err != nil {
		return fmt.Errorf("rules: load rules: %w", err)
	}

	// Reject a stored rule that cannot fire rather than evaluating it on
	// every event forever. It is logged, not fatal: one bad row should not
	// take the other rules out with it.
	kept := make([]Rule, 0, len(loaded))
	for _, r := range loaded {
		if err := r.Validate(); err != nil {
			e.logger.Warn("rules: skipping invalid rule", "rule", r.ID, "name", r.Name, "error", err)
			continue
		}
		kept = append(kept, r)
	}

	e.mu.Lock()
	e.rules = kept
	e.mu.Unlock()
	return nil
}

// Close unsubscribes from the bus and stops the engine. Safe to call more
// than once; it returns once the evaluation goroutine has exited, so no
// action can still be in flight when it returns.
func (e *Engine) Close() {
	e.stopOnce.Do(func() {
		close(e.stopPoll)
		// Unsubscribe closes the subscription channel, which ends run's range.
		e.bus.Unsubscribe(e.sub)
	})
	<-e.done
}

// Stats reports what the engine has done: how many events matched at least
// one rule, and how many were ignored for being at the chain-depth limit.
// Events the *bus* dropped on the engine's behalf are visible separately, via
// Bus.Stats — the engine cannot count what it never received.
func (e *Engine) Stats() (matched, chainLimited uint64) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.matches, e.dropped
}

// Budget reports the engine's action accounting: how many actions it has
// taken, how many it refused because a limit was reached, and the limits in
// force. Exposed over GET /api/v1/rules/budget so "why did my rule stop
// firing" has an answer that is not "read the log".
type Budget struct {
	Actions             uint64 `json:"actions"`
	Refused             uint64 `json:"refused"`
	MaxActionsPerMinute int    `json:"max_actions_per_minute"` // 0 = unlimited
	MaxActionsTotal     uint64 `json:"max_actions_total"`      // 0 = unlimited
	InLastMinute        int    `json:"in_last_minute"`
}

// Budget returns the current action accounting.
func (e *Engine) Budget() Budget {
	e.mu.Lock()
	defer e.mu.Unlock()

	cutoff := time.Now().Add(-time.Minute)
	recent := 0
	for _, t := range e.minute {
		if t.After(cutoff) {
			recent++
		}
	}
	return Budget{
		Actions:             e.actions,
		Refused:             e.limited,
		MaxActionsPerMinute: e.perMin,
		MaxActionsTotal:     e.maxTotal,
		InLastMinute:        recent,
	}
}

// Rules returns the rule set currently loaded.
func (e *Engine) Rules() []Rule { return e.snapshot() }

func (e *Engine) snapshot() []Rule {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Rule, len(e.rules))
	copy(out, e.rules)
	return out
}

func (e *Engine) poll(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-e.stopPoll:
			return
		case <-t.C:
			if err := e.Reload(context.Background()); err != nil {
				e.logger.Warn("rules: periodic reload failed; keeping the rules already loaded", "error", err)
			}
		}
	}
}

func (e *Engine) run() {
	defer close(e.done)
	for evt := range e.sub.C() {
		e.dispatch(context.Background(), evt)
	}
}

// dispatch evaluates one event against every loaded rule. Every match acts —
// two rules watching the same topic both fire, and the order is the store's
// order, which is oldest rule first.
func (e *Engine) dispatch(ctx context.Context, evt eventbus.Event) {
	depth := e.depths.get(evt.ID)
	if depth >= e.maxHops {
		// Only worth a line the first time it happens per event, which is
		// what this is: the event is dropped here and never seen again.
		e.mu.Lock()
		e.dropped++
		e.mu.Unlock()
		e.logger.Warn("rules: chain depth limit reached; not evaluating further",
			"event", evt.ID, "topic", evt.Topic, "depth", depth, "max_chain_depth", e.maxHops)
		return
	}

	var matched bool
	for _, r := range e.snapshot() {
		if !r.Enabled {
			continue
		}
		ok, err := r.Match(evt)
		if err != nil {
			e.logger.Warn("rules: condition could not be evaluated",
				"rule", r.ID, "name", r.Name, "event", evt.ID, "topic", evt.Topic, "error", err)
			continue
		}
		if !ok {
			continue
		}
		matched = true
		e.act(ctx, r, evt, depth)
	}
	if matched {
		e.mu.Lock()
		e.matches++
		e.mu.Unlock()
	}
}

func (e *Engine) act(ctx context.Context, r Rule, evt eventbus.Event, depth int) {
	// The limit is checked here, once per action, rather than per event: two
	// rules matching one event are two actions and cost twice as much.
	//
	// A refused action is **dropped**, not queued. Queuing would defer the
	// spend rather than bound it, and an action that arrives ten minutes late
	// is usually worse than one that never arrives — the file it was about has
	// moved on. The drop is counted (Stats) and logged.
	if ok, reason := e.allow(); !ok {
		e.mu.Lock()
		e.limited++
		n := e.limited
		e.mu.Unlock()
		if n == 1 || n%100 == 0 {
			e.logger.Warn("rules: action refused by the engine's own limit; the action did not happen",
				"reason", reason, "rule", r.ID, "name", r.Name,
				"event", evt.ID, "topic", evt.Topic, "refused_so_far", n)
		}
		return
	}

	switch r.Action.Kind {
	case ActionPublish:
		e.publish(ctx, r, evt, depth)
	case ActionNotify:
		if e.notify == nil {
			e.logger.Warn("rules: rule matched but no notifier is configured; nothing to do",
				"rule", r.ID, "name", r.Name, "module", r.Action.Module, "event", evt.ID)
			return
		}
		if err := e.notify(ctx, r.Action.Module, evt); err != nil {
			e.logger.Warn("rules: notify failed",
				"rule", r.ID, "module", r.Action.Module, "event", evt.ID, "error", err)
		}
	}
}

// publish emits the follow-on event.
//
// The payload is carried through **unchanged**. That is the whole value of
// the action: a rule exists to put an existing payload in front of a
// different consumer — a webhook body onto a module's "*_request" topic, say
// — and a consumer expects the payload shape its own topic documents, not a
// wrapper this package invented. What changes is the topic and the source;
// the body is the caller's.
func (e *Engine) publish(ctx context.Context, r Rule, evt eventbus.Event, depth int) {
	out := eventbus.Event{
		ID:        newEventID(),
		Topic:     r.Action.Topic,
		Source:    SourceName,
		Payload:   evt.Payload,
		CreatedAt: time.Now().UTC(),
	}

	// Record the depth *before* publishing: Publish hands the event to this
	// engine's own subscription synchronously, and run may pick it up as soon
	// as it does.
	e.depths.set(out.ID, depth+1)

	e.logger.Debug("rules: rule matched",
		"rule", r.ID, "name", r.Name, "from_topic", evt.Topic, "from_event", evt.ID,
		"to_topic", out.Topic, "event", out.ID, "depth", depth+1)

	// Publish first, then save — the same order the HTTP API and
	// CoreService.PublishEvent use, so a subscriber never sees an event the
	// store is missing for longer than one write.
	e.bus.Publish(ctx, out)
	if e.events != nil {
		if err := e.events.SaveEvent(ctx, out); err != nil {
			e.logger.Error("rules: published but failed to persist",
				"rule", r.ID, "event", out.ID, "topic", out.Topic, "error", err)
		}
	}
}

// chainDepthMemory is how many recently-published event ids the engine
// remembers a depth for. Depth only matters for the moment between publishing
// an event and evaluating it, so this needs to cover a burst, not a history;
// an id evicted early is treated as depth 0, which is the same answer the
// engine gives for any event it did not publish.
const chainDepthMemory = 4096

// chainDepths is a fixed-size, insertion-ordered id → depth map. It exists
// because eventbus.Event has no field for this and adding one would put a
// rules-engine concern in the type every module and the HTTP API share — a
// wire-visible change to solve a problem that lives entirely inside this
// package.
type chainDepths struct {
	mu    sync.Mutex
	depth map[string]int
	ring  []string
	next  int
}

func newChainDepths(size int) *chainDepths {
	return &chainDepths{depth: make(map[string]int, size), ring: make([]string, size)}
}

func (c *chainDepths) set(id string, d int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if evicted := c.ring[c.next]; evicted != "" {
		delete(c.depth, evicted)
	}
	c.ring[c.next] = id
	c.next = (c.next + 1) % len(c.ring)
	c.depth[id] = d
}

func (c *chainDepths) get(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.depth[id]
}

// newEventID matches the id format the HTTP API's publish path produces (a
// random 16-byte hex string), because these events sit in the same store and
// the same stream as those and there is no reason to be able to tell them
// apart by id shape — Source says where they came from.
func newEventID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("rules: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
