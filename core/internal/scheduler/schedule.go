package scheduler

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// TopicPrefix and topicSuffix bracket every topic this package publishes on.
// The prefix is exported because it is what a subscriber — or a rule — wants:
// "scheduler.*" is every schedule, and it means the same thing here as it does
// on the bus, because eventbus.Matches is what evaluates it.
const TopicPrefix = "scheduler."

const topicSuffix = ".fired"

// TopicFor returns the topic a schedule of this name fires on:
// "scheduler.<name>.fired".
//
// The topic is *derived* from the name rather than stored beside it. The plan
// lists "a topic to publish on firing" among a schedule's minimum fields and
// then states the convention; those are one requirement, and deriving it is
// what makes the convention a convention instead of a default someone can
// quietly opt out of. The practical payoff is that an operator who knows a
// schedule is called "nightly-summary" can write the rule that answers it
// without looking anything up, and two schedules can never contend for one
// topic.
func TopicFor(name string) string { return TopicPrefix + name + topicSuffix }

// nameRE is the same shape as module.ValidName's, and for the same reason: the
// name is interpolated into a topic, so a dot in it would silently redraw the
// namespace ("scheduler.a.b.fired" is indistinguishable from a schedule named
// "a" firing under a sub-topic) and a "*" would make the topic a pattern.
// docs/KNOWN_BUGS.md KB-18 is the module-id version of this.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// specParser is the cron dialect this package accepts, used by both Validate
// and the Scheduler so that a schedule which validated is a schedule that will
// run. Two parsers would be two dialects the moment either was configured
// differently — the same argument that leaves exactly one topic matcher in the
// Core (eventbus.Matches).
//
// It is the standard five-field dialect (minute hour day-of-month month
// day-of-week) plus the "@" descriptors, which is what an operator who has
// written a crontab already knows. Seconds are deliberately not a sixth field:
// adding one changes what every five-field expression means, and "@every 30s"
// already covers sub-minute triggers without that ambiguity.
var specParser = cron.NewParser(
	cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

// Schedule is one time-based trigger: a name, a cron expression, and whether
// it is switched on. It has no action — a schedule's only effect is the event
// it publishes, and what happens next is a rule's business or a module's
// subscription. That is the constraint the whole package is built to keep: the
// Scheduler never calls into a module.
type Schedule struct {
	// ID is assigned by the Store on create.
	ID string `json:"id"`

	// Name identifies the schedule *and* names its topic, which is why it is
	// validated rather than free text: TopicFor interpolates it. Required.
	Name string `json:"name"`

	// Cron is when it fires, in the dialect specParser accepts — five fields
	// ("0 7 * * *" is 07:00 every day) or a descriptor ("@daily",
	// "@every 90m"). Required.
	//
	// It is evaluated in the Scheduler's location (Config.Location, default
	// time.Local), so "every morning at 07:00" means the operator's morning.
	// A schedule that needs its own zone says so inline, which the parser
	// understands: "CRON_TZ=Europe/Prague 0 7 * * *".
	Cron string `json:"cron"`

	// Enabled is checked when the rule set is loaded. A disabled schedule
	// stays in the store and gets no timer — switching one off should not mean
	// deleting it and retyping the expression later, which is the same bargain
	// rules.Rule.Enabled offers.
	Enabled bool `json:"enabled"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Topic is the topic this schedule publishes on when it fires.
func (s Schedule) Topic() string { return TopicFor(s.Name) }

// Validate reports whether s is well-formed. Stores call it on create and
// update, so an expression that could never fire is refused at the point it is
// written rather than logged once per reload for the rest of the process's
// life.
func (s Schedule) Validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("scheduler: name is required")
	}
	if !nameRE.MatchString(s.Name) {
		return fmt.Errorf(
			"scheduler: name %q is not usable: it must be 1-64 characters of lowercase "+
				"letters, digits and hyphens, starting with a letter. The name becomes the "+
				"event topic (%s), so a dot or a wildcard in it would change what that "+
				"topic means", s.Name, TopicFor(s.Name))
	}
	if strings.TrimSpace(s.Cron) == "" {
		return fmt.Errorf("scheduler: schedule %q has no cron expression", s.Name)
	}
	if _, err := specParser.Parse(s.Cron); err != nil {
		return fmt.Errorf(
			"scheduler: schedule %q has an unusable cron expression %q: %w "+
				"(five fields — minute hour day-of-month month day-of-week — or a "+
				"descriptor such as \"@daily\" or \"@every 90m\")", s.Name, s.Cron, err)
	}
	// The parser accepts a sub-second "@every" and silently rounds it up to one
	// second, so an expression that asks for 100ms parses cleanly and then
	// fires ten times slower than it says. Refusing it here is the same call
	// this system makes for NEXUSCORE_RULES_ENABLED=yes: a setting that does
	// not mean what it says is worse than one that is rejected.
	if d, ok := everyDuration(s.Cron); ok && d < MinInterval {
		return fmt.Errorf(
			"scheduler: schedule %q asks to fire every %s, but %s is the shortest "+
				"interval supported — anything below it is rounded up, so this would "+
				"quietly fire every %s instead", s.Name, d, MinInterval, MinInterval)
	}
	return nil
}

// MinInterval is the shortest "@every" this package accepts. It is the cron
// library's own floor, surfaced rather than worked around: nothing here needs
// sub-second triggers, and a scheduler firing more often than once a second is
// a loop with extra steps.
const MinInterval = time.Second

// everyDuration reports the duration in an "@every <duration>" expression, and
// whether the expression was one. It mirrors the parser's own handling of a
// leading timezone prefix so that "CRON_TZ=UTC @every 100ms" is caught too.
func everyDuration(spec string) (time.Duration, bool) {
	spec = strings.TrimSpace(spec)
	if strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=") {
		i := strings.Index(spec, " ")
		if i < 0 {
			return 0, false
		}
		spec = strings.TrimSpace(spec[i+1:])
	}
	rest, ok := strings.CutPrefix(spec, "@every ")
	if !ok {
		return 0, false
	}
	d, err := time.ParseDuration(strings.TrimSpace(rest))
	if err != nil {
		return 0, false // specParser.Parse reports this one
	}
	return d, true
}
