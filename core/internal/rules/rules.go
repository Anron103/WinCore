// Package rules is NexusCore's rule engine: the piece that turns an
// observation on the event bus into an action, inside the Core process and
// without any module being involved.
//
// It sits *on top of* the bus rather than replacing any part of it. The bus
// already routes by topic pattern (see eventbus.Matches); what it cannot
// express is "…and only when this field in the payload says this", or "…and
// when that happens, put a different event on the bus". A Rule is exactly
// those two additions: a condition the bus cannot state, and an action the
// bus does not have.
//
// The engine is Core code on purpose. A module may only publish into its own
// "module.<its id>." namespace (see grpcmodule's coreservice), so no module
// can ask another module for anything; the engine runs inside Core and is
// therefore the one component that can legitimately route one module's output
// into another module's inbound topic. That capability is why it is off by
// default in the Core binary — see Engine's doc comment and
// NEXUSCORE_RULES_ENABLED in core/internal/config.
package rules

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"nexuscore/core/internal/eventbus"
)

// ActionKind names what a Rule does when it matches.
type ActionKind string

const (
	// ActionPublish republishes the matched event's payload under a new
	// topic. This is the action that makes the engine useful: it is what
	// turns "a file changed" into "answer this request".
	ActionPublish ActionKind = "publish"

	// ActionNotify hands the matched event to the engine's NotifyFunc along
	// with a module name, instead of putting anything on the bus. Core does
	// not configure a NotifyFunc today — this is the seam for a caller that
	// wants to route to a module by name rather than by topic, and an engine
	// with no NotifyFunc logs the match and does nothing else.
	ActionNotify ActionKind = "notify"
)

// Action is what a Rule does when it matches. Exactly one of Topic (for
// ActionPublish) or Module (for ActionNotify) is meaningful; Validate
// enforces that the one the Kind needs is set.
type Action struct {
	Kind   ActionKind `json:"kind"`
	Topic  string     `json:"topic,omitempty"`  // ActionPublish: the topic to republish on
	Module string     `json:"module,omitempty"` // ActionNotify: the module name to notify
}

// Rule is one condition-plus-action record.
//
// The condition is up to two tests, ANDed: the topic pattern (always) and an
// optional equality test on one field of the JSON payload (only when Field is
// set). There is deliberately no boolean combinator, no negation and no
// second field — one topic pattern and one field test covers the routing this
// exists for, and every extra operator is a query language nobody asked for
// yet. Adding one later is an additive field here plus a clause in Match.
type Rule struct {
	// ID is assigned by the Store on create.
	ID string `json:"id"`

	// Name is a human label for the admin surface. It is never matched on
	// and may be empty.
	Name string `json:"name,omitempty"`

	// Topic is the topic pattern, matched with eventbus.Matches — the same
	// matcher the bus itself uses for delivery, so a rule's topic pattern
	// means exactly what a subscription's does. Required.
	Topic string `json:"topic"`

	// Field, when non-empty, is a dotted path into the event's JSON payload
	// ("action", "pull_request.state"). The rule matches only if the value at
	// that path equals Equals. An empty Field means "topic only".
	//
	// A literal dot inside a JSON key is not addressable — that is the price
	// of a dotted path, and it is cheap here because topics, not payload
	// keys, are where this system puts dots.
	Field string `json:"field,omitempty"`

	// Equals is the value Field must have. Comparison is textual against the
	// JSON scalar at Field: a string compares to its contents, a number to
	// its literal text as it appears in the payload ("1" does not equal
	// "1.0"), a bool to "true"/"false", and null to "null". An object or an
	// array at Field never matches — there is no useful textual form of one,
	// and pretending there is would make equality depend on key order.
	Equals string `json:"equals,omitempty"`

	// Action is what happens on a match.
	Action Action `json:"action"`

	// Enabled is checked at evaluation time. A disabled rule stays in the
	// store and is skipped — turning a rule off should not mean deleting it
	// and retyping it later.
	Enabled bool `json:"enabled"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Validate reports whether r is well-formed. Stores call it on create and
// update so a rule that could never fire — or that would fire into nowhere —
// is rejected at the point it is written rather than silently ignored on
// every event for the rest of the process's life.
func (r Rule) Validate() error {
	if strings.TrimSpace(r.Topic) == "" {
		return fmt.Errorf("rules: topic pattern is required")
	}
	if r.Field == "" && r.Equals != "" {
		return fmt.Errorf("rules: equals %q was given without a field to compare it against", r.Equals)
	}
	switch r.Action.Kind {
	case ActionPublish:
		if strings.TrimSpace(r.Action.Topic) == "" {
			return fmt.Errorf("rules: action %q requires a topic to publish on", ActionPublish)
		}
		if strings.Contains(r.Action.Topic, "*") {
			return fmt.Errorf("rules: action topic %q must be a literal topic, not a pattern", r.Action.Topic)
		}
	case ActionNotify:
		if strings.TrimSpace(r.Action.Module) == "" {
			return fmt.Errorf("rules: action %q requires a module name to notify", ActionNotify)
		}
	case "":
		return fmt.Errorf("rules: action kind is required (%q or %q)", ActionPublish, ActionNotify)
	default:
		return fmt.Errorf("rules: unknown action kind %q (want %q or %q)", r.Action.Kind, ActionPublish, ActionNotify)
	}
	return nil
}

// Match reports whether evt satisfies r's condition.
//
// The error return is not "the rule did not match" — that is (false, nil).
// It means the condition could not be evaluated at all, which in practice is
// a payload that is not JSON when the rule asks about a field. The engine
// logs those rather than dropping them silently, because a rule that never
// fires for a reason nobody can see is worse than one that never fires.
func (r Rule) Match(evt eventbus.Event) (bool, error) {
	if !eventbus.Matches(r.Topic, evt.Topic) {
		return false, nil
	}
	if r.Field == "" {
		return true, nil
	}

	got, ok, err := payloadField(evt.Payload, r.Field)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	return got == r.Equals, nil
}

// payloadField walks a dotted path into a JSON object payload and returns the
// value at it in the textual form Rule.Equals is compared against. ok is
// false when the path is absent or lands on an object/array; err is non-nil
// only when payload is not a JSON object at all.
func payloadField(payload []byte, path string) (value string, ok bool, err error) {
	if len(payload) == 0 {
		return "", false, nil
	}

	dec := json.NewDecoder(strings.NewReader(string(payload)))
	// UseNumber keeps a number as the literal text the payload carried, so a
	// large int64 id (Telegram chat ids, Discord snowflakes) survives the
	// comparison instead of being rounded through float64 first.
	dec.UseNumber()

	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "", false, fmt.Errorf("rules: payload is not valid JSON: %w", err)
	}

	cur := doc
	for _, seg := range strings.Split(path, ".") {
		obj, isObj := cur.(map[string]any)
		if !isObj {
			return "", false, nil
		}
		next, present := obj[seg]
		if !present {
			return "", false, nil
		}
		cur = next
	}

	switch v := cur.(type) {
	case string:
		return v, true, nil
	case json.Number:
		return v.String(), true, nil
	case bool:
		return strconv.FormatBool(v), true, nil
	case nil:
		return "null", true, nil
	default:
		// Object or array: no textual form that is stable under key order.
		return "", false, nil
	}
}
