// Package workflows is NexusCore's multi-step orchestrator: the piece that
// turns one triggering event into an ordered sequence of module requests, where
// whether the next one happens depends on how the last one went.
//
// It sits on top of the rule engine's ground rather than beside it. A rule is
// one condition and one action, evaluated and forgotten; there is no memory
// between two rules and no way to say "…and only if that worked". A Workflow is
// exactly that missing thing: a trigger matched the same way a rule's is
// (eventbus.Matches, the Core's only topic matcher), then steps that run in
// order, each one deciding from the previous step's outcome whether to proceed.
//
// It invents no new way to talk to a module. A step names a module and an
// action and the engine publishes on "module.<module_id>.<action>_request" —
// the convention every module already implements for direct requests — and
// waits for the result topic the step names. That is the plan's constraint and
// it is the reason this package has no gRPC client, no module handle and no
// dependency on core/internal/module: a workflow step is an event, and Core
// already has one path for those.
//
// # On steps that produce no result event
//
// Only one module in this repo publishes a result: the AI module answers
// "module.ai.completion_request" with "module.ai.completion_result". Discord,
// Telegram, Obsidian and Notepad++ publish nothing back — see docs/ROADMAP.md
// part 1, "A write_request is still not acknowledged". A workflow that could
// only use modules with result topics could use one module, so Step.ResultTopic
// is **optional**:
//
//   - With a result topic, the step is *confirmed*: the engine waits for that
//     event, up to Step.Timeout, and the step's outcome is what the event said.
//   - Without one, the step is *fire-and-forget*: publishing the request is the
//     whole step, and it succeeds if the publish happened.
//
// The second kind is weaker and the weakness is worth stating plainly rather
// than hiding behind the word "succeeded": it means the request reached the
// bus, not that the module did anything with it. A module that is stopped, or
// that failed the write, produces exactly the same outcome as one that
// succeeded. StepResult.Confirmed records which kind of answer a step gave, so
// nothing downstream has to guess. When a module grows a result topic, the
// workflow that uses it gains real confirmation by adding one field — no engine
// change.
package workflows

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// TopicPrefix is the namespace every module request and result lives under. It
// is the same convention the modules themselves use (see modules/*/payload.go),
// stated once here because this package composes topics rather than receiving
// them.
const TopicPrefix = "module."

const (
	requestSuffix = "_request"
	resultSuffix  = "_result"
)

// RequestTopic returns the topic a request for this module and action is
// published on: "module.<moduleID>.<action>_request".
//
// The topic is *derived* rather than stored on the step, for the reason
// scheduler.TopicFor derives its own: a convention that a caller can quietly
// opt out of is a default, not a convention. It also means a step cannot
// address something that is not a module request — a stored topic could say
// "webhook.github", and a workflow that can publish anywhere is the rule engine
// with extra steps.
func RequestTopic(moduleID, action string) string {
	return TopicPrefix + moduleID + "." + action + requestSuffix
}

// ResultTopic returns the conventional result topic for a module and action:
// "module.<moduleID>.<action>_result".
//
// It is a helper, not a rule. Step.ResultTopic is stored, not derived, because
// unlike the request side the convention is not universally implemented — the
// AI module answers completion_request with completion_result, and four other
// modules answer nothing at all. Deriving it would mean every step claims a
// result topic, and a step waiting on a topic nothing publishes is a step that
// always times out. A workflow says what it expects; this composes the name for
// the common case.
func ResultTopic(moduleID, action string) string {
	return TopicPrefix + moduleID + "." + action + resultSuffix
}

// nameRE is the shape a module id and an action must have. It is deliberately
// module.ValidName's expression, copied rather than imported: this package must
// not depend on core/internal/module (a workflow step is an event, not a module
// handle), and the reason for the shape is this package's own — both halves are
// interpolated into a topic, so a dot would silently redraw the namespace and a
// "*" would turn the topic into a pattern. docs/KNOWN_BUGS.md KB-18 is the
// module-id version of the same argument.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// actionRE is nameRE plus the underscore. The action half of a topic already
// contains one in every module in this repo — "send_request",
// "completion_request", "write_request" — so refusing underscores would refuse
// the shape the convention is written in the moment anybody wants a two-word
// verb ("send_dm"). It is safe where a dot and a "*" are not: an underscore
// cannot add a topic segment and cannot turn a topic into a pattern, which are
// the only two things the character class is defending against.
var actionRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Condition says when a step runs, in terms of how the step before it ended.
type Condition string

const (
	// OnSuccess runs the step only if the previous step succeeded. It is the
	// default — an empty Condition means this — because it is what "and then"
	// means in every sequence anybody writes down, and because the alternative
	// default (always) would make the plan's own example ("the Obsidian write
	// only happening if the Discord notify succeeded") the special case.
	OnSuccess Condition = "on_success"

	// OnFailure runs the step only if the previous step failed. This is the
	// branch: a compensating step, an alert, a fallback module.
	OnFailure Condition = "on_failure"

	// Always runs the step regardless. For a final step that must happen either
	// way — the "tell someone what happened" step.
	Always Condition = "always"
)

// Conditions is every valid Condition. Exported so an error message can list
// the set without re-declaring it.
var Conditions = []Condition{OnSuccess, OnFailure, Always}

// Valid reports whether c is one of the three conditions. The empty string is
// not valid here; Normalize turns it into OnSuccess before anything checks.
func (c Condition) Valid() bool {
	switch c {
	case OnSuccess, OnFailure, Always:
		return true
	}
	return false
}

// Step is one module request in a workflow.
//
// There is no payload template, no field mapping and no expression language,
// and that boundary is deliberate. The rule engine carries a matched payload
// through unchanged because "the consumer expects the shape its own topic
// documents" (docs/ROADMAP.md part 3); a workflow step does the same with the
// triggering event's payload. A step that could *build* a payload would need a
// templating language, which is a second thing to specify, validate, version
// and get wrong — and the moment it exists, every workflow is a program. If a
// later plan wants it, it is an additive field here plus one function, not a
// change to what this does.
type Step struct {
	// Name is a human label for logs and for the run record. It is never
	// matched on and may be empty.
	Name string `json:"name,omitempty"`

	// ModuleID is the module this step asks. Required, and validated to the
	// same shape a module id has, because it is interpolated into the topic.
	ModuleID string `json:"module_id"`

	// Action is the verb half of the request topic: "send" produces
	// "module.<module_id>.send_request". Required, and validated for the same
	// reason ModuleID is.
	Action string `json:"action"`

	// ResultTopic, when non-empty, is the event the engine waits for before
	// deciding this step's outcome. Empty means fire-and-forget: the step
	// succeeds once the request is published. See the package comment for why
	// this is optional rather than required, and what the difference costs.
	//
	// It is a literal topic, not a pattern: the engine subscribes to it, and a
	// pattern would let one step consume another module's results.
	ResultTopic string `json:"result_topic,omitempty"`

	// CorrelationField is the JSON field in the result payload that carries the
	// id of the request it answers. Empty means DefaultCorrelationField
	// ("event_id"), which is the convention the AI module already implements
	// and the one proto/README.md states: a result always echoes the
	// Core-assigned id of the request event, so a publisher can correlate even
	// when it supplied no id of its own.
	//
	// This matters more than it looks. Two runs of the same workflow, or two
	// different workflows both asking the same module, wait on the *same*
	// result topic at the same time; without correlation the first result to
	// arrive is taken by whichever run is listening, and a workflow can branch
	// on another workflow's answer. Matching on the request event's id is what
	// makes "the corresponding result event" mean what it says.
	//
	// Set it to CorrelateAny for a module whose result carries no correlation
	// key at all. That is explicitly unsafe with concurrent runs and is spelled
	// as a deliberate opt-out rather than as the default for exactly that
	// reason.
	CorrelationField string `json:"correlation_field,omitempty"`

	// ResultField and ResultFailureValue, when both set, decide success from
	// the result event's payload: the step *fails* if the JSON value at
	// ResultField equals ResultFailureValue. With ResultField empty, any event
	// on ResultTopic is a success — arriving at all is the answer.
	//
	// Stated as "which value means failure" rather than "which means success"
	// on purpose. A result payload this build has never seen — a field a module
	// adds later, a value from a newer version — should not be read as failure
	// and stop a workflow that was working; the unknown case fails *open* here,
	// which is the opposite of the choice sync.Scope makes and right for the
	// opposite reason. There, an unrecognized scope shipping data is a leak;
	// here, an unrecognized result halting a chain is an outage.
	//
	// The path is dotted and the comparison is textual, both exactly as
	// rules.Rule.Field/Equals define them — this calls the same matcher, so a
	// field test means one thing in this system.
	ResultField        string `json:"result_field,omitempty"`
	ResultFailureValue string `json:"result_failure_value,omitempty"`

	// Timeout bounds the wait for ResultTopic. Zero means DefaultStepTimeout.
	// It is ignored by a fire-and-forget step, which waits for nothing.
	//
	// This is the plan's fourth constraint made concrete: a module that is
	// stopped or unresponsive is a *failed step*, not a hang. There is no way
	// to wait forever, and that is not configurable — an unbounded wait is a
	// workflow run that never ends and a goroutine that never exits.
	Timeout time.Duration `json:"timeout,omitempty"`

	// Condition is when this step runs, given the previous step's outcome.
	// Empty means OnSuccess. It is ignored for the first step, which has no
	// previous outcome to consult.
	Condition Condition `json:"condition,omitempty"`
}

// DefaultCorrelationField is the result-payload field a step matches its
// request's event id against when Step.CorrelationField is empty. It is
// "event_id" because that is what the one module in this repo that publishes
// results actually sends (modules/ai/payload.go, completionResult.EventID) and
// what any module adding a result topic is told to send.
const DefaultCorrelationField = "event_id"

// CorrelateAny disables correlation for a step: the first event on the result
// topic is taken as this step's answer.
//
// It exists because a module may publish a result that carries no id at all,
// and a step that can never match is worse than one that matches loosely. It is
// a sentinel rather than "leave the field empty" so that the unsafe choice is
// something an operator typed on purpose — empty means the default, which is
// the safe one.
const CorrelateAny = "-"

// DefaultStepTimeout is how long a confirmed step waits for its result event
// before failing.
//
// 30 seconds because the one real result topic in this repo is the AI module's,
// and a completion against a live provider takes seconds — long enough that a
// couple would be a bug, short enough that a stopped module is noticed within
// one step rather than being indistinguishable from a slow one. A workflow that
// legitimately needs longer says so per step.
const DefaultStepTimeout = 30 * time.Second

// MaxStepTimeout caps Step.Timeout. A step is allowed to be slow; it is not
// allowed to pin a goroutine and an in-progress run record for an afternoon,
// which is what an unbounded value amounts to on a system whose whole point is
// that a stuck workflow blocks nothing.
const MaxStepTimeout = 10 * time.Minute

// MaxSteps caps how many steps one workflow may have. A workflow is
// configuration written by an operator — a handful of steps — and the cap
// exists so that a run's worst-case duration is bounded by something other than
// hope: MaxSteps × MaxStepTimeout.
const MaxSteps = 32

// Workflow is one trigger plus an ordered sequence of steps.
//
// Branching is expressed by each step's Condition rather than by a graph, and
// that is the whole shape decision. The plan says "ordered (or branching)"; a
// general graph needs node ids, edges, a cycle check and a way to talk about
// joins, and none of the workflows this exists for — "notify, and if that
// worked, write a note" — are anything but a line with the occasional
// alternative. A list with per-step conditions expresses every one of them and
// cannot contain a cycle by construction, which means the step-count cap is a
// real bound on a run rather than a guess.
type Workflow struct {
	// ID is assigned by the Store on create.
	ID string `json:"id"`

	// Name is a human label. It is never matched on and may be empty — unlike
	// scheduler.Schedule.Name, which becomes a topic; nothing here is
	// interpolated into anything.
	Name string `json:"name,omitempty"`

	// Trigger is the topic pattern that starts a run, matched with
	// eventbus.Matches — the same matcher the bus uses for delivery and the
	// rule engine uses for conditions. Required.
	Trigger string `json:"trigger"`

	// TriggerField and TriggerEquals are the optional payload test on the
	// triggering event, with exactly rules.Rule's semantics: a dotted path and
	// a textual comparison. They exist so a workflow can be triggered by "a
	// push to main" rather than "a push", without a rule in between whose only
	// job is to narrow and republish.
	TriggerField  string `json:"trigger_field,omitempty"`
	TriggerEquals string `json:"trigger_equals,omitempty"`

	// Steps run in order. At least one is required — a workflow with no steps
	// is a subscription that does nothing.
	Steps []Step `json:"steps"`

	// Enabled is checked when the workflow set is loaded. A disabled workflow
	// stays in the store and gets no trigger, the same bargain rules.Rule and
	// scheduler.Schedule offer.
	Enabled bool `json:"enabled"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Normalize returns w with this package's defaults applied: every step's empty
// Condition becomes OnSuccess and every zero Timeout becomes
// DefaultStepTimeout.
//
// Stores call it on write so that both backends apply one rule written once —
// the reason tasks.Task.Normalize exists — and so a workflow read back says
// what it will actually do rather than leaving a reader to know the defaults.
func (w Workflow) Normalize() Workflow {
	if len(w.Steps) == 0 {
		return w
	}
	steps := make([]Step, len(w.Steps))
	copy(steps, w.Steps)
	for i := range steps {
		if steps[i].Condition == "" {
			steps[i].Condition = OnSuccess
		}
		if steps[i].Timeout <= 0 {
			steps[i].Timeout = DefaultStepTimeout
		}
	}
	w.Steps = steps
	return w
}

// Validate reports whether w is well-formed. Stores call it on create and
// update, so a workflow that could never run — or that would run into nowhere —
// is refused at the point it is written rather than skipped on every event for
// the rest of the process's life. That is the contract rules.Rule.Validate,
// scheduler.Schedule.Validate and tasks.Task.Validate all have.
func (w Workflow) Validate() error {
	if strings.TrimSpace(w.Trigger) == "" {
		return fmt.Errorf("workflows: trigger topic pattern is required")
	}
	if w.TriggerField == "" && w.TriggerEquals != "" {
		return fmt.Errorf(
			"workflows: trigger_equals %q was given without a trigger_field to compare it against",
			w.TriggerEquals)
	}
	if len(w.Steps) == 0 {
		return fmt.Errorf("workflows: a workflow needs at least one step")
	}
	if len(w.Steps) > MaxSteps {
		return fmt.Errorf("workflows: %d steps is more than the %d a workflow may have",
			len(w.Steps), MaxSteps)
	}
	for i, s := range w.Steps {
		if err := s.validate(); err != nil {
			return fmt.Errorf("workflows: step %d (%s): %w", i+1, stepLabel(s, i), err)
		}
		// The first step's condition is never consulted — there is no previous
		// outcome — so anything other than the default is a workflow that does
		// not do what it says. Refusing it is cheaper than the alternative,
		// which is an operator writing "on_failure" on step 1 and waiting for a
		// run that never explains why it started anyway.
		if i == 0 && s.Condition != "" && s.Condition != OnSuccess {
			return fmt.Errorf(
				"workflows: step 1 (%s) has condition %q, but the first step has no previous "+
					"step to have succeeded or failed; only %q (the default) is meaningful there",
				stepLabel(s, i), s.Condition, OnSuccess)
		}
	}
	return nil
}

func (s Step) validate() error {
	if strings.TrimSpace(s.ModuleID) == "" {
		return fmt.Errorf("module_id is required")
	}
	if !nameRE.MatchString(s.ModuleID) {
		return fmt.Errorf(
			"module_id %q is not usable: it must be 1-64 characters of lowercase letters, "+
				"digits and hyphens, starting with a letter. It becomes part of the request "+
				"topic (%s), so a dot or a wildcard in it would change what that topic means",
			s.ModuleID, RequestTopic(s.ModuleID, orPlaceholder(s.Action)))
	}
	if strings.TrimSpace(s.Action) == "" {
		return fmt.Errorf("action is required (it is the verb in %s)",
			RequestTopic(s.ModuleID, "<action>"))
	}
	// Checked before the character class, because "send_request" passes the
	// character class and this is the more useful thing to be told about it.
	// It would produce "module.discord.send_request_request", which is nobody's
	// intent and is the single easiest mistake to make here: the topics are
	// what an operator has seen in the docs, and the action is only the first
	// half of one.
	if strings.HasSuffix(s.Action, requestSuffix) {
		return fmt.Errorf(
			"action %q already ends in %q, which would produce the topic %s — the action is "+
				"the verb alone (%q, not %q)",
			s.Action, requestSuffix, RequestTopic(s.ModuleID, s.Action),
			strings.TrimSuffix(s.Action, requestSuffix), s.Action)
	}
	if !actionRE.MatchString(s.Action) {
		return fmt.Errorf(
			"action %q is not usable: it must be 1-64 characters of lowercase letters, "+
				"digits, hyphens and underscores, starting with a letter. It becomes part of "+
				"the request topic (%s), so a dot or a wildcard in it would change what that "+
				"topic means",
			s.Action, RequestTopic(s.ModuleID, s.Action))
	}
	if s.ResultTopic != "" {
		if strings.Contains(s.ResultTopic, "*") {
			return fmt.Errorf(
				"result_topic %q must be a literal topic, not a pattern — the step subscribes "+
					"to it, and a pattern would let this step consume another step's results",
				s.ResultTopic)
		}
	}
	if s.ResultTopic == "" && s.CorrelationField != "" {
		return fmt.Errorf(
			"correlation_field %q was given without a result_topic; a step that waits for "+
				"nothing has nothing to correlate", s.CorrelationField)
	}
	if s.ResultTopic == "" && (s.ResultField != "" || s.ResultFailureValue != "") {
		return fmt.Errorf(
			"result_field/result_failure_value were given without a result_topic; with no " +
				"result to wait for there is no payload to test, and the step succeeds as soon " +
				"as its request is published")
	}
	if s.ResultField == "" && s.ResultFailureValue != "" {
		return fmt.Errorf(
			"result_failure_value %q was given without a result_field to compare it against",
			s.ResultFailureValue)
	}
	if s.Timeout < 0 {
		return fmt.Errorf("timeout must not be negative, got %s", s.Timeout)
	}
	if s.Timeout > MaxStepTimeout {
		return fmt.Errorf("timeout %s is longer than the %s a step may wait", s.Timeout, MaxStepTimeout)
	}
	if s.Condition != "" && !s.Condition.Valid() {
		return fmt.Errorf("unknown condition %q (want one of %s)", s.Condition, conditionList())
	}
	return nil
}

// stepLabel is how a step is named in an error: its Name when it has one,
// otherwise the request topic it would publish on, which is the thing an
// operator actually recognizes.
func stepLabel(s Step, i int) string {
	if strings.TrimSpace(s.Name) != "" {
		return s.Name
	}
	if s.ModuleID != "" && s.Action != "" {
		return RequestTopic(s.ModuleID, s.Action)
	}
	return fmt.Sprintf("unnamed step %d", i+1)
}

func orPlaceholder(action string) string {
	if action == "" {
		return "<action>"
	}
	return action
}

func conditionList() string {
	out := make([]string, 0, len(Conditions))
	for _, c := range Conditions {
		out = append(out, string(c))
	}
	return strings.Join(out, ", ")
}
