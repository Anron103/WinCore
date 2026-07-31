package workflows

import (
	"strings"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
)

func TestRequestAndResultTopics(t *testing.T) {
	if got, want := RequestTopic("discord", "send"), "module.discord.send_request"; got != want {
		t.Errorf("RequestTopic = %q, want %q", got, want)
	}
	if got, want := ResultTopic("ai", "completion"), "module.ai.completion_result"; got != want {
		t.Errorf("ResultTopic = %q, want %q", got, want)
	}

	// The composed topics have to be byte-identical to the ones the modules
	// themselves declare, because a step publishes on one and nothing checks it
	// against the module. These literals are copied from modules/*/payload.go
	// on purpose: if a module renames its topic, this fails rather than the
	// step silently going nowhere.
	for _, tc := range []struct{ module, action, want string }{
		{"discord", "send", "module.discord.send_request"},
		{"telegram", "send", "module.telegram.send_request"},
		{"obsidian", "write", "module.obsidian.write_request"},
		{"notepadpp", "write", "module.notepadpp.write_request"},
		{"ai", "completion", "module.ai.completion_request"},
	} {
		if got := RequestTopic(tc.module, tc.action); got != tc.want {
			t.Errorf("RequestTopic(%q, %q) = %q, want %q", tc.module, tc.action, got, tc.want)
		}
	}
	if got, want := ResultTopic("ai", "completion"), "module.ai.completion_result"; got != want {
		t.Errorf("the AI module's result topic = %q, want %q", got, want)
	}
}

func TestWorkflowValidate(t *testing.T) {
	ok := Workflow{
		Trigger: "webhook.*",
		Steps:   []Step{{ModuleID: "discord", Action: "send"}},
	}

	tests := []struct {
		name    string
		mutate  func(*Workflow)
		wantErr string // a substring; "" means it must validate
	}{
		{name: "minimal is valid"},
		{
			name:    "trigger required",
			mutate:  func(w *Workflow) { w.Trigger = "  " },
			wantErr: "trigger topic pattern is required",
		},
		{
			name:    "equals without a field",
			mutate:  func(w *Workflow) { w.TriggerEquals = "closed" },
			wantErr: "without a trigger_field",
		},
		{
			name:    "no steps",
			mutate:  func(w *Workflow) { w.Steps = nil },
			wantErr: "at least one step",
		},
		{
			name: "too many steps",
			mutate: func(w *Workflow) {
				w.Steps = make([]Step, MaxSteps+1)
				for i := range w.Steps {
					w.Steps[i] = Step{ModuleID: "discord", Action: "send"}
				}
			},
			wantErr: "more than the 32",
		},
		{
			name:    "module id required",
			mutate:  func(w *Workflow) { w.Steps[0].ModuleID = "" },
			wantErr: "module_id is required",
		},
		{
			name:    "a dot in the module id would redraw the namespace",
			mutate:  func(w *Workflow) { w.Steps[0].ModuleID = "discord.main" },
			wantErr: "is not usable",
		},
		{
			name:    "a wildcard in the action would make the topic a pattern",
			mutate:  func(w *Workflow) { w.Steps[0].Action = "se*nd" },
			wantErr: "is not usable",
		},
		{
			name:    "action required",
			mutate:  func(w *Workflow) { w.Steps[0].Action = "" },
			wantErr: "action is required",
		},
		{
			name:    "action already ending in _request",
			mutate:  func(w *Workflow) { w.Steps[0].Action = "send_request" },
			wantErr: "already ends in",
		},
		{
			name:    "result topic must not be a pattern",
			mutate:  func(w *Workflow) { w.Steps[0].ResultTopic = "module.ai.*" },
			wantErr: "must be a literal topic",
		},
		{
			name:    "result field without a result topic",
			mutate:  func(w *Workflow) { w.Steps[0].ResultField = "ok" },
			wantErr: "without a result_topic",
		},
		{
			name:    "correlation field without a result topic",
			mutate:  func(w *Workflow) { w.Steps[0].CorrelationField = "event_id" },
			wantErr: "without a result_topic",
		},
		{
			name: "failure value without a field",
			mutate: func(w *Workflow) {
				w.Steps[0].ResultTopic = "module.ai.completion_result"
				w.Steps[0].ResultFailureValue = "false"
			},
			wantErr: "without a result_field",
		},
		{
			name:    "negative timeout",
			mutate:  func(w *Workflow) { w.Steps[0].Timeout = -time.Second },
			wantErr: "must not be negative",
		},
		{
			name:    "timeout above the ceiling",
			mutate:  func(w *Workflow) { w.Steps[0].Timeout = MaxStepTimeout + time.Second },
			wantErr: "longer than the",
		},
		{
			name:    "unknown condition",
			mutate:  func(w *Workflow) { w.Steps[0].Condition = "maybe" },
			wantErr: "unknown condition",
		},
		{
			name:    "a condition on the first step is meaningless",
			mutate:  func(w *Workflow) { w.Steps[0].Condition = OnFailure },
			wantErr: "the first step has no previous step",
		},
		{
			name: "a condition on a later step is fine",
			mutate: func(w *Workflow) {
				w.Steps = append(w.Steps, Step{ModuleID: "obsidian", Action: "write", Condition: OnFailure})
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := ok
			w.Steps = append([]Step(nil), ok.Steps...)
			if tc.mutate != nil {
				tc.mutate(&w)
			}
			err := w.Validate()
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Validate() = %v, want nil", err)
			case tc.wantErr != "" && err == nil:
				t.Fatalf("Validate() = nil, want an error containing %q", tc.wantErr)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Fatalf("Validate() = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// TestValidateNamesTheStep matters because a workflow's error is read by
// somebody looking at a POST body with several steps in it. "step 2
// (module.obsidian.write_request)" tells them where to look; "invalid action"
// does not.
func TestValidateNamesTheStep(t *testing.T) {
	w := Workflow{
		Trigger: "webhook.*",
		Steps: []Step{
			{ModuleID: "discord", Action: "send"},
			{ModuleID: "obsidian", Action: "write", ResultTopic: "module.*"},
		},
	}
	err := w.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want an error")
	}
	if !strings.Contains(err.Error(), "step 2") {
		t.Errorf("error %q does not say which step", err)
	}
	if !strings.Contains(err.Error(), "module.obsidian.write_request") {
		t.Errorf("error %q does not name the step by its request topic", err)
	}

	// With a Name, that is what identifies it — an operator's own label beats a
	// topic they have to decode.
	w.Steps[1].Name = "write the note"
	if err := w.Validate(); err == nil || !strings.Contains(err.Error(), "write the note") {
		t.Errorf("error %v does not use the step's name", err)
	}
}

func TestNormalizeAppliesDefaults(t *testing.T) {
	w := Workflow{
		Trigger: "webhook.*",
		Steps: []Step{
			{ModuleID: "discord", Action: "send"},
			{ModuleID: "obsidian", Action: "write", Condition: Always, Timeout: time.Second},
		},
	}
	got := w.Normalize()

	if got.Steps[0].Condition != OnSuccess {
		t.Errorf("step 1 condition = %q, want %q", got.Steps[0].Condition, OnSuccess)
	}
	if got.Steps[0].Timeout != DefaultStepTimeout {
		t.Errorf("step 1 timeout = %s, want %s", got.Steps[0].Timeout, DefaultStepTimeout)
	}
	if got.Steps[1].Condition != Always {
		t.Errorf("step 2 condition = %q, want it left alone", got.Steps[1].Condition)
	}
	if got.Steps[1].Timeout != time.Second {
		t.Errorf("step 2 timeout = %s, want it left alone", got.Steps[1].Timeout)
	}

	// Normalize must not write through to the caller's slice: a store calls it
	// on the value it was handed, and mutating that would change a workflow the
	// caller still holds.
	if w.Steps[0].Condition != "" {
		t.Errorf("Normalize mutated the input: step 1 condition is now %q", w.Steps[0].Condition)
	}
}

// TestTriggerMatchingIsTheRuleMatcher is the check that this package did not
// grow a second topic matcher or a second field test. Both would drift; see the
// package comment and docs/ROADMAP.md part 3.
func TestTriggerMatchingIsTheRuleMatcher(t *testing.T) {
	w := Workflow{
		Trigger:       "webhook.*",
		TriggerField:  "action",
		TriggerEquals: "opened",
		Steps:         []Step{{ModuleID: "discord", Action: "send"}},
	}

	tests := []struct {
		name  string
		evt   eventbus.Event
		want  bool
		isErr bool
	}{
		{
			name: "topic and field both match",
			evt:  eventbus.Event{Topic: "webhook.github", Payload: []byte(`{"action":"opened"}`)},
			want: true,
		},
		{
			name: "topic matches under the prefix",
			evt:  eventbus.Event{Topic: "webhook.github.pull_request", Payload: []byte(`{"action":"opened"}`)},
			want: true,
		},
		{
			name: "field differs",
			evt:  eventbus.Event{Topic: "webhook.github", Payload: []byte(`{"action":"closed"}`)},
			want: false,
		},
		{
			name: "topic differs",
			evt:  eventbus.Event{Topic: "module.discord.message_received", Payload: []byte(`{"action":"opened"}`)},
			want: false,
		},
		{
			name:  "payload is not JSON, and the workflow asks about a field",
			evt:   eventbus.Event{Topic: "webhook.github", Payload: []byte(`not json`)},
			isErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := w.matches(tc.evt)
			if tc.isErr {
				if err == nil {
					t.Fatal("matches() error = nil, want one")
				}
				return
			}
			if err != nil {
				t.Fatalf("matches() error = %v", err)
			}
			if got != tc.want {
				t.Errorf("matches() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestShouldRun(t *testing.T) {
	for _, tc := range []struct {
		cond   Condition
		prevOK bool
		want   bool
	}{
		{OnSuccess, true, true},
		{OnSuccess, false, false},
		{OnFailure, true, false},
		{OnFailure, false, true},
		{Always, true, true},
		{Always, false, true},
		// The empty value behaves as OnSuccess, so an engine given an
		// un-normalized workflow does not silently run every step.
		{"", true, true},
		{"", false, false},
	} {
		if got := shouldRun(tc.cond, tc.prevOK); got != tc.want {
			t.Errorf("shouldRun(%q, prevOK=%v) = %v, want %v", tc.cond, tc.prevOK, got, tc.want)
		}
	}
}

func TestRunValidateAndNormalize(t *testing.T) {
	if err := (Run{Status: RunRunning}).Validate(); err == nil {
		t.Error("a run with no workflow_id validated")
	}
	if err := (Run{WorkflowID: "w1"}).Validate(); err == nil {
		t.Error("a run with no status validated")
	}
	if err := (Run{WorkflowID: "w1", Status: "sideways"}).Validate(); err == nil {
		t.Error("a run with an unknown status validated")
	}
	if err := (Run{WorkflowID: "w1", Status: RunRunning, Step: -1}).Validate(); err == nil {
		t.Error("a run with a negative step validated")
	}
	if err := (Run{WorkflowID: "w1", Status: RunRunning}).Validate(); err != nil {
		t.Errorf("a valid run did not validate: %v", err)
	}

	// The error is cleared on any non-failed status, so a run can never read
	// "running" while carrying the previous failure's reason.
	got := Run{WorkflowID: "w1", Status: RunRunning, Error: "last time"}.Normalize()
	if got.Error != "" {
		t.Errorf("Normalize left an error on a running run: %q", got.Error)
	}

	long := Run{WorkflowID: "w1", Status: RunFailed, Error: strings.Repeat("x", maxErrorBytes*2)}.Normalize()
	if len(long.Error) != maxErrorBytes {
		t.Errorf("Normalize left a %d-byte error, want it truncated to %d", len(long.Error), maxErrorBytes)
	}
}
