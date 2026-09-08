// Package enginekit holds what rules, scheduler, workflows and scenario each
// kept a copy of.
//
// Four components do the same job — watch the bus, decide, publish — and had
// grown four copies of the same primitives. That was not only duplication. The
// rolling-minute limiter was copied out of rules.Engine into scenario.Engine
// and the copy lost its lifetime ceiling, so scenario actions were bounded per
// minute and unbounded over a run, against a spec that asks for both halves by
// name. A copy that silently loses half a contract is the failure this package
// exists to close, which is why Limiter carries both halves in one type that
// cannot be half-taken.
//
// It depends on nothing in core/internal but eventbus, deliberately, so any
// engine can hold it without importing a sibling. workflows/workflow.go used to
// say its name regexp was "copied rather than imported" because importing
// core/internal/module would have been the wrong dependency — it was right
// about the dependency and wrong about the only alternative being a copy.
package enginekit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"nexuscore/core/internal/eventbus"
)

// NewEventID returns a random 16-byte hex-encoded id.
//
// Every publish path in the Core produces this shape, because the events sit in
// one store and one stream and there is no reason to tell them apart by id —
// Source says where an event came from. It is deliberately not a UUID library:
// the Core's zero-external-dependency build is worth keeping for as long as
// nothing needs more than "unique enough, cheap to generate".
func NewEventID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// The OS RNG being broken is extremely rare and there is nothing
		// sensible to do about it except be loud, rather than quietly hand out
		// a predictable id.
		panic("enginekit: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// EventSaver is the slice of store.Store an engine needs to persist the events
// it publishes. Stated as a one-method interface so no engine depends on the
// event store; store.Store satisfies it as-is.
type EventSaver interface {
	SaveEvent(ctx context.Context, evt eventbus.Event) error
}

// NameRE is the shape a name must have when it is interpolated into a topic, a
// record type or an environment variable name: 1–64 characters of lowercase
// letters, digits and hyphens, starting with a letter.
//
// A dot would silently redraw the namespace the name is meant to scope — "a.b"
// publishing "module.a.b.thing" is indistinguishable from "a" publishing
// "b.thing" — and a "*" would turn a topic into a pattern. docs/KNOWN_BUGS.md
// KB-18 is the module-id version of the argument; schedule names, scenario
// dataset names and a workflow step's module id all inherit it, which is why
// the expression lives in one place and each caller keeps only its own message.
var NameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// ValidName reports whether name has NameRE's shape.
func ValidName(name string) bool { return NameRE.MatchString(name) }

// Limiter is the action budget a component that can publish needs: a rolling
// per-minute window and a process-lifetime ceiling, in one counter.
//
// Both halves, always. rules.Engine had both; the copy in scenario.Engine kept
// the window and dropped the ceiling, so a folder restore replaying a thousand
// notes was bounded per minute and unbounded overall — against a spec asking
// for exactly the pair. A type is the fix, because a type cannot be
// half-copied.
//
// The window is a slice of timestamps and not a token bucket, for rules'
// original reason: the honest question is "how many in the last 60 seconds",
// where a bucket permits a full-bucket burst after an idle period — which is
// precisely the shape of the failure (quiet all night, then a restore at 3am).
// At 60/minute the slice is 60 entries.
type Limiter struct {
	mu       sync.Mutex
	perMin   int
	maxTotal uint64
	minute   []time.Time
	actions  uint64
	refused  uint64
}

// NewLimiter builds a Limiter.
//
// perMinute of 0 means fallback; a negative value means the per-minute half is
// off, which has to be asked for explicitly rather than reached by typing zero.
// maxTotal of 0 means no lifetime ceiling.
func NewLimiter(perMinute, fallback int, maxTotal uint64) *Limiter {
	switch {
	case perMinute == 0:
		perMinute = fallback
	case perMinute < 0:
		perMinute = 0 // explicitly unlimited
	}
	return &Limiter{perMin: perMinute, maxTotal: maxTotal}
}

// Allow reports whether one more action is permitted, and why not when it is
// not. It counts the action when it says yes and counts the refusal when it
// says no, so the caller never has to keep a second tally that can disagree.
func (l *Limiter) Allow() (ok bool, reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.maxTotal > 0 && l.actions >= l.maxTotal {
		l.refused++
		return false, "total action ceiling reached"
	}
	if l.perMin > 0 {
		cutoff := time.Now().Add(-time.Minute)
		kept := l.minute[:0]
		for _, t := range l.minute {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		l.minute = kept
		if len(l.minute) >= l.perMin {
			l.refused++
			return false, "per-minute rate limit reached"
		}
		l.minute = append(l.minute, time.Now())
	}
	l.actions++
	return true, ""
}

// Counts reports how many actions were allowed, how many were refused, and how
// many of the allowed ones fall inside the last minute.
func (l *Limiter) Counts() (actions, refused uint64, inLastMinute int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := time.Now().Add(-time.Minute)
	for _, t := range l.minute {
		if t.After(cutoff) {
			inLastMinute++
		}
	}
	return l.actions, l.refused, inLastMinute
}

// Limits reports the limits in force, with 0 meaning unlimited in both.
func (l *Limiter) Limits() (perMinute int, total uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.perMin, l.maxTotal
}

// Poll calls reload on every tick until stop is closed.
//
// A failed reload is a warning and nothing else: whatever is already loaded
// keeps running, because a store that is briefly unreachable must not empty a
// live engine.
func Poll(stop <-chan struct{}, every time.Duration, logger *slog.Logger, what string, reload func(context.Context) error) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if err := reload(context.Background()); err != nil {
				logger.Warn(what+": periodic reload failed; keeping what is already loaded", "error", err)
			}
		}
	}
}
