# Plan K — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 5. Kept for history; not maintained.

Forward-looking notes from merging Plan K (the task manager). The factual
record — what it added, the files, the task shape, the RPC, how to run and
verify it — lives in `mention.md` / `docs/REFERENCE.md`. Defects live in
`docs/KNOWN_BUGS.md`. This file is only the things worth acting on in a later
plan.

Plan K blocks nothing. What it changes for everyone else is that
`proto/module.proto` has now taken its first additive change with five real
consumers already built against it, and that is the fact most of this file is
addressed to.

## Resolved — do not re-litigate

- **One RPC, and an empty `task_id` means "open".** The plan asks for a single
  `ReportTaskStatus` *and* a Store with both `CreateTask` and
  `UpdateTaskStatus`, so the module needs some way to get an id; Core assigning
  it on the first report and returning it is the only shape that satisfies
  both. Do not add a `CreateTask` RPC beside it — the second RPC exists to let
  a module choose its own id, and a caller-chosen id is what `rules`,
  `schedules` and `module_records` all already refuse, for the reason
  `api/rules.go` states: two callers that both pick `"job-1"` produce one
  record that disagrees with itself.

- **`TASK_STATUS_UNSPECIFIED` is refused, not defaulted.** It is proto3's zero
  value, so it is precisely what a caller sends by forgetting the field.
  Defaulting it to `pending` would turn an omission into a claim about the job.
  This is the same call `scheduler` makes for a sub-second `@every` and
  `config` makes for `NEXUSCORE_RULES_ENABLED=yes`: a value that does not mean
  what it says is worse than one that is rejected.

- **A task-scope violation is `NotFound`, not `PermissionDenied`.** A
  `PermissionDenied` would confirm the id exists and belongs to someone else,
  which is itself a fact about tasks outside the caller's namespace. From the
  module's side "someone else's" and "nobody's" are the same answer, and the
  handler gives the same answer to both. Do not "improve" the error message
  here; the vagueness is the feature.

- **The four statuses are a closed set, and terminal is not locked.** A module
  that could invent a status makes "how many jobs are stuck" unanswerable
  without knowing every module's private vocabulary. But a task that reached
  `failed` may go back to `running` — a module retrying in place is describing
  something real, and refusing it would only push the module into inventing a
  second task, which is the same loss by another route.

- **No payload, no result, no progress percentage.** A result belongs on the
  bus or in `module_records`; a percentage is a second reporting vocabulary
  that only some jobs can supply. This is the plan's constraint and it is the
  only thing keeping `tasks` from becoming a second, weaker record store. The
  boundary is cheaper to hold in the schema than in review, which is why
  `0005_tasks.sql` says so too.

- **There is no `NEXUSCORE_TASKS_ENABLED`, and the reasoning is not the rule
  engine's or the scheduler's.** The engine is off because it can publish
  anywhere; the scheduler is off because enabling it against a database missing
  `0004_schedules.sql` fails at boot. Neither applies: a task record causes
  nothing to happen, and nothing loads tasks at startup, so a Core without
  `0005_tasks.sql` boots and serves and the missing table surfaces on the first
  module that reports, to that module only. Opt-in is the *module's*, expressed
  by calling the RPC at all. Adding an operator switch later would make a
  module's own opt-in contingent on someone else's, which is not what the plan
  means by opt-in.

- **`tasks.Store` is a fourth interface on one type, not a fifth method on
  `store.Store`.** KB-19 asks for this shape; Plan I was the worked example,
  Plan J the confirmation, and this is the third instance. `store.Store` was
  not widened. Do not widen it.

- **`ListTasks` returns newest first; `ListRules` and `ListSchedules` return
  oldest first.** That is not an inconsistency. Those list configuration, which
  is read whole; this lists history, where the recent end is what anybody is
  asking about. It sorts by `updated_at` rather than `created_at` for the same
  reason: a task changes after it is written, which is exactly what
  distinguishes it from an event.

## Act on these

- **`modules/ai` should be the first real caller, and it is a small change.**
  The AI module already has the two moments a task needs — it receives
  `module.ai.completion_request` and it publishes `module.ai.completion_result`
  — so reporting is `running` at the first and `done`/`failed` at the second,
  with the provider's error text going into the field that already exists for
  it. Until something does this, `taskcheck`'s caller is the only thing that
  has ever exercised the RPC, and "a module reports task status from its own
  process" remains unproven. Do this before building anything on top of tasks.

- **This is now the *third* component with no admin surface, and the argument
  has stopped being about any one of them.** Rules got theirs in Plan I only
  after KB-1; schedules still have none; tasks have none, and are worse off
  than either — a rule and a schedule are at least *writable* by `INSERT`,
  whereas a task is written by a module and can only be read, so with `memstore`
  there is no way to see one at all. `GET /api/v1/tasks?module_id=&status=`
  behind the admin token is the whole fix, and `tasks.Filter` already has
  exactly the parameters it needs. Doing it in the same plan as the schedules
  API is less work than doing either alone: both are the same `Server` field,
  the same `Config` field, the same `main.go` wiring, and the same 503-with-
  instructions pattern `rulesUnavailable` established.

- **Nothing reaps a task, and a task nobody reaps is a lie with a timestamp.**
  A module that dies mid-job leaves its task `running` forever. That is
  defensible as a v1 — it is also the exact failure the feature was built to
  make visible, arriving through the back door. There are three usual answers
  (a per-task deadline, a sweeper that marks anything stale after N minutes, or
  tying task liveness to the owning module's health) and they are not
  equivalent: the third is the only one that can tell "the module died" from
  "the job is slow", and Core already polls module health (KB-3), so the
  information is there. Whatever is chosen, `updated_at` is the column it
  hangs off, which is why the index is on it.

- **A task transition publishes nothing, so nothing can react to one.** Every
  other state change in this system reaches the bus; this one does not. That is
  right for now — an event per status change on a chatty module is four events
  per job, and the bus drops for a slow subscriber (KB-8) — but it means a rule
  cannot say "when an AI job fails, tell me on Telegram", which is the first
  thing anyone will want. If it is added, publish on the *terminal* transitions
  only (`tasks.<module>.failed` is the one worth having), and note that this
  makes the task manager a second event source beside the scheduler, with §4b's
  namespace question attached: `tasks.*` would be a Core-owned topic space and
  should be named as one.

- **The memstore cap can grow without bound, on purpose, and somebody should be
  told when it does.** `DefaultMaxTasks` evicts finished tasks only, because a
  bound that dropped a running task would discard the one record worth keeping.
  The consequence is that 10,000 stuck jobs is unbounded memory that looks like
  a leak. It is the honest symptom of a module that stopped reporting
  completion — but nothing surfaces it. `memstore.Evicted()` is the precedent:
  a counter, and a log line the first time the live set exceeds the cap. This
  closes at the same time as reaping, and the two together are one plan.

- **The proto's additive-only rule has now been exercised, and what it proved is
  narrower than it looks.** One new RPC, one enum and three messages went in
  with no change to any existing field, and all five modules kept working
  untouched — which is the compatibility claim `proto/module.proto` and
  `proto/README.md` make, now demonstrated rather than asserted. What it did
  *not* prove is that adding a **field to an existing message** is safe in
  practice, because nothing did that. Expect the next contract change to be
  that shape, and note that it is the one where a stale generated stub in a
  module's own `go.sum` stops being a theoretical problem.

- **Regenerating the stubs is still a manual step with an unpinned toolchain.**
  `proto/README.md` names the versions, and nothing enforces them: the
  regeneration for this plan produced a one-line diff in the version header
  purely because protoc reports the same release two ways. Harmless here, and
  it is the shape of a real problem — a regeneration by someone with a
  different `protoc-gen-go` would produce a large diff that reviews as noise
  and hides a real change inside it. A `make proto` target that pins both
  plugins with `go run`, or a CI check that regeneration is a no-op, closes it.

- **A task is operational metadata Core understands, which makes it the first
  thing the Sync Manager should probably *not* replicate.** `module_records`
  and events are node-scoped data with a design for syncing (§7); a task is a
  statement about work happening on *this* node's process right now, and a
  replicated `running` task from a node that is down is worse than no record.
  Write this down before the Sync Manager exists, not after — it is one
  sentence now and an argument later.
