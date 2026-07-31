package scheduler

import (
	"strings"
	"testing"

	"nexuscore/core/internal/eventbus"
)

func TestTopicFor(t *testing.T) {
	if got, want := TopicFor("nightly-summary"), "scheduler.nightly-summary.fired"; got != want {
		t.Fatalf("TopicFor = %q; want %q", got, want)
	}
	// The convention exists so a rule can address a schedule. Both the
	// catch-all and the exact topic must match the way the bus matches them,
	// because it is the bus's matcher that will evaluate a rule's pattern.
	topic := Schedule{Name: "nightly-summary"}.Topic()
	for _, pattern := range []string{"*", "scheduler.*", "scheduler.nightly-summary.fired"} {
		if !eventbus.Matches(pattern, topic) {
			t.Fatalf("pattern %q does not match a fired schedule's topic %q", pattern, topic)
		}
	}
	// And a schedule must not be reachable by another schedule's pattern.
	if eventbus.Matches(TopicFor("other"), topic) {
		t.Fatalf("topic %q matched another schedule's topic", topic)
	}
}

func TestScheduleValidate(t *testing.T) {
	tests := []struct {
		name string
		sc   Schedule
		ok   bool
		want string // substring of the error, when not ok
	}{
		{name: "five fields", sc: Schedule{Name: "nightly", Cron: "0 7 * * *"}, ok: true},
		{name: "range and step", sc: Schedule{Name: "weekdays", Cron: "*/15 9-17 * * 1-5"}, ok: true},
		{name: "descriptor", sc: Schedule{Name: "hourly", Cron: "@hourly"}, ok: true},
		{name: "every duration", sc: Schedule{Name: "poll", Cron: "@every 90m"}, ok: true},
		{name: "sub-minute via every", sc: Schedule{Name: "fast", Cron: "@every 30s"}, ok: true},
		{name: "at the interval floor", sc: Schedule{Name: "floor", Cron: "@every 1s"}, ok: true},
		{name: "inline timezone", sc: Schedule{Name: "prague", Cron: "CRON_TZ=Europe/Prague 0 7 * * *"}, ok: true},
		{name: "hyphens and digits", sc: Schedule{Name: "s3-backup-2", Cron: "@daily"}, ok: true},

		{name: "no name", sc: Schedule{Cron: "@daily"}, want: "name is required"},
		{name: "blank name", sc: Schedule{Name: "   ", Cron: "@daily"}, want: "name is required"},
		{name: "no cron", sc: Schedule{Name: "nightly"}, want: "no cron expression"},
		{name: "blank cron", sc: Schedule{Name: "nightly", Cron: "  "}, want: "no cron expression"},
		{name: "unparseable cron", sc: Schedule{Name: "nightly", Cron: "every morning"}, want: "unusable cron expression"},
		{name: "minute out of range", sc: Schedule{Name: "nightly", Cron: "61 * * * *"}, want: "unusable cron expression"},
		{name: "six fields is not seconds", sc: Schedule{Name: "nightly", Cron: "0 0 7 * * *"}, want: "unusable cron expression"},

		// The parser rounds a sub-second "@every" up to one second instead of
		// refusing it, so an expression asking for 100ms would parse cleanly
		// and then fire ten times slower than it says.
		{name: "sub-second every", sc: Schedule{Name: "toofast", Cron: "@every 100ms"}, want: "shortest interval supported"},
		{name: "sub-second every with a zone", sc: Schedule{Name: "toofast", Cron: "CRON_TZ=UTC @every 250ms"}, want: "shortest interval supported"},

		// The name is interpolated into a topic, so the characters that would
		// change what that topic means are refused. Same reasoning as
		// module.ValidName (docs/KNOWN_BUGS.md KB-18).
		{name: "dot in name", sc: Schedule{Name: "nightly.summary", Cron: "@daily"}, want: "not usable"},
		{name: "wildcard in name", sc: Schedule{Name: "night*", Cron: "@daily"}, want: "not usable"},
		{name: "uppercase in name", sc: Schedule{Name: "Nightly", Cron: "@daily"}, want: "not usable"},
		{name: "space in name", sc: Schedule{Name: "night ly", Cron: "@daily"}, want: "not usable"},
		{name: "leading digit", sc: Schedule{Name: "2nightly", Cron: "@daily"}, want: "not usable"},
		{name: "too long", sc: Schedule{Name: "a" + strings.Repeat("b", 64), Cron: "@daily"}, want: "not usable"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.sc.Validate()
			if tt.ok {
				if err != nil {
					t.Fatalf("Validate(%+v) = %v; want nil", tt.sc, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate(%+v) = nil; want an error mentioning %q", tt.sc, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate error = %q; want it to mention %q", err, tt.want)
			}
		})
	}
}

// TestValidateAndSchedulerAgree is the property that makes one parser worth
// having: anything Validate accepts, the cron this package runs must also
// accept. Two parsers would be two dialects the first time either was
// configured differently.
func TestValidateAndSchedulerAgree(t *testing.T) {
	for _, expr := range []string{
		"0 7 * * *", "*/15 9-17 * * 1-5", "@hourly", "@daily", "@weekly",
		"@every 90m", "@every 1s", "CRON_TZ=Europe/Prague 0 7 * * *",
		"0 0 1 1 *", "5,10,15 * * * *",
	} {
		sc := Schedule{Name: "probe", Cron: expr}
		if err := sc.Validate(); err != nil {
			t.Fatalf("Validate rejected %q: %v", expr, err)
		}
		if _, err := specParser.Parse(expr); err != nil {
			t.Fatalf("the scheduler's parser rejected %q, which Validate accepted: %v", expr, err)
		}
	}
}
