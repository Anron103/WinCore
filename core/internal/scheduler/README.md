# scheduler — time-based triggers

The one event source in the Core that is not downstream of something arriving.
Everything else fires because a webhook came in, a module observed something,
or a rule matched one of those. A schedule fires because a clock said so.

```
cron entry ──fires──▶ eventbus.Publish("scheduler.<name>.fired") ──▶ rules / a module's subscription
                                     └──▶ store.SaveEvent
```

It is Core code rather than a module for the same reason the rule engine is: a
module may publish only into its own `module.<its id>.` namespace, so no module
could own a topic that other components are meant to react to.

## Cron, not a fixed-interval ticker

The plan left this open and asked for the decision to be written down. **This
package takes cron expressions**, parsed by `github.com/robfig/cron/v3`.

The deciding argument is the plan's own example — *"publish a summary event
every morning at a fixed time"*. A fixed-interval ticker cannot express that.
`24h` from process start means 07:00 only until the first restart, after which
the schedule silently moves to whenever the Core happened to come back up. A
"daily summary" that arrives at 03:12 because of a deploy is not a daily
summary, and no amount of interval arithmetic fixes it, because the thing being
described is a wall-clock time and an interval is not one.

Three supporting reasons:

- **`@every` gives the interval case back for free.** `@every 90m` and
  `@every 30s` are part of the dialect, so choosing cron does not mean giving
  up "fire every N". Fixed-interval would have meant giving up wall-clock
  times. The choice is not symmetric.
- **The syntax is not ours.** Anyone who has written a crontab already knows
  what `0 7 * * 1-5` means, and gets month-ends, day-of-week and DST handling
  that a hand-rolled parser would have to earn one bug at a time.
- **The dependency is small and self-contained.** `robfig/cron/v3` has zero
  third-party dependencies of its own, so it adds one module to `core/go.mod`
  and nothing transitively. `core/go.mod` already carries gRPC and go-keyring;
  the invariant this repo actually holds is that **pgstore**'s driver stays out
  of the base Core (see `docs/ARCHITECTURE.md`, "About pgstore"), not that Core
  has no dependencies at all.

What it costs, stated plainly: one more thing to keep updated, and a cron
dialect that is now part of this system's public surface — an operator's
expression is stored in a database and has to keep meaning the same thing.

### The dialect

Standard **five fields** — minute, hour, day-of-month, month, day-of-week —
plus the `@` descriptors. Seconds are deliberately *not* a sixth field: adding
one silently changes what every five-field expression means, and `@every 30s`
already covers sub-minute triggers without that ambiguity.

```
0 7 * * *              07:00 every day
*/15 * * * *           every quarter hour
0 9 * * 1-5            09:00 on weekdays
@daily                 midnight
@every 90m             every 90 minutes from start-up
CRON_TZ=Europe/Prague 0 7 * * *
                       07:00 Prague time, whatever the Core's zone is
```

**One second is the floor.** `robfig/cron` silently rounds a sub-second
`@every` up — `@every 100ms` parses cleanly and then fires once a second, ten
times slower than it says. `Validate` refuses anything below `MinInterval`
rather than let the expression mean something other than what it reads,
which is the same call this system makes for `NEXUSCORE_RULES_ENABLED=yes`.
Nothing here needs sub-second triggers; a scheduler firing more often than
once a second is a loop with extra steps.

Expressions are evaluated in `Config.Location` (default `time.Local`, set from
`NEXUSCORE_SCHEDULER_TIMEZONE`) because an operator who writes `0 7 * * *`
means their own seven o'clock. A single schedule that needs a different zone
says so inline with `CRON_TZ=`.

## The topic is derived, not stored

A schedule fires on `scheduler.<name>.fired`, and that topic is computed from
the name (`TopicFor`) rather than being a field somebody fills in.

The plan lists "a topic to publish on firing" among a schedule's minimum
fields and then states the convention. Those are one requirement, and deriving
the topic is what makes the convention a convention instead of a default that
can be quietly opted out of. The payoff: an operator who knows a schedule is
called `nightly-summary` can write the rule that answers it without looking
anything up, and two schedules can never contend for the same topic.

The cost is that the name is load-bearing, so it is validated the way a module
id is (`docs/KNOWN_BUGS.md` KB-18): 1–64 characters of lowercase letters,
digits and hyphens, starting with a letter. A dot would redraw the namespace; a
`*` would turn the topic into a pattern.

## What a fired event looks like

```json
{
  "id": "9f2c…",
  "topic": "scheduler.nightly-summary.fired",
  "source": "scheduler",
  "payload": {
    "schedule": "nightly-summary",
    "schedule_id": "…",
    "cron": "0 7 * * *",
    "fired_at": "2026-07-31T07:00:00.001234Z"
  },
  "created_at": "2026-07-31T07:00:00.001234Z"
}
```

The payload is small on purpose. A schedule carries no operator-supplied body:
a trigger that could also supply arbitrary content is two features, and the
second one belongs to whatever reacts to the event. What is here is only what a
consumer cannot reconstruct from the topic — the id, the expression, and the
firing time as the Scheduler saw it.

## Reload restarts one timer, not all of them

`Reload(ctx)` re-reads the store and applies the *difference*. A schedule whose
name and expression are unchanged keeps the cron entry it already had.

Rebuilding everything would be correct and would also reset every schedule's
phase: a daily schedule reloaded at 06:59 would wait another 24 hours, and a
Core whose schedules are reloaded on any write would have daily schedules that
never fire at all. The comparison is on name and expression only — an update
that merely bumps `updated_at` must not cost a schedule its next firing.

As with the rule engine, the explicit call is the mechanism and
`NEXUSCORE_SCHEDULER_RELOAD_INTERVAL` is the fallback for deployments where
schedules are written straight into Postgres with nothing in-process to call
`Reload`.

## What it will not do

- **It does not call into a module.** Its whole effect is one event. What
  happens next is a rule's business or a module's own subscription — which is
  what keeps a time trigger from becoming a second, weaker orchestrator beside
  the rule engine.
- **A schedule has no action and no condition.** Those are `rules.Rule`, and
  chaining a schedule to a rule is the intended composition, not a workaround.
- **One schedule cannot take the others down.** `fire` recovers from a panic
  and counts it; cron runs each job on its own goroutine, so a slow one delays
  only itself. A store write that fails is logged — the event still reached the
  bus, because `Bus.Publish` neither blocks nor fails.
- **`memstore` loses schedules on restart**, exactly as it loses rules. A
  schedule is configuration, not history, so in practice this is a Postgres
  feature; that is the memstore bargain, not a scheduler-specific one.

## Files

| File | Holds |
| --- | --- |
| `schedule.go` | the `Schedule` type, `Validate`, `TopicFor`, and the one cron parser |
| `store.go` | `scheduler.Store` (`Create/List/Update/DeleteSchedule`) and `ErrNotFound` |
| `scheduler.go` | `Scheduler`, `Config`, `EventSaver`, `Reload`, `Stop`, `Stats`, `Entries` |

Persistence is `memstore/schedules.go` and `pgstore/schedules.go`; the table is
`deploy/migrations/0004_schedules.sql`. The end-to-end proof is
`core/cmd/schedulercheck` (autotest.sh step 12).
