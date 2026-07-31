package rules_test

import (
	"strings"
	"testing"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/rules"
)

func TestRuleMatch(t *testing.T) {
	evt := func(topic, payload string) eventbus.Event {
		return eventbus.Event{ID: "e1", Topic: topic, Payload: []byte(payload)}
	}

	cases := []struct {
		name    string
		rule    rules.Rule
		evt     eventbus.Event
		want    bool
		wantErr bool
	}{
		// Topic matching must behave exactly like a bus subscription — these
		// three cases are the bus's three, restated here so a change to
		// eventbus.Matches that breaks rules is caught in this package too.
		{"exact topic", rules.Rule{Topic: "webhook.github"}, evt("webhook.github", "{}"), true, false},
		{"exact topic, different", rules.Rule{Topic: "webhook.github"}, evt("webhook.stripe", "{}"), false, false},
		{"prefix wildcard", rules.Rule{Topic: "webhook.*"}, evt("webhook.stripe.checkout", "{}"), true, false},
		{"prefix wildcard, prefix itself", rules.Rule{Topic: "webhook.*"}, evt("webhook", "{}"), true, false},
		{"match everything", rules.Rule{Topic: "*"}, evt("module.ai.completion_result", "{}"), true, false},
		{"wildcard does not cross prefix", rules.Rule{Topic: "webhook.*"}, evt("webhookish.thing", "{}"), false, false},

		// Field equality on top of the topic.
		{"field equal", rules.Rule{Topic: "*", Field: "action", Equals: "opened"},
			evt("webhook.github", `{"action":"opened"}`), true, false},
		{"field different", rules.Rule{Topic: "*", Field: "action", Equals: "opened"},
			evt("webhook.github", `{"action":"closed"}`), false, false},
		{"field absent", rules.Rule{Topic: "*", Field: "action", Equals: "opened"},
			evt("webhook.github", `{"other":"opened"}`), false, false},
		{"topic must match too", rules.Rule{Topic: "webhook.stripe", Field: "action", Equals: "opened"},
			evt("webhook.github", `{"action":"opened"}`), false, false},

		// Dotted paths.
		{"nested field", rules.Rule{Topic: "*", Field: "pull_request.state", Equals: "open"},
			evt("webhook.github", `{"pull_request":{"state":"open"}}`), true, false},
		{"nested field missing parent", rules.Rule{Topic: "*", Field: "pull_request.state", Equals: "open"},
			evt("webhook.github", `{"issue":{"state":"open"}}`), false, false},
		{"path through a scalar", rules.Rule{Topic: "*", Field: "action.state", Equals: "open"},
			evt("webhook.github", `{"action":"opened"}`), false, false},

		// Scalar rendering.
		{"number as literal text", rules.Rule{Topic: "*", Field: "chat_id", Equals: "123456789012345678"},
			evt("module.telegram.message_received", `{"chat_id":123456789012345678}`), true, false},
		{"number formatting is literal", rules.Rule{Topic: "*", Field: "n", Equals: "1"},
			evt("x", `{"n":1.0}`), false, false},
		{"bool", rules.Rule{Topic: "*", Field: "ok", Equals: "true"}, evt("x", `{"ok":true}`), true, false},
		{"null", rules.Rule{Topic: "*", Field: "v", Equals: "null"}, evt("x", `{"v":null}`), true, false},
		{"object never matches", rules.Rule{Topic: "*", Field: "v", Equals: `{"a":1}`},
			evt("x", `{"v":{"a":1}}`), false, false},
		{"array never matches", rules.Rule{Topic: "*", Field: "v", Equals: "[1]"}, evt("x", `{"v":[1]}`), false, false},

		// Payload edge cases.
		{"empty payload, no field condition", rules.Rule{Topic: "*"}, eventbus.Event{Topic: "x"}, true, false},
		{"empty payload with field condition", rules.Rule{Topic: "*", Field: "a", Equals: "b"}, eventbus.Event{Topic: "x"}, false, false},
		{"non-JSON payload with field condition", rules.Rule{Topic: "*", Field: "a", Equals: "b"},
			evt("x", "not json at all"), false, true},
		{"non-JSON payload, no field condition", rules.Rule{Topic: "*"}, evt("x", "not json at all"), true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.rule.Match(tc.evt)
			if tc.wantErr && err == nil {
				t.Fatalf("expected an error, got none")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Match = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRuleValidate(t *testing.T) {
	publish := rules.Action{Kind: rules.ActionPublish, Topic: "module.ai.completion_request"}
	notify := rules.Action{Kind: rules.ActionNotify, Module: "ai"}

	cases := []struct {
		name    string
		rule    rules.Rule
		wantErr string // substring; "" means valid
	}{
		{"minimal publish", rules.Rule{Topic: "webhook.*", Action: publish}, ""},
		{"minimal notify", rules.Rule{Topic: "webhook.*", Action: notify}, ""},
		{"with condition", rules.Rule{Topic: "webhook.*", Field: "action", Equals: "opened", Action: publish}, ""},
		{"no topic", rules.Rule{Action: publish}, "topic pattern is required"},
		{"blank topic", rules.Rule{Topic: "   ", Action: publish}, "topic pattern is required"},
		{"equals without field", rules.Rule{Topic: "*", Equals: "opened", Action: publish}, "without a field"},
		{"no action kind", rules.Rule{Topic: "*"}, "action kind is required"},
		{"unknown action kind", rules.Rule{Topic: "*", Action: rules.Action{Kind: "email"}}, "unknown action kind"},
		{"publish without topic", rules.Rule{Topic: "*", Action: rules.Action{Kind: rules.ActionPublish}}, "requires a topic"},
		{"publish to a pattern", rules.Rule{Topic: "*", Action: rules.Action{Kind: rules.ActionPublish, Topic: "module.*"}}, "literal topic"},
		{"notify without module", rules.Rule{Topic: "*", Action: rules.Action{Kind: rules.ActionNotify}}, "requires a module name"},
		// A field condition with an empty Equals is legal: it tests that the
		// field is present and equal to the empty string, which is a real
		// thing a payload can carry.
		{"field with empty equals", rules.Rule{Topic: "*", Field: "action", Action: publish}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.rule.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected valid, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected an error containing %q, got none", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err, tc.wantErr)
			}
		})
	}
}
