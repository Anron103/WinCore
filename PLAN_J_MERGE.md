# Plan J — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 4. Kept for history; not maintained.

Forward-looking notes from merging Plan J (the scheduler). The factual record —
what it added, the files, the schedule shape, the env vars, how to run and
verify it — lives in `mention.md` / `docs/REFERENCE.md`. Defects live in
`docs/KNOWN_BUGS.md`. This file is only the things worth acting on in a later
plan.

Plan J blocks nothing directly, but Part N (the chained rule/schedule/workflow
demo) wants it, and Part N is the plan most of this file is addressed to.

## Resolved — do not re-litigate

- **Cron, not a fixed-interval ticker. The plan left this open; it is now
  closed.** The deciding argument is the plan's own Scope — *"publish a summary
  event every morning at a fixed time"* — which an interval cannot express: 24h
  from process start means 07:00 only until the first restart, after which the
  schedule silently moves to whenever the Core came back up. `@every 90m` gives
  the interval case back for free, so the choice was never symmetric. Do not
  "simplify" this back to a ticker; the wall-clock case is the one the feature
  exists for.

- **`robfig/cron/v3` is a deliberate dependency, and it is the right kind.** It
  has zero third-party dependencies of its own, so it adds one line to
  `core/go.mod` and nothing transitively. The invariant this repo actually
  holds is that **pgstore's driver** stays out of the base Core
  (`docs/ARCHITECTURE.md`, "About pgstore"), not that Core has no dependencies
  — it already carries gRPC and go-keyring. A hand-rolled parser was considered
  and rejected: DST and month-end are where cron parsers are subtly wrong, and
  being subtly wrong about "did the nightly job run" is the worst failure this
  component has.

- **Five fields, not six. No seconds column.** Adding one silently changes what
  every five-field expression means, and `@every 30s` covers sub-minute
  triggers without that ambiguity. If a later plan wants seconds, it is a new
  dialect and therefore a migration, not a parser flag.

- **The topic is derived from the name, not stored.** `scheduler.<name>.fired`
  is computed by `TopicFor`. The plan lists "a topic to publish on firing"
  among the minimum fields *and* states the convention; those are one
  requirement, and deriving it is what makes the convention a convention rather
  than a default someone can opt out of. The consequence is that the name is
  load-bearing and validated exactly the way a module id is (**KB-18**):
  lowercase letters, digits and hyphens. Do not add a free-form topic column
  later — two schedules able to contend for one topic is the thing this
  prevents.

- **A schedule has no action, no condition and no operator-supplied payload.**
  Its entire effect is one event; what happens next is a rule's business or a
  module's own subscription. That is the plan's constraint and it is also what
  keeps the scheduler from becoming a second, weaker orchestrator beside the
  rule engine. A trigger that could also carry arbitrary content is two
  features, and the second belongs to whatever reacts to the event.

- **Persistence is its own interface, copied from `rules.Store` deliberately.**
  `scheduler.Store` (`Create/List/Update/DeleteSchedule`) is separate from both
  `store.Store` and `rules.Store`, satisfied by `memstore.Store` and
  `pgstore.Store` as a third interface on the same type. `store.Store` was not
  widened a fourth time. **KB-19** asks for this shape; Plan I was the worked
  example and Plan J is the confirmation that it composes.

- **Reload restarts one timer, not all of them.** `Reload` diffs the stored set
  against the running one on (name, expression) and leaves an unchanged
  schedule's cron entry alone. Rebuilding everything would be *correct* and
  would also reset every schedule's phase — a daily schedule reloaded at 06:59
  waits another 24 hours, and a Core that reloads on every write would have
  daily schedules that never fire at all. `schedulercheck`'s `reload` check
  asserts the untouched schedule's exact next firing time survives.

- **An `@every` below one second is refused, not rounded.** The cron library
  silently rounds sub-second intervals up, so `@every 100ms` would parse
  cleanly and then fire ten times slower than it reads. Refusing it is the same
  call this system makes for `NEXUSCORE_RULES_ENABLED=yes`.

- **Off by default, but not for the rule engine's reason.** A schedule can only
  publish into `scheduler.<its name>.fired`, which nothing acts on until a rule
  says so — the capability is not what needs an operator's consent.
  `NEXUSCORE_SCHEDULER_ENABLED` is off because switching it on against a
  database without `0004_schedules.sql` is a boot failure, and an upgrade
  should not break a running Core by default. When migrations stop being manual
  (**KB-16**), revisit the default — the argument for keeping it off goes away
  with the reason.

## Act on these

- **The scheduler has no CRUD surface, and it is now the *second* component
  with a `Reload` nothing calls.** With `memstore` there is no way to get a
  schedule in front of a running Core at all; with `pgstore` it is an `INSERT`.
  This is KB-1's shape repeating, and the fix is the one Plan I already worked
  out — `GET/POST/PUT/DELETE /api/v1/schedules` behind the admin token, calling
  `Scheduler.Reload()` after each write. Two things that differ from the rules
  API:
  - `main.go` constructs the Scheduler and keeps no handle (`defer
    sched.Stop()` only), exactly as it did for the engine before the rules API.
    The handle has to reach `api.New`.
  - **`GET` should return `Scheduler.Entries()`, not just the stored rows.**
    Rules have no equivalent: "when does this next fire" is derived state that
    only the running process knows, and it is the first question anyone asks. A
    schedules API that returns rows and not next-firing times answers the less
    useful half. `Entries()` exists and nothing calls it.

- **Decide the misfire policy before anyone depends on a schedule.** A Core
  that is down at 07:00 simply misses that day's firing — there is no catch-up,
  no "run it late", and no record that it was missed. That is a defensible v1
  and it is also a decision nobody has made explicitly, which is the dangerous
  kind. The options are the usual three (skip, run-once-on-startup, run-every-
  missed) and they are not equivalent for a summary job versus a cleanup job.
  Whatever is chosen, it belongs on the `Schedule`, not in the Scheduler.

- **A schedule plus a rule is an unattended recurring spend path (KB-2's next
  chapter).** `scheduler.nightly.fired` → `module.ai.completion_request` is two
  rows and costs money every night with nobody watching. The rule engine's
  limits *do* apply — the fired event goes through the engine like any other —
  which is worth knowing, but note the interaction: `MaxActionsTotal` is a
  **process-lifetime** ceiling, so a long-running Core with a daily schedule
  will hit it eventually and then stop firing with only a log line to say so.
  A ceiling that is correct for a burst is wrong for a heartbeat. Either make
  it a rolling window or exempt scheduler-sourced events and bound them
  separately.

- **Nothing bounds overlapping firings, and the Scheduler is the wrong place to
  fix it.** cron starts each job on its own goroutine and does not skip a
  firing because the previous one is still running. For the Scheduler itself
  that is fine — publishing is microseconds — but the *consumer* has no such
  guarantee: `@every 1m` pointed at a five-minute AI completion is five
  overlapping requests by minute five. The bound belongs on whatever does the
  work, which today means the rule engine's rate limit, and it should be stated
  wherever schedules get a UI.

- **DST is handled by the library, and nobody has decided whether that is what
  this system wants.** With `Config.Location` set to a zone that observes
  daylight saving, a schedule at 02:30 does not fire on the spring-forward day
  and fires once on the fall-back day. That is `robfig/cron`'s behaviour, not a
  choice made here. It is almost certainly right for a summary and wrong for a
  billing job. Write it down before someone finds out in March.

- **The timezone is process-wide, with `CRON_TZ=` as the per-schedule escape
  hatch.** `NEXUSCORE_SCHEDULER_TIMEZONE` sets one zone for the whole Core and a
  single schedule overrides it inline. That is right for one operator and wrong
  the moment schedules have owners: a zone belongs on the row, not in the
  expression, once "whose morning is this" has more than one answer. It is one
  column and one `cron.WithLocation` per entry when that day comes.

- **`memstore` loses schedules, and that is sharper than losing rules.** A rule
  that vanishes on restart means automation stops; a schedule that vanishes on
  restart means a Core running `memstore` can never fire anything, ever,
  because the store is empty at every boot and there is no API to fill it. Say
  so wherever schedules get a UI, and treat "schedules are a Postgres feature"
  as the honest description rather than a caveat.

- **Part N gets the composition for free, and should not reinvent it.**
  `schedulercheck`'s `rule-answers` check drives schedule → rule → module
  request end to end on the real bus. A time trigger is a workflow trigger, and
  the seam is already the topic convention: a workflow that wants to start at
  07:00 subscribes to `scheduler.<name>.fired` rather than growing its own
  clock. The open question Plan I raised — *who is allowed to ask* — is
  unchanged and now has a second asker.

- **Neither the dashboard nor `smoke-test.sh` knows schedules exist.** The web
  UI has no schedules view, and the HTTP smoke test cannot reach a schedule
  because there is no route. Both close in the same plan as the CRUD surface,
  and the smoke test is the cheaper win: create a schedule on `@every 1s`,
  assert an event on `scheduler.<name>.fired` appears in `GET /api/v1/events`
  within two seconds, with no database at all. That is the first end-to-end
  proof of Plan J against a *running* Core, which is the gap `schedulercheck`
  cannot close on its own.
