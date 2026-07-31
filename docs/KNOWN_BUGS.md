# KNOWN_BUGS — every defect, its real fix, and how that fix fails

One register for everything wrong with NexusCore, merged from `AUDIT.md` (the
Plan D design review), `RUNBOOK.md` §4 and §8 (behaviour reproduced against a
running Core), the module lineage's merge notes, each module's *Known limits*,
and the design documents' own contradictions.

**This file is executable.** `core/cmd/defectcheck` provokes each entry on
purpose and asserts what actually happens now — it is step 17 of
`./autotest.sh`. Entries marked **FIXED** have a regression check there; if one
fails, a fix was undone. Entries marked **OPEN** have a check asserting the
defect *still happens*; if one of those fails, the defect was fixed somewhere
and this file is now wrong in the good direction, which is as misleading as
being wrong in the bad one. Entries marked **NOT CHECKED** say why.

Each entry has the same seven parts, because every one of these has a tempting
non-fix next to it:

- **Symptom** — what you see.
- **Reproduce** — how to see it on purpose.
- **Why** — the mechanism.
- **The fix** — what actually resolves it.
- **Why it works** — the reasoning, not just the change.
- **Why it was not done sooner** — usually a real reason, occasionally not.
- **Where the fix fails, and the mitigation** — every fix has an edge. A fix
  presented without one is a fix nobody has finished thinking about.
- **Refuse** — the workaround that hides it, removes a feature, or moves the
  cliff. Named so nobody reaches for it by accident.

Ordered by how much they block the system doing what it was built for.

| Ref | What | Status | Verified by |
| --- | --- | --- | --- |
| [KB-1](#kb-1) | Nothing could publish a request into a module's namespace | **FIXED** | `defectcheck`, `smoke-test.sh`, `rulescheck` |
| [KB-2](#kb-2) | No quota or budget cap on rule-driven actions | **FIXED** | `defectcheck` ×2 |
| [KB-3](#kb-3) | `status: running` was a memory, not an observation | **FIXED** | `defectcheck` |
| [KB-4](#kb-4) | Starting a running module wedged it permanently | **FIXED** | `defectcheck` ×2, `smoke-test.sh` |
| [KB-5](#kb-5) | `echo` doubled every event; the store was unbounded | **FIXED** | `defectcheck` ×3 |
| [KB-6](#kb-6) | One SSE client ate the whole shutdown budget | **FIXED** | `defectcheck`, measured live |
| [KB-7](#kb-7) | Module processes got orphaned | **PARTLY FIXED** | Unix path in every module harness; Windows unverified |
| [KB-8](#kb-8) | The bus dropped at 64 events per subscriber, silently | **PARTLY FIXED** | `defectcheck` ×2 |
| [KB-9](#kb-9) | Two folder watchers can be pointed at one folder | **OPEN** | `defectcheck` asserts it is still open |
| [KB-10](#kb-10) | A dropped subscription is never re-established | **OPEN** | not checked — needs KB-20 |
| [KB-11](#kb-11) | `SubscribeEvents` had no readiness signal | **HALF FIXED** | Core sends it; no module waits on it yet |
| [KB-12](#kb-12) | The webhook route requires the admin token | **OPEN, BY DECISION** | `defectcheck` asserts it is still open |
| [KB-13](#kb-13) | An in-process module's `Start` context died with the response | **FIXED** | `defectcheck` |
| [KB-14](#kb-14) | Startup was serial and preceded the listener | **FIXED** | measured live: 13 ms vs 15 s |
| [KB-15](#kb-15) | Nothing restarts a module that failed or died | **OPEN** | not checked — not built |
| [KB-16](#kb-16) | `pgstore` does not run its own migrations | **OPEN** | not checked — needs PostgreSQL |
| [KB-17](#kb-17) | Losing `NEXUSCORE_SECRETS_KEY` is unrecoverable | **BY DESIGN** | n/a |
| [KB-18](#kb-18) | Module ids were unvalidated | **FIXED** | `defectcheck` |
| [KB-19](#kb-19) | `store.Store` carried two unrelated responsibilities | **FIXED** | compiles; no behaviour to check |
| [KB-20](#kb-20) | Six near-identical modules and seven near-identical harnesses | **OPEN** | design finding, not runtime behaviour |
| [KB-21](#kb-21) | Cosmetic: error prefixes, body messages, stale comments, missing docs | **FIXED** | `defectcheck` ×2 |
| [KB-22](#kb-22) | A rename is two uncorrelated events | **OPEN** | module-level, documented |
| [KB-23](#kb-23) | Watch coverage gaps: network shares, queue overflow, bulk moves | **OPEN, PARTLY INHERENT** | inherent to OS notification |
| [KB-24](#kb-24) | Payload conventions disagree across modules | **OPEN** | design finding |
| [KB-25](#kb-25) | `SaveRecord`/`ListRecords` have no real consumer | **OPEN** | unit-tested only |
| [KB-26](#kb-26) | The keyring secrets list only shows keys written through the API | **BY DESIGN** | n/a |
| [KB-27](#kb-27) | Message length is not pre-validated in either chat module | **OPEN, MINOR** | costs one request |
| [KB-28](#kb-28) | AI token usage is discarded, so no spend cap can be denominated in money | **OPEN** | blocks a real budget |
| [KB-29](#kb-29) | `autotest.sh` failed a green tree and blamed another run's output | **FIXED** | reproduced live, then `defectcheck` |
| [KB-30](#kb-30) | `OPERATIONS.md` described a Core that had not existed for three plans | **FIXED** | `defectcheck` ×2 |
| [KB-31](#kb-31) | `?limit=` silently returns 100 while three other places promise "no limit" | **PARTLY FIXED** | `defectcheck` |
| [KB-32](#kb-32) | Migrations added after the first `docker compose up` are never applied | **FIXED** (docs) | not checked — needs Docker |
| [KB-33](#kb-33) | A workflow step bypasses the rule engine's spend limits | **OPEN** | `defectcheck` asserts it is still open |
| [KB-34](#kb-34) | A fire-and-forget step reports success for a stopped module | **OPEN, BY DECISION** | `defectcheck` asserts it is still open |

---

## KB-1
### Nothing in a running system could publish a request into a module's namespace

**Status: FIXED.** This was the one that mattered — the reason the system could
not do the thing it was built for.

**Symptom.** The AI, Obsidian, Notepad++, Discord and Telegram modules all
implement an inbound half — `completion_request`, `write_request`,
`send_request` — and there was no way to trigger any of them. The system
observed beautifully and acted on nothing.

**Reproduce (before).** Sign a webhook correctly, name the source after the
module, and watch it land somewhere else:

```console
$ curl -s -X POST -H "$AUTH" -H "X-NexusCore-Signature: $SIG" \
    -d '{"path":"from-webhook.txt","content":"can a webhook drive a write?"}' \
    http://127.0.0.1:8097/api/v1/webhooks/notepadpp
{"id":"63cf1065618ba2c0ee9aca761376507c","topic":"webhook.notepadpp"}

$ ls /tmp/nx/npp3/
$                                    # nothing was written
```

**Why.** `coreservice.PublishEvent` enforces that a module may publish only into
its own `module.<its id>.` namespace — so no module can ask another module for
anything. The only HTTP publish route is `POST /api/v1/webhooks/{source}`,
hard-wired to `webhook.<source>`. Consuming is deliberately unscoped, so a
module *can* read another's events; only publishing is restricted. That
asymmetry was the whole gap.

**The fix, in two halves.**

1. **The rule engine** (`core/internal/rules`) — an in-Core component that
   subscribes to the bus, matches on a topic pattern plus an optional payload
   field, and republishes onto any topic. Because it is Core code, the
   namespace scope check does not apply to it, and the check itself is
   untouched.
2. **A CRUD surface** (`core/internal/api/rules.go`) — `GET`/`POST` on
   `/api/v1/rules`, `PUT`/`DELETE` on `/api/v1/rules/{id}`, plus
   `GET /api/v1/rules/budget`, behind the admin bearer token like every other
   admin route. Each write calls `Engine.Reload`, so a rule is live the moment
   the response is written.

```console
$ curl -s -X POST -H "$AUTH" -H 'Content-Type: application/json' -d '{
    "name":"github opened -> notepadpp","topic":"webhook.github",
    "field":"action","equals":"opened",
    "action":{"kind":"publish","topic":"module.notepadpp.write_request"}}' \
    $U/api/v1/rules
{"id":"rule-1","name":"github opened -> notepadpp",...,"enabled":true}
```

The engine is **off unless `NEXUSCORE_RULES_ENABLED` is set**, and the routes
answer `503` naming that variable when it is not — an instruction, not a 404
that reads like the feature was never built.

**Why it works.** It answers the question the other two candidate fixes dodged:
*what may be asked for, and by whom*. Relaxing the namespace check for
`*_request` topics would have let any module ask any other for anything, which
weakens the impersonation guarantee the check exists for. A generic
`POST /api/v1/events` would have let an admin-token holder impersonate any
module. A rule is a *declared, inspectable, revocable* statement that one
specific topic may produce one specific other topic — and it is stored, so you
can read the whole policy with one `GET`.

**Why it was not done sooner.** It is the largest of the three options and it
needed a component that did not exist. Plan I built the engine; this work added
the surface. The order was right: an API over an engine nobody had proven would
have been an API over a guess.

**Where the fix fails, and the mitigation.**

- **A rule has no author and no budget of its own.** It says what may be
  published, not who asked for it or how much they may spend. Anyone holding
  the admin token can write any rule. *Mitigation:* KB-2's limits are
  engine-wide, so a runaway is bounded even though it is not attributed. Real
  attribution needs per-rule identity, which needs the admin surface to have
  users, which it does not.
- **`memstore` loses rules on restart.** A rule is configuration, not history,
  and the in-memory store discards it with everything else. *Mitigation:* the
  rules API is a Postgres feature in practice; `SETUP.md` says so. A rule
  written against `memstore` works until the next restart and then silently is
  not there — which is the memstore bargain, but is sharper for rules than for
  events.
- **`Reload` failure is logged, not returned.** If the store write succeeds and
  the reload fails, the caller is told the rule was saved (it was) but it is not
  live yet. *Mitigation:* the next successful write, the poll interval
  (`NEXUSCORE_RULES_RELOAD_INTERVAL`), or a restart picks it up. Returning an
  error would be worse: it would tell the caller their rule was not saved when
  it was.
- **Two rules matching one event both fire, in store order.** There is no
  priority and no stop-after-first-match. *Mitigation:* fine for routing, wrong
  for a workflow; both are additive when Part N needs them.

**Refuse.** Removing the namespace scope check. It is the only thing stopping
one module from impersonating another, and "it is in the way" is not a reason
to delete a security boundary — note the fix above did not touch it. Equally
refuse leaving the check harnesses as the only way to drive the system and
calling the loops "proven".

---

## KB-2
### A rule-driven action costs money and nothing bounded how many got taken

**Status: FIXED**, with one honest gap (KB-28).

**Symptom.** None by default, before KB-1 — and that was the problem. The AI
module answers every request it sees, four at a time, with no quota, no budget
cap and no idea who asked. It was harmless only while nothing could ask.

**Why it became urgent.** The moment KB-1 was fixed, one row in the `rules`
table pointing `module.notepadpp.file_changed` at
`module.ai.completion_request` became a working, unbounded spend path — and a
folder is an unbounded event source. A sync client replaying a backup, a `git
checkout`, a build writing into a watched tree: each is thousands of events.

**The fix.** Two limits on the engine, which is the component that gained the
ability to publish requests:

- `NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE` — a rolling per-minute cap across
  all rules. **Defaults to 60**; a negative value means unlimited and has to be
  asked for explicitly.
- `NEXUSCORE_RULES_MAX_ACTIONS_TOTAL` — a process-lifetime ceiling. Defaults to
  unlimited.

A refused action is **dropped, counted and logged**, and the accounting is
readable at `GET /api/v1/rules/budget`.

**Why it works.** The limit is where the policy is knowable. A module cannot
know whether this is the tenth or ten-thousandth request this minute, or what
the budget is; the engine can. The two limits answer different failure shapes
and both are needed: the per-minute cap bounds *flow*, and the total ceiling
bounds the *blast radius* of a burst the per-minute cap merely spreads out —
50,000 files from a restore is under any sane per-minute limit for a long time.

The window is a rolling list of timestamps rather than a token bucket
deliberately: a bucket permits a full-bucket burst after an idle period, which
is exactly the shape of the failure being prevented (a folder quiet all night,
then a restore at 3am).

**Why it was not done sooner.** It was genuinely not reachable before KB-1 —
nothing could ask for anything. That was the right call at the time and the
wrong one to carry forward, which is why the two were fixed together.

**Where the fix fails, and the mitigation.**

- **It counts actions, not money.** An action's cost depends on the model and
  the token count, and the AI module discards the provider's `usage` block
  (KB-28). So this is a *rate* limit wearing a budget's clothes. *Mitigation:*
  set the per-minute cap from your own arithmetic — worst-case cost per
  completion × 60 × the hours you are willing to be surprised by — and set the
  total ceiling for anything unattended. A real currency budget needs KB-28.
- **The limit is global, not per rule or per source.** One noisy rule can eat
  the whole allowance and starve a quiet, important one. *Mitigation:* the
  budget endpoint shows the refusal count, and the log names the rule that was
  refused. Per-rule limits are an additive column plus a clause in `allow()`.
- **A refused action is lost, not deferred.** *Mitigation:* this is deliberate.
  Queueing defers the spend rather than bounding it, and an action ten minutes
  late is usually worse than one that never happened — the file it was about
  has moved on.
- **The default of 60/minute will surprise someone.** A legitimate high-volume
  rule silently stops at 60. *Mitigation:* the refusal is logged with the
  reason and counted at `/api/v1/rules/budget`, so "my rule stopped firing" has
  an answer that is not "read the source".

**Refuse.** A retry limit or a concurrency cap inside `modules/ai`. That bounds
*parallelism*, not *spend*, and it puts policy in the one place that cannot see
it. Also refuse the AI module retrying failed completions — a failed completion
is deliberately not retried, because it costs money and may not be idempotent
for the caller. And refuse raising the default to "unlimited" because a limit
was inconvenient once.

---

## KB-3
### `status: running` only meant `Start` returned nil

**Status: FIXED.**

**Symptom.** `GET /api/v1/modules` reported `running` for a module whose
Discord gateway had dropped, whose Telegram poll loop was dead, or whose
watched folder had been unmounted. The dashboard showed a green rail over a
system doing nothing.

**Reproduce.** Delete the watched folder under a running Obsidian or Notepad++
module. `HealthCheck` flips to false. Before the fix, `/api/v1/modules` kept
saying `running`; now it says `unhealthy` within one poll interval.

**Why.** `Manager` recorded `running` when `Start` returned nil and never
looked again. Five modules implement `HealthCheck` against real state — Discord
against the live Gateway, Telegram against its poll loop, AI against its
subscription plus the provider, Obsidian and Notepad++ against their watch loop
plus a live `stat` — and **nothing in Core called any of them.**

**The fix.** Three pieces:

- `module.HealthChecker`, an **optional** interface. `grpcmodule.Proxy`
  implements it by calling the module's `HealthCheck` RPC, so every
  out-of-process module is covered.
- `Manager.StartHealthPolling` — a poll loop, every
  `NEXUSCORE_HEALTH_INTERVAL` (default 15s), moving each module between
  `running` and `unhealthy`.
- `module.StatusUnhealthy`, a fifth status, plus `health_checked_at` on
  `GET /api/v1/modules`.

**Why it works.** It converts a memory into an observation, using the one thing
in the system that already knew the truth. It is an *optional* interface rather
than a `Module` method because adding a method would force every in-process
module to answer a question it may have no way to answer, and the honest
default for such a module is "don't ask me" rather than a hardcoded `true` —
`echomodule` is left alone and stays `running`.

**Why it was not done sooner.** It needed a decision about what to *do* with
the answer, and "restart it" is a much bigger question (KB-15). Separating
"observe" from "act" is what made this tractable.

**Where the fix fails, and the mitigation.**

- **Nothing acts on the answer.** An unhealthy module stays unhealthy until
  someone looks. *Mitigation:* deliberate — this is KB-15's prerequisite, not
  KB-15. Bolting restart on here would make every transient blip a restart.
- **A health check that hangs holds the poll loop.** Each call is bounded at
  5s, but N modules hanging means N × 5s per round. *Mitigation:* the bound
  exists and the round is not on any request path. Concurrent checks are a
  small change if a deployment ever has enough modules to care.
- **Health is only as honest as the module's own answer.** A folder module on a
  network share reports the folder as reachable when it is, even if it is being
  told about no changes (KB-23). *Mitigation:* none available in Core; the
  module cannot distinguish a quiet folder from a broken watch.
- **A module that fails between polls reads as healthy for up to 15s.**
  *Mitigation:* lower `NEXUSCORE_HEALTH_INTERVAL`, or call
  `Manager.CheckHealth` directly.

**Refuse.** Deleting the `HealthCheck` RPC because "nothing uses it" — that was
nearly the outcome, and it is the only thing in the system that knows the
truth. Also refuse treating process liveness as health: every module
deliberately reports unhealthy *before* `Start`, precisely so a running process
cannot be mistaken for a working one.

---

## KB-4
### Starting a module that was already running wedged it permanently

**Status: FIXED.** This was the trap most likely to cost an hour.

**Symptom.** One `POST /modules/{name}/start` too many, and the module was
reported `failed` forever while its process kept running and working. `stop`
returned `200 {"status":"stopped"}` and did nothing.

**Reproduce (before)** — verified, in full:

```console
$ curl -X POST -H "$AUTH" $U/api/v1/modules/notepadpp/start
start-while-running=500

$ curl -s -H "$AUTH" $U/api/v1/modules
[{"name":"notepadpp","status":"failed",
  "error":"grpcmodule \"notepadpp\": start module: rpc error: ... already started"}]

$ echo "still alive" > "$FOLDER/after-wedge.txt"     # the ORIGINAL still works
notepadpp module.notepadpp.file_changed {"path":"after-wedge.txt",...}

$ curl -X POST -H "$AUTH" $U/api/v1/modules/notepadpp/stop
{"name":"notepadpp","status":"stopped"}              # a lie; nothing stopped
```

**Reproduce (now).**

```console
$ curl -s -o /dev/null -w '%{http_code}\n' -X POST -H "$AUTH" $U/api/v1/modules/echo/start
409
$ curl -s -H "$AUTH" $U/api/v1/modules
[{"name":"echo","status":"running"}]                 # untouched
```

**Why.** `Manager.Stop` guarded on status; `Manager.Start` did not. The second
Start stood up a *second* CoreService listener and spawned a *second* process,
overwriting its references to the first. The second could not bind, or the
running module answered `already started`, so `Start` failed and the unwind
killed the second — leaking the first listener and marking the module `failed`.
`Stop` then no-opped because the status was `failed`, not `running`.

**The fix.** Two changes in `Manager`, plus one in the route:

- `Start` refuses when the module is `running` or `unhealthy`, returning
  `module.ErrAlreadyRunning` **before touching the module**. The status claim
  is taken under the same lock, so two concurrent Starts cannot both pass.
- `Stop` acts on an internal `started` flag rather than on the recorded status,
  so a module whose Start failed partway is still stoppable.
- The admin route answers `409 Conflict` rather than `500`.

**Why it works.** The wedge needed the second Start to *run*. Refusing before
the module is touched makes the whole failure sequence unreachable, rather than
making it recoverable after the fact. And acting on `started` rather than
`status` fixes the second half — the case where Stop was most needed was
exactly the case it refused to act in. `Module.Stop` is required to be safe
when not running (both implementations already were), so the worst case of
calling it once too often is that it does nothing.

**Why it was not done sooner.** It was recorded as a two-line change in
`AUDIT.md` A-2 and never scheduled. No good reason.

**Where the fix fails, and the mitigation.**

- **A module that died on its own is still recorded as `running`, so Start
  refuses to restart it.** *Mitigation:* health polling (KB-3) now moves it to
  `unhealthy` — but Start refuses that too, deliberately, because "unhealthy"
  does not mean "gone" and starting a second copy of a struggling module is how
  KB-4 happened. Call `stop` then `start`. A real answer is KB-15.
- **`started` is Core's belief, not the OS's.** If a module process is killed
  externally, Core still thinks it is started, so Stop will try to talk to it
  and fail. *Mitigation:* the failure is now visible rather than a silent
  no-op, and teardown proceeds regardless.

**Refuse.** Documenting "check `/api/v1/modules` before every start" and
leaving it. That is what `OPERATIONS.md` had to do, and it makes a manual
precondition out of a routine operation on a remote-control API.

---

## KB-5
### `echo` doubled every event, and the store was unbounded

**Status: FIXED**, all three parts.

**Symptom.** Event count and memory grew at twice the rate;
`/api/v1/events?limit=20` was half echoes. And an in-memory Core grew until it
was restarted.

**Why.** `echomodule` subscribes to `*` and republishes everything as
`echo.<topic>` (skipping its own, so it does not loop) — and it was in the
**default** `NEXUSCORE_MODULES`. Separately, `memstore` had no cap and no TTL.
And you could not turn echo off the obvious way: `getEnv` treated empty as
unset, so `NEXUSCORE_MODULES=""` returned the default and gave you echo back,
while `NEXUSCORE_MODULES=" "` — a single space — worked, purely because the
parser skipped blank entries *after* the empty-means-default check.

**The fix.**

- The default module list is now **empty**. `NEXUSCORE_MODULES=echo` asks for
  the demo by name.
- `loadModules` uses `os.LookupEnv`, so set-but-empty means no modules. `none`
  is accepted as an explicit spelling.
- `memstore` holds `DefaultMaxEvents` (10,000) and evicts oldest-first, with
  `Evicted()` reporting how many have been lost. `NewWithMaxEvents(0)` is
  unbounded for anything that wants it.

**Why it works.** A default that costs something in every deployment that never
edited its configuration is not a good default, whatever it demonstrates. And
an unbounded store is a memory leak by design — "memstore is for development"
is not a defence, because a development Core is exactly the one left running
for a week. Eviction is by insertion order rather than `CreatedAt` because
insertion order is what actually bounds memory; `ListEvents` still sorts by
`CreatedAt`, so what a caller sees is unchanged apart from the oldest history.

**Why it was not done sooner.** The echo default predates every real module and
nobody re-examined it. The empty-means-default behaviour was inherited from a
generic `getEnv` helper that is correct for every *other* setting.

**Where the fix fails, and the mitigation.**

- **This is a breaking configuration change.** A deployment relying on the
  default now starts with no modules. *Mitigation:* `SETUP.md`, `OPERATIONS.md`
  and `smoke-test.sh` all set `NEXUSCORE_MODULES` explicitly; the startup log
  names every registered module, so an empty list is visible immediately.
- **10,000 events is a guess.** A busy Core still loses history, silently.
  *Mitigation:* `Evicted()` is non-zero when it has happened, and a Core that
  cares about history should use `pgstore`.
- **The eviction copy is O(n) when the cap is crossed.** *Mitigation:* it
  crosses once per event at steady state, copying 10,000 slice headers — cheap,
  and it re-slices into a fresh array so evicted events are actually
  collectable rather than kept alive by the slice header.

**Refuse.** Keeping `echo` in the default because it is a useful demo. And
refuse leaving `NEXUSCORE_MODULES=" "` as folklore.

---

## KB-6
### One open dashboard tab cost you a clean shutdown

**Status: FIXED.** Measured: **3 ms** with a stream attached, down from 10,000 ms.

**Symptom.** Core took exactly 10 seconds to exit, and modules were killed
rather than stopped gracefully. Leftover `.nexuscore-obsidian-*.tmp` /
`.nexuscore-notepadpp-*.tmp` files in watched folders were the visible trace.

**Reproduce.** Attach one browser tab or `curl -N .../api/v1/events/stream`,
then stop Core.

**Why.** The 10s budget was shared — `httpServer.Shutdown` first, `StopAll`
second. `Shutdown` waits for active connections, and an SSE stream is a
connection that never ends on its own, so it consumed the whole budget.
`StopAll` then ran with an already-expired context: each module's graceful
`Stop` RPC failed immediately and the Proxy fell through to SIGINT, then
SIGKILL after 3s.

**The fix.** Two independent changes, either of which would have helped and
both of which are worth having:

- `Server.CloseStreams()` ends every open SSE stream explicitly, called
  immediately before `httpServer.Shutdown`. Each stream registers a channel and
  selects on it alongside the request context.
- `httpShutdownTimeout` and `moduleStopTimeout` are **separate 10s budgets**,
  and `StopAll` runs from a `defer` so it happens on every exit path.

**Why it works.** The first removes the cause — nothing is left for `Shutdown`
to wait on. The second removes the *coupling*, so any future long-lived
connection cannot spend the modules' allowance either. Fixing only the cause
would leave the next long-poll endpoint to rediscover this.

**Why it was not done sooner.** The shared budget reads as obviously correct
until you notice one of the two things sharing it has no natural end.

**Where the fix fails, and the mitigation.**

- **A stream wedged inside `writeSSE` on a dead TCP connection still blocks
  until the write times out.** *Mitigation:* the server's write path is bounded
  by the OS socket buffer and the client's disappearance; in practice the write
  fails and the handler returns. Not measured against a pathological
  half-open connection.
- **Total worst-case shutdown is now 20s, not 10s.** *Mitigation:* that is the
  point — each phase gets a full budget instead of the modules getting
  whatever is left. Both are constants in `main.go`.
- **A stream that opens during shutdown is closed immediately.** *Mitigation:*
  intended; `registerStream` returns a pre-closed channel once
  `CloseStreams` has run.

**Refuse.** Raising the shutdown timeout. It moves the cliff; it does not
remove it — one stream still consumes whatever the new number is.

---

## KB-7
### Module processes got orphaned

**Status: PARTLY FIXED.** The Unix half is in and exercised. The Windows half is
implemented and **cross-compiles, but has not run on a Windows host.**

**Symptom.** Core is gone and `bin/obsidian` is still running, still holding its
port, still watching, and failing every publish. Nothing warns you.

**Reproduce.** Any of: `kill -9` on Core; Core exiting because the HTTP port was
taken; the wedged-module case in KB-4.

**Why.** Spawned modules were ordinary child processes with no process-group
kill and no parent-death signal. The bind-failure path was sharpest: `run`
returned *before* `StopAll`, so Core exited 1 with its children still running.
Windows makes this the normal case rather than the exception: there is no
SIGTERM, so Core only unwinds on a console Ctrl+C.

**The fix.** Three parts:

- `StopAll` now runs from a `defer` in `run()`, so **every** exit path stops
  modules — including the bind failure, which is now also reported with the
  port named.
- Unix (`reap_unix.go`): the child gets its own process group (`Setpgid`), and
  teardown signals the whole group, so a module that spawned helpers does not
  leave them behind.
- Windows (`reap_windows.go`): the child is assigned to a **job object** with
  `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`. When Core's process exits for any
  reason its handles close, the job closes, and the kernel terminates
  everything in it.

**Why it works.** The `defer` covers the paths Go controls. The job object
covers the paths it does not: it is enforced by the kernel, so it holds even
when no Go code runs on the way out — which is precisely the `kill -9` /
Task Manager / closed-console case that the graceful path can never cover.

**Why it was not done sooner.** The graceful path works, and every test
exercises the graceful path. This only shows up when something goes wrong in a
way tests do not simulate.

**Where the fix fails, and the mitigation.**

- **The Windows job object is unverified.** It compiles under
  `GOOS=windows`; no Windows host was available. *Mitigation:* if
  `AssignProcessToJobObject` fails at runtime the module still starts and a
  warning names it — a lost guarantee, not a broken module. **Verify this
  before relying on it:** start Core with a module, kill Core from Task
  Manager, check the module is gone.
- **A module attached by `_ADDR` rather than spawned is not covered at all.**
  Core did not start it and does not own it. *Mitigation:* correct behaviour;
  whoever started it owns stopping it.
- **`Setpgid` changes signal delivery**: a console Ctrl+C no longer reaches
  modules directly, only Core. *Mitigation:* deliberate — Core's handler stops
  them in order. But a module that relied on receiving Ctrl+C itself would
  change behaviour.

**Refuse.** Telling operators to `pgrep` and kill leftovers as *the answer*. It
is a fine emergency procedure and a poor design:

```bash
pkill -f 'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'
```

---

## KB-8
### The bus dropped at 64 events per subscriber, silently

**Status: PARTLY FIXED.** The silence is fixed. The drop is by design and stays.

**Symptom.** Events were missing. No error, no log line, no metric.

**Why.** `eventbus.New(0)` gives every subscriber a 64-event buffer and **drops
rather than blocks** when it is full — per subscriber. Each SSE client is one
subscriber; each module's `SubscribeEvents` is one; the rule engine is one.

**The fix.** Make the drop observable, which was always the first step:

- `Subscription.Dropped()` — per-subscriber count.
- `Bus.Stats()` — pattern, buffer occupancy, capacity and drops for every live
  subscription.
- `Bus.Dropped()` — process total.
- A `Warn` log on the **first** drop per subscriber and every 1000th after.

**Why it works.** The policy was never the bug — an event bus that could stall a
webhook handler because one subscriber fell behind would turn one module's
problem into a Core-wide outage, which is the exact failure the
separate-process design exists to prevent. What made it a defect was that you
could not tell it had happened. The first drop is the transition from "fine" to
"losing events" and is always reported; the 1000th-drop rate limit matters as
much as the log line, because a subscriber that has fallen behind drops
*continuously* and logging every drop would bury the log in the one situation
where it is worth reading.

**Why it was not done sooner.** The trade-off was documented in the code, which
made it feel handled. Documented is not observable.

**Where the fix fails, and the mitigation.**

- **Events are still lost.** *Mitigation:* none, by design. What you get is
  knowing. The rule engine is the first subscriber whose dropped event means an
  action did not happen — that is the sharpest case and it is why this
  mattered.
- **Nothing exposes the counters over HTTP.** *Mitigation:* the log line is
  there; `Bus.Stats()` is available to anything in-process. A
  `GET /api/v1/bus` was left out as scope.
- **A drop before you subscribed is not yours and is not counted for you.**
  *Mitigation:* documented on `Subscription.Dropped` — it is a lower bound on
  "events you did not see".

**Refuse.** Raising the buffer to a big number and calling it done — a bigger
buffer is a bigger cliff. And refuse making `Publish` block: that trades this
problem for a worse one, and `defectcheck` asserts the policy has *not* changed.

---

## KB-9
### Two folder watchers can be pointed at the same folder

**Status: OPEN**, and more dangerous than before.

**Symptom.** Every save produces two events on two topics, and each module
announces the other's writes.

**Why.** `modules/obsidian` and `modules/notepadpp` are the same watcher under
two names, and each self-write guard is **per-process** — it suppresses that
module's own writes and knows nothing about its twin's. Nothing in the design
says which module owns a folder, and nothing checks for overlap at startup.

**Why it is worse now.** With KB-1 fixed, the loop is *writable*: a rule
answering `module.obsidian.note_changed` with a `module.notepadpp.write_request`
and a rule doing the reverse is an unbounded write loop across two modules, and
it takes two `INSERT`s or two `POST`s. **The rule engine's chain-depth bound
does not save you** — the bound counts hops through the engine, and this chain
*leaves* the engine on every pass (engine → module → filesystem → module →
engine), so each `note_changed` arrives as a fresh depth-0 event.

**The fix.** Short term, a startup check that refuses overlapping roots. Long
term, resource ownership stated somewhere Core can see — which is the same
answer the two-Cores case needs.

**Why it is not done.** The short-term check is awkward where it needs to live:
folder paths are per-module environment variables that Core deliberately does
not interpret (`grpcmodule` spawns with `os.Environ()` and Core never reads
`NEXUSCORE_OBSIDIAN_VAULT_PATH`). Adding a Core-side check means Core starts
knowing what a module's settings *mean*, which is the seam the whole design
avoids. That is a real obstacle, not an excuse — but it is why this is not a
ten-line fix.

**Where the candidate fix fails, and the mitigation.**

- **A startup path check is defeated by symlinks, bind mounts, case-insensitive
  filesystems and network paths spelled two ways.** *Mitigation:* resolve with
  `filepath.EvalSymlinks` and compare cleaned absolute paths; accept that it
  catches the honest mistake and not the adversarial one.
- **It cannot help two Cores.** The Windows one and the Linux one pointed at
  the same synced folder do this across machines, and no per-process check ever
  sees the other. *Mitigation:* none short of ownership metadata in the folder
  itself.

**Meanwhile:** KB-2's action limits bound the *rate* of such a loop even though
they do not prevent it, and `/api/v1/rules/budget` shows it happening.

**Refuse.** Making the self-write guard shared between the two modules in one
process. It fixes the single-machine case, hides the design question, and does
nothing for two Cores.

---

## KB-10
### A dropped `SubscribeEvents` stream is never re-established

**Status: OPEN.** Blocked on KB-20.

**Symptom.** Core restarts, or the stream drops; the module's inbound half goes
permanently silent while its outbound half keeps publishing — and `HealthCheck`
still says healthy for four of the five modules.

**Why.** All five modules' watch goroutines exit when the stream ends, and
nothing restarts them. The AI module at least reports it, because its health
includes its subscription. Discord, Telegram, Obsidian and Notepad++ do not:
their health covers the connection or the watch, not the subscription, so half
the contract dies invisibly.

**The fix.** Resubscribe-with-backoff in the shared module-side helper (KB-20),
so it is fixed once for every module.

**Why it is not done.** It is one fix in six places until KB-20 exists, and six
copies of a retry loop is exactly the drift KB-20 warns about. Doing it now
would make KB-20 harder.

**Where the fix fails, and the mitigation.**

- **Resubscribing loses whatever was published while the stream was down.** The
  bus does not replay. *Mitigation:* a module that cares must reconcile from
  the store on resubscribe — which nothing currently does, and which is the
  same gap as KB-25.
- **A backoff loop against a Core that is genuinely gone is a busy module doing
  nothing forever.** *Mitigation:* cap the backoff and surface the state
  through `HealthCheck`, which KB-3 now actually polls.

**Meanwhile:** restart the module (`POST /api/v1/modules/{name}/start`) — after
reading KB-4; with the guard in place you must `stop` first.

**Refuse.** Widening each module's `HealthCheck` to cover its subscription.
That converts a silent failure into a visible one without fixing it, and
multiplies the work by the number of modules.

---

## KB-11
### `SubscribeEvents` had no readiness signal

**Status: HALF FIXED.** Core sends the signal; no module waits on it yet.

**Symptom.** An event published in the microseconds after a module's `Start`
returns reaches nobody.

**Why.** The module's `SubscribeEvents` call returns a stream as soon as the RPC
is *sent*; Core's handler — which is what actually calls `Bus.Subscribe` — may
not have run yet. There was nothing in the contract to wait for.

**Evidence it is real:** `aicheck` hit it intermittently, and `obsidiancheck`
and `notepadppcheck` both republish on a timer for exactly this reason. Three
harnesses working around the same gap is a design signal, not three
coincidences.

**The fix (Core half, done).** Core's `SubscribeEvents` handler calls
`grpc.SendHeader` with `nexuscore-subscribe-ready: 1` immediately after
`Bus.Subscribe` returns. A module blocks on `stream.Header()` and knows the
subscription exists.

**Why it works, and why this option.** It is **opt-in by construction**: a
module that never reads the header is completely unaffected. The alternative —
a sentinel first `Event` — would have required every module to know to skip it,
which is a contract change for everyone to fix a race that only publishers
care about.

**What is left.** No module reads the header yet, so no module is actually
protected. That is a per-module change, and it is the same six-places problem
as KB-10 — worth doing in the KB-20 helper.

**Where the fix fails, and the mitigation.**

- **A module that blocks on `stream.Header()` forever if Core never sends it**
  — an older Core, or a proxy that strips headers. *Mitigation:* wait with a
  timeout and proceed; the race is microseconds wide, so proceeding is what
  happens today anyway.
- **It says the subscription exists, not that any particular event was
  received.** *Mitigation:* that is all it claims. Anything stronger needs
  replay, which the bus does not do.

**Refuse.** Sleeping after `Start`. And refuse treating "every publisher
republishes forever" as the design — that is a harness affordance for a gap in
the contract.

---

## KB-12
### The webhook route requires the admin token, so third parties cannot use it

**Status: OPEN, BY DECISION.** `defectcheck` asserts it is still open, so this
stays deliberate rather than drifting.

**Symptom.** A correctly-signed webhook from an outside service is rejected with
`{"error":"unauthorized"}`.

**Reproduce** — same body, same valid signature, with and without the token:

```console
$ curl -s -X POST -H "$AUTH" -H "X-NexusCore-Signature: $SIG" -d "$BODY" $U/api/v1/webhooks/notepadpp
{"id":"63cf1065…","topic":"webhook.notepadpp"}

$ curl -s -X POST         -H "X-NexusCore-Signature: $SIG" -d "$BODY" $U/api/v1/webhooks/notepadpp
{"error":"unauthorized"}
```

**Why.** `auth.Middleware` wraps the **whole** handler in `main.go`, and exempts
only `GET /healthz` and CORS preflight. The webhook route is inside that wrap,
so it needs the admin bearer token *and* a valid HMAC signature.

**Why it matters more now.** With KB-1 fixed, a webhook can drive a module
through a rule. The route's reachability is now the difference between "an
outside service can trigger automation" and "only something holding your admin
token can".

**Why it was not fixed here.** It is a **security decision, not a defect
report**, and it is not mine to make silently. Exempting the route widens the
unauthenticated attack surface from one liveness endpoint to one that publishes
onto the bus; leaving it makes the HMAC machinery's implied promise false. The
two options are:

1. **Exempt the route** and let the signature do its job. Correct if webhooks
   are meant to be reachable by outside services.
2. **Keep it and drop the promise** — say in the docs that webhooks are an
   internal ingestion route, and that the signature is defence-in-depth rather
   than the primary control.

**Where option 1 fails, and the mitigation.** An exempt route is reachable by
anyone who can reach the port, so the HMAC becomes the only control:
`NEXUSCORE_WEBHOOK_SECRET` becomes a credential of the same weight as the admin
token, and its rotation story (there isn't one) becomes load-bearing. It also
becomes a free unauthenticated way to fill the store — *mitigation:* rate-limit
the route, and note KB-5's cap now bounds memory growth.

**Refuse.** Leaving it ambiguous. Whichever is chosen, write it down next to
the route.

---

## KB-13
### An in-process module's `Start` context died when the HTTP response was written

**Status: FIXED.**

**Symptom.** `echo` reported `running` and echoed nothing, after being started
through `POST /api/v1/modules/echo/start`.

**Why.** The admin API passed the **HTTP request's** context into
`Module.Start`, while `main.go` passed a process-lifetime one. An in-process
module that derives long-running work from the ctx therefore died when the
response was written. Out-of-process modules were immune — they build their own
`context.Background()` — which is why this looked like an `echomodule` bug
rather than a route bug for a long time.

**The fix.** Both halves, as the entry always said it needed:

- `api.Config.BaseContext` carries a process-lifetime context, and
  `handleStartModule` passes it instead of `r.Context()`. `main.go` passes the
  signal context, so shutdown still reaches modules started over HTTP.
- `Module.Start`'s doc comment now states what the ctx means: it bounds
  *starting up*, and long-lived work must derive from `context.Background()`
  and be cancelled in `Stop`.

**Why it works.** The route fix makes the existing in-process module work. The
doc comment is what stops the next one making the same mistake — and it is the
half that would have been skipped, because the next module author reads the
interface and nothing else.

**Where the fix fails, and the mitigation.**

- **A module can still derive long-lived work from the ctx and now get away
  with it**, because the ctx happens to live as long as the process.
  *Mitigation:* the doc comment says not to rely on that. A module that does
  will break the day someone passes a scoped context again.
- **Shutdown now cancels the ctx of a module started over HTTP**, which is
  correct but is a behaviour change for anything that assumed otherwise.

**Refuse.** Fixing `echomodule` alone. The next in-process module makes the
same mistake for the same reason.

---

## KB-14
### Startup was serial and preceded the listener

**Status: FIXED.** Measured: `/healthz` answers in **13 ms** with a module that
takes the full 15 s to fail.

**Symptom.** Core took N × 15 seconds to open its port when N modules were slow
or failing.

**Why.** Order was: config → store → bus → secrets probe → module registration
→ signal handler → `StartAll` → **then** the HTTP listener. Each failing module
burned its full 15s dial timeout before the next was tried.

**The fix.** Open the listener **before** `StartAll`. `net.Listen` is called
synchronously (so a bind failure is reported here, with the port named, rather
than racing the rest of startup), then `http.Server.Serve` runs in a goroutine,
then modules start.

**Why it works.** It costs nothing and buys the thing that matters most during
a slow boot: `/healthz` answers, which is the one question a supervisor asks. A
module that is not up yet reads as `registered` rather than as a Core that is
down.

**Where the fix fails, and the mitigation.**

- **Startup is still serial.** N slow modules still take N × 15s to all be
  running; the port just answers throughout. *Mitigation:* the status endpoint
  shows progress. Concurrent `StartAll` is the other half and was left out
  because `StartAll` documents starting in registration order, and modules that
  publish at startup rely on the ordering.
- **The API is briefly live with modules not yet started.** A request that
  needs a module gets a `registered` status or a failure. *Mitigation:*
  intended, and strictly better than a closed port.

**Refuse.** Trimming the dial timeout. It trades a slow boot for a flaky one.

---

## KB-15
### Nothing restarts a module that failed at start, and nothing notices one that dies

**Status: OPEN.** Its two prerequisites (KB-3, KB-4) are now fixed.

**Symptom.** A module that failed to start stays failed until someone notices. A
folder on a removable drive goes away, the module goes unhealthy, and it never
recovers on its own even after the folder comes back — its watch is gone.

**Why.** `StartAll` isolates the failure and Core keeps serving, which is
correct. Recovery is a manual `stop` then `start`.

**The fix.** A supervised-restart policy, as a plan of its own: backoff, a
failure budget, and a rule for what "dead" means. **Both prerequisites are now
in place** — KB-3 makes "dead" answerable, and KB-4's guard means automatic
restart will no longer automate the wedge.

**Why it is not done.** It is a policy question with no obviously right answer:
how many failures before giving up, whether an unhealthy module should be
restarted or only a stopped one, and what happens to in-flight work. Guessing
at that in the middle of a defect sweep would produce a restart loop nobody
asked for.

**Where the fix will fail, and the mitigation.**

- **Restarting a module that is unhealthy for an external reason** — a network
  share that is down — is a restart loop that fixes nothing and hides the
  cause. *Mitigation:* a failure budget with exponential backoff, and stop
  restarting after N attempts rather than forever.
- **Restarting a module mid-work loses that work.** Particularly the AI module,
  where a completion in flight has already been paid for. *Mitigation:* keep
  the AI module's distinction — a failed completion is deliberately not
  retried.

**Refuse.** Retry loops bolted into individual modules. Plans D–H were each
explicitly told not to, and the reason holds: a module cannot know whether
restarting is safe.

---

## KB-16
### `pgstore` does not run its own migrations

**Status: OPEN.** Not fixed here, and the honest reason is that it could not be
tested.

**Symptom.** Setting `NEXUSCORE_DATABASE_URL` against a fresh database fails at
boot.

**Why.** Every file in `deploy/migrations/` — now `0001_init.sql` through
`0006_module_records_sync.sql` — is an operator step. Core's error messages say
so, which is the only thing saving this from being worse, and there are now
several of them: the rule engine, the scheduler and the Sync Manager each name
their own file when it is missing.

The Sync Manager makes this worse in one specific way worth knowing about. Its
migration has to be applied on **every node**, subscriber as well as publisher,
because logical replication matches columns by name. A subscriber missing
`sync_scope` does not fail at boot — it fails in its apply worker, a background
process whose errors reach only the PostgreSQL log, and the visible symptom is
a table that stays empty. Core checks for the column at startup and refuses
rather than let that happen, which converts the worst case into the ordinary
one, and does not make the migration any less manual.

**The fix.** A migration runner: a `schema_migrations` table, migrations
embedded in the `pgstore` binary with `go:embed`, applied either by an explicit
`nexuscore -migrate` command or at startup behind
`NEXUSCORE_DB_AUTO_MIGRATE=true`.

**Why it would work.** Embedding makes the binary self-sufficient (a deployment
does not need the repo's `deploy/` directory), and a tracking table makes it
idempotent and ordered. The explicit flag keeps schema change a decision rather
than something that happens on every restart.

**Why it is not done.** `go:embed` cannot reach outside its package directory,
so the SQL would have to be *copied* into `core/internal/store/pgstore/` with
`deploy/migrations/` kept for docker compose — two copies that will drift
unless a test asserts they are byte-identical. That is all buildable. What is
not available here is a PostgreSQL to run it against, and shipping an untested
migration runner is worse than shipping a documented manual step: the failure
mode of a broken migration runner is a half-migrated production database.

**Where the fix will fail, and the mitigation.**

- **Two copies of every `.sql` file.** *Mitigation:* a test that reads both
  directories and asserts byte equality; it fails the moment they diverge.
- **Auto-migrate on startup races two Cores starting together.** *Mitigation:*
  take a Postgres advisory lock around the run.
- **A migration that fails halfway leaves an unknown schema.** *Mitigation:*
  one transaction per migration, recorded only on commit.

**Refuse.** Auto-creating tables ad hoc from the store code. That is how schemas
drift between deployments.

---

## KB-17
### Losing `NEXUSCORE_SECRETS_KEY` is unrecoverable

**Status: BY DESIGN.** A property, not a defect. What was missing is the
operational half.

**Symptom.** Every secret in the file backend is permanently unreadable.

**Why.** The file store encrypts with that key and nothing else. There is no
escrow, no passphrase derivation, no recovery path — deliberately.

**The fix (operational).** Say it loudly at the point of use, and document
rotation: write the new key, re-`PUT` every secret, verify, retire the old
file. The values themselves cannot be migrated — you need the originals.

**Where that fails, and the mitigation.** Rotation requires knowing every
secret's *value*, and the API deliberately never returns one. *Mitigation:*
rotation is really re-provisioning; treat the upstream credential source (the
Discord developer portal, the provider console) as the system of record.

**Refuse.** Deriving the key from something "convenient" like the hostname or
the admin token. That trades an unrecoverable key for a guessable one.

---

## KB-18
### Module ids were unvalidated

**Status: FIXED.**

**Symptom.** None yet — which is why it survived so long.

**Why.** A module id is a bare string used to build env-var names, topic
prefixes and secret prefixes. Nothing validated it. A module named `a.b` would
produce `module.a.b.thing`, indistinguishable from module `a` publishing
`b.thing` — the id would silently redraw the namespace it exists to scope. A
leading dot produces secret keys that do not mean what they look like.

**The fix.** `module.ValidName` — `^[a-z][a-z0-9-]{0,63}$` — called from
`config.loadModules` (so a bad id is a boot error naming
`NEXUSCORE_MODULES`) and from `Manager.Register` (so no other path can slip one
past).

**Why it works.** Two call sites cover both entry points: configuration and
programmatic registration. The character set is chosen from what the id is
*used for*, not from taste — no dots because of topics, lowercase because of
env-var mangling being lossy (`envName` maps both `file.sync` and `file-sync`
to `FILE_SYNC`), and a leading letter because an id starting with a digit reads
badly in every one of those positions.

**Where the fix fails, and the mitigation.**

- **It is a breaking change for any existing deployment using a
  non-conforming id.** *Mitigation:* every module in this repo conforms; the
  error names the setting and explains why.
- **`envName` is still lossy**, so `file.sync` and `file-sync` would collide —
  except `file.sync` is now rejected outright. *Mitigation:* two ids differing
  only by `-` vs `_` are still not expressible, since `_` is rejected too.

**Refuse.** Relying on "nobody would do that" — the id is operator-supplied.

---

## KB-19
### `store.Store` carried two unrelated responsibilities

**Status: FIXED.**

**Symptom.** Adding a store backend meant implementing events *and* module
records; `pgstore`'s compile-time assertion broke the build until both existed.

**The fix.** `EventStore` + `RecordStore`, composed into `Store`. No behaviour
change, no call-site change — `Store` still has all four methods.

**Why it works.** The next responsibility becomes a *new interface* rather than
a fifth method every backend grows in lockstep. Rules already took that route
independently (`rules.Store` is its own interface satisfied by both backends as
a second interface on one type), so the pattern now has a worked example on
both sides of the split.

**Where the fix fails, and the mitigation.**

- **Nothing yet asks for only one half**, so the split is currently
  presentational. *Mitigation:* `rules.EventSaver` is the real precedent — the
  rule engine asks for exactly one method and gets it.
- **`module_records` still lacks `sync_scope` and `updated_at`** from the
  design. *Mitigation:* additive migration plus additive struct fields when the
  Sync Manager needs them; the interface should not change again.

**Refuse.** Widening `Store` again.

---

## KB-20
### Six near-identical modules and seven near-identical harnesses

**Status: OPEN**, and now the blocker for two other entries.

**Symptom.** Every cross-cutting fix — KB-10, KB-11's module half, the
lifecycle, the env-var names — has to be made six times, and will drift.

**Why.** A module may not import `core/internal/*`, and there is nowhere else
to put shared code, so each plan copied the previous one. `modules/ping`,
`discord`, `telegram`, `ai`, `obsidian` and `notepadpp` re-declare the spawn
env-var names and have the same `main.go` six times; `runState`, the teardown
ordering and the refuse-then-drain lifecycle are the same code five times.
`modules/notepadpp` is `modules/obsidian` with different nouns. The `core/cmd/*`
harnesses are the same program seven times over now.

**The fix.** A small helper under `proto/` — the one place both sides may
import — holding the env-var constants, a `Serve(ModuleServiceServer)` entry
point, the lifecycle, and **resubscribe-with-backoff plus the
`stream.Header()` wait**, which closes KB-10 and KB-11's remaining half for
every module at once. Then a second helper for "watch a folder, write into it
safely, do not echo yourself". Plus a shared "stand up real Core infrastructure
and register one out-of-process module" test helper for the harnesses.

**Why it is not done.** It is a refactor of six modules with no behaviour
change, which is a plan, not a sweep. Doing it badly in the middle of a defect
pass would risk six working modules to save future typing.

**Where the fix fails, and the mitigation.**

- **`proto/` currently contains only generated code.** Putting hand-written
  code there is a decision to make deliberately, not to slide into.
  *Mitigation:* a separate `proto/modulekit/` package makes the distinction
  visible, and regeneration never touches it.
- **A shared lifecycle makes every module fail the same way.** *Mitigation:*
  that is the point, but it means one bug reaches all six at once — which is
  the argument for the shared helper having the best test coverage in the repo.

**Refuse.** A seventh copy. Also refuse moving the shared code into
`core/internal/*` — the import ban is what keeps modules genuinely
out-of-process.

---

## KB-21
### Cosmetic

**Status: FIXED**, all five.

- **Doubled error prefix.** `config: config: NEXUSCORE_ADMIN_TOKEN is
  required` — `main.go` wrapped an error the `config` package already
  labelled. Now returned unwrapped.
- **An oversized `PUT /secrets/{key}` body was reported as `invalid JSON
  body`.** `decodeErrorMessage` now detects `*http.MaxBytesError` and says
  `request body is too large: the limit is 65536 bytes`. Malformed bodies still
  report as malformed. Applied to the rules routes too.
- **`config.Config.DatabaseURL`'s doc comment claimed Core refuses to start
  when it is set.** It has not since Plan B. Rewritten.
- **Stray build artefacts in the repo root** — a `telegram` binary and two
  empty `*-go-tmp-umask` files. Deleted.
- **Nine Go files cited two design documents that were not in the repo.** The
  reasoning they carried was load-bearing — it is why the bus drops rather than
  blocks, and why the signature comparison is constant-time. Recovered into
  **`docs/ARCHITECTURE.md`**, with every section marked *recovered* (the reason
  was written down somewhere in the code) or *inferred* (it was not). Every
  citation now points there.

**Where the last one fails, and the mitigation.** `ARCHITECTURE.md` is a
reconstruction, not the original. Anything the originals said that left no
trace in a comment is gone — specifically the numbered problem list in
`architecture-review.md`, of which only the subjects of "problem #1" and
"problem #7" are recoverable. *Mitigation:* the file says so in its own closing
section, and marks every claim's provenance. If the originals turn up they
supersede it.

---

## KB-22
### A rename is two events, and nothing correlates them

**Status: OPEN.** Module-level, documented in both folder modules' READMEs.

**Symptom.** Renaming a watched file produces a "removed" event for the old
path and a "created" event for the new one, with nothing saying they are the
same file.

**Why.** The OS reports the two halves independently. `fsnotify` does not
correlate them, and neither module tries.

**The fix.** Correlate on (size, hash, timestamp proximity) within a short
window and emit a single `moved` event carrying both paths.

**Where that fails, and the mitigation.** Two identical files renamed at the
same instant are indistinguishable, and a rename that also changes content
looks like a delete plus an unrelated create. Files above 8 MiB carry no hash
at all, so the correlation has nothing to match on. *Mitigation:* emit `moved`
only on a confident match and fall back to the two events otherwise — a
consumer must handle both shapes either way, which is most of the cost of the
feature.

**Refuse.** Guessing a rename from timing alone.

---

## KB-23
### Watch coverage gaps: network shares, queue overflow, bulk moves

**Status: OPEN, PARTLY INHERENT.**

**Symptom.** Three ways a watched folder changes without an event:

- **A folder on a network share may miss changes.** Filesystem notification is
  an OS facility; over SMB or NFS it is unreliable or absent.
- **An overflowed watch loses changes.** If the OS notification queue
  overflows, the missed changes are gone. The error is logged.
- **A folder moved into the watched tree wholesale is watched from then on, but
  the files already inside produce no events** — nothing scanned them, and the
  OS reports the folder's arrival, not its contents.

**Why `HealthCheck` does not catch it.** It reports the folder as reachable,
because it is. The module cannot tell a quiet folder from one whose changes it
is not being told about.

**The fix.** A periodic reconciliation scan: walk the tree, compare against
remembered state, emit events for anything that changed while nobody was
looking. This is the first real use for `SaveRecord`/`ListRecords` (KB-25).

**Where that fails, and the mitigation.** A scan of a large tree is expensive
and racy against live changes, and on a network share it is slow enough to be
its own problem. It also cannot distinguish "changed while we were not looking"
from "changed just now", so it will duplicate some events. *Mitigation:* make
the interval configurable and default it off; make the scan's events carry a
marker so a consumer can tell a reconciliation from a live change.

**Refuse.** Polling instead of watching as the default — it trades a rare gap
for constant I/O on every deployment.

---

## KB-24
### Payload conventions disagree across modules

**Status: OPEN.** Design finding.

**Symptom.** Four disagreements that interact:

- **Send-request field names.** `module.discord.send_request` is
  `{channel_id, content, reply_to_message_id}`;
  `module.telegram.send_request` is `{chat_id, text, reply_to_message_id,
  thread_id}`, with `content` accepted as an alias for `text`.
- **Change-event topic names.** Obsidian publishes `note_changed`, Notepad++
  publishes `file_changed`, and the payloads are identical. A consumer wanting
  "any watched file changed" must subscribe to two spellings of one idea.
- **Request/response correlation.** Only the AI module has a request→result
  pair. Neither `write_request` has one.
- **Paths and identifiers.** A path on the bus is folder-relative and
  forward-slash on every OS — this one *is* consistent, and is worth keeping.

**Why it matters more now.** A rule's `field`/`equals` condition matches on
payload field *names*. Two modules spelling the same idea differently means two
rules where one should do.

**The fix.** Pick one canonical spelling per idea, teach both modules the alias
in both directions, and document it in `proto/README.md`.

**Where that fails, and the mitigation.** Discord ids are snowflake **strings**
and Telegram chat ids are **int64** (or an `@username`), so a shared field has
to be a string or an opaque scalar, not a number — a genuine obstacle to a
single typed message. *Mitigation:* canonicalise the *names* and accept both
types on read; the rule engine already compares numbers by their literal text,
so a rule matching a chat id works either way.

**Refuse.** A breaking rename with no alias period.

---

## KB-25
### `SaveRecord`/`ListRecords` have no real consumer

**Status: OPEN.**

**Symptom.** None. Six modules in, the record half of `CoreService` is exercised
only by unit tests, so `module_records` is unproven against a real consumer.

**Why it matters.** The first plan that needs durable module state will be the
one that discovers whatever is wrong with it. Both folder modules had the most
plausible use — remembering which files they have seen across a restart — and
deliberately did not, because reconciliation was in neither scope.

**The fix.** Be the plan that uses it on purpose. KB-23's reconciliation scan is
the natural first consumer.

**Where that fails, and the mitigation.** `module_records` has no update and no
delete — only insert and list — so "remembered state" grows forever and the
current state is the newest row per key, computed on read. *Mitigation:* fine
for a modest file count; anything larger needs the interface widened, which
KB-19's split now makes an additive change rather than a lockstep one.

---

## KB-26
### The keyring secrets list only shows keys written through the API

**Status: BY DESIGN.** Documented in `web/README.md`; recorded here so it is not
rediscovered as a bug.

**Symptom.** With the OS keyring backend, a credential placed in the keyring out
of band does not appear in `GET /api/v1/secrets`.

**Why.** The OS keyring APIs offer no portable enumeration, so the store keeps
its own index of keys it wrote.

**Where a fix would fail.** Platform-specific enumeration exists on some
backends and not others, so "list everything" would work differently on Windows,
macOS and Linux — which is worse than a consistent, documented limitation.
*Mitigation:* write credentials through the API.

---

## KB-27
### Message length is not pre-validated in either chat module

**Status: OPEN, MINOR.**

**Symptom.** An over-long message costs a request and comes back as a `400` in
the module's log. Discord's limit is 2000 characters, Telegram's 4096; both
modules only check for non-empty.

**The fix.** Check the length before sending, and publish a failed-result event
rather than logging.

**Where that fails, and the mitigation.** The limits are the provider's and can
change; a client-side limit that is stricter than the provider's silently
refuses valid messages. *Mitigation:* validate against a constant that is
easy to find and update, and treat the provider's `400` as authoritative when
they disagree. Splitting a long message is a separate decision, not a fix.

---

## KB-28
### AI token usage is discarded, so no spend cap can be denominated in money

**Status: OPEN**, and it is what stops KB-2 being a real budget.

**Symptom.** The provider's `usage` block is ignored; the result event carries
the completion, not what it cost.

**Why it matters.** KB-2's limits count *actions*. An action's cost varies by
model and token count, sometimes by orders of magnitude, so "60 actions a
minute" is only loosely a spending limit.

**The fix.** Read `usage` from the provider response, put it on
`module.ai.completion_result`, and let the rule engine (or whatever owns the
budget) accumulate it against a currency ceiling.

**Where that fails, and the mitigation.** Not every provider returns usage, and
none of them return a price — the model-to-price mapping would have to live in
configuration and would go stale. Costs are also known only *after* the spend,
so a budget can be exceeded by one request. *Mitigation:* treat the ceiling as
"stop after", not "never exceed", and fall back to an action count when usage is
absent. That is still far better than what exists.

---

## KB-29
### `autotest.sh` failed a green tree and printed another run's output as the reason

**Status: FIXED.**

**Symptom.** Every step of the suite reports `FAIL`, and the diagnostic printed
under each failure is output from a *different* check, or from a previous run.
The commands themselves pass when run by hand.

**Reproduce.** Leave behind an `/tmp/autotest.out` this user cannot write — a
run by another user on a shared box, a root-owned leftover from a container, or
just:

```bash
printf 'PASS: notepadpp module honours the contract\n' > /tmp/autotest.out
chmod 444 /tmp/autotest.out
./autotest.sh
```

Observed, with `go vet` exiting 0 when run directly:

```
== 2. go vet ==
/path/autotest.sh: line 81: /tmp/autotest.out: Permission denied
FAIL  go vet nexuscore/core/...
      PASS: notepadpp module honours the contract
```

**Why.** `autotest.sh` was careful with its build directories — every step used
`BINDIR="$(mktemp -d)"` — and then sent all 68 output redirections to one fixed
path, `/tmp/autotest.out`. When the redirect is refused, the shell never runs
the command, `run()` sees a non-zero status and calls `bad`, and the `sed` that
prints the diagnostic reads whatever is already in the file. The suite is
reporting on a file it did not write.

Two runs at once produce the same class of failure without any permission
problem: each overwrites the other's evidence, so a real failure gets explained
by an unrelated step's output. Nothing in the script notices, because a
redirection failure is a property of the shell's line, not of the command.

**The fix.** One `mktemp` per run, with a trap:

```bash
OUT="$(mktemp "${TMPDIR:-/tmp}/autotest.XXXXXXXX")" || exit 1
trap 'rm -f "$OUT"' EXIT INT TERM
```

and every `/tmp/autotest.out` replaced by `"$OUT"`.

**Why it works.** It removes the sharing, which is the whole defect — the file
cannot be another user's, cannot be left over, and cannot be a concurrent run's,
because it did not exist before this run started. `mktemp` also *fails loudly*
if the temp directory is unusable, so the one remaining way to lose the output
file now stops the suite with a message instead of failing sixteen steps with
someone else's text. Honouring `TMPDIR` means a sandbox with a private temp
directory works without a workaround.

**Why it was not caught sooner.** On a single-user machine that never crashes
mid-run, the fixed path is *indistinguishable from correct*: the file is created
on first use, overwritten by every step, and nobody else ever touches it. The
failure needs a second user, a stale root-owned file, or two concurrent runs —
none of which happens on the laptop where the suite is normally run. It was
found by running the suite as a different user against a `/tmp` that already had
the file in it.

**Where the fix fails, and the mitigation.**

- **A read-only or full `TMPDIR` still stops the suite** — but now at the first
  line, with `autotest: could not create a temporary file in …`, rather than
  sixteen steps later. *Mitigation:* that is the intended behaviour; set
  `TMPDIR` to somewhere writable.
- **`trap … EXIT` does not run on `SIGKILL`**, so a `kill -9` leaks one file.
  *Mitigation:* it is a uniquely-named zero-to-few-KB file in the temp
  directory, which is exactly what temp directories are cleaned for — and,
  unlike the old fixed name, a leaked one cannot poison the next run.
- **The suite's *other* temp usage is unchanged.** Each step still does
  `BINDIR="$(mktemp -d)"` and `rm -rf` it on the happy path only, so an
  interrupted run leaks a build directory. *Mitigation:* separate defect, same
  shape, and the trap is now the obvious place to fix it when someone cares.

**Refuse.** Adding `rm -f /tmp/autotest.out` at the top of the script. It does
not help — the file that cannot be written also cannot be unlinked from a sticky
`/tmp` you do not own — and it makes two concurrent runs worse, not better, by
having each delete the other's file mid-run.

---

## KB-30
### `OPERATIONS.md` described a Core that had not existed for three plans

**Status: FIXED.**

**Symptom.** The document an operator is told to read for day-to-day running
contradicted the code, the other documents, and `defectcheck`, in the same
section.

**Reproduce.** Read `docs/OPERATIONS.md` §4 against the code:

| §4 claimed | Actually |
| --- | --- |
| `memstore` is "**unbounded** — no cap and no eviction" | `DefaultMaxEvents` = 10,000, evicts oldest-first (**KB-5**, *FIXED*, asserted by `defectcheck`) |
| "**There is no rules API.**" | Five routes in `core/internal/api/rules.go`, registered in `server.go`, exercised by `smoke-test.sh`, and `SETUP.md` tells you to use them |
| "when something calls `Reload()` (**nothing does yet**)" | `reloadRules` is called after every rules-API write, in three places |
| missing `0002`/`0003` means "Core **exits at boot**" | `pgstore.Open` connects and pings and touches no table; a Core with *no* migrations boots, serves and answers `/healthz` 200, then fails on the first `GET /api/v1/events` |

```bash
grep -n 'api/v1/rules' core/internal/api/server.go   # five routes
grep -rn 'reloadRules' core/internal/api/rules.go    # three call sites
grep -n 'no rules API' docs/OPERATIONS.md            # the claim
```

**Why.** Every one of these was true when written. `memstore` really was
unbounded until KB-5; there really was no rules API until Plan I closed KB-1.
The sentences were never revisited, because a merge updates the *plan's* section
of `REFERENCE.md` and adds a `ROADMAP.md` part — there is no step that asks
"which existing paragraph does this make false?". `KNOWN_BUGS.md` is executable
and stayed right; the prose around it drifted.

The boot-fatality claim is a different error: an over-generalisation from the
two components that *do* load at startup (the rule engine and the scheduler,
which really do fail boot without `0003` and `0004`) to the store, which does
not.

**The fix.** Correct each claim against the code, and state what the operator
actually needs to know in place of the old sentence — for `memstore` that is not
"it is bounded now" but "it **silently drops the oldest history** at 10,000, and
`Evicted()` is the only thing that says how much."

**Why it works.** The replacement text is falsifiable in the same way the
original was, and each entry names the KB or the file that makes it checkable,
so the next person to read it can re-run the check rather than trust the prose.

**Why it was not caught sooner.** Nothing tests prose. `defectcheck` executes
`KNOWN_BUGS.md` and is the reason that file is trustworthy; `OPERATIONS.md`,
`SETUP.md` and `TESTING.md` have no equivalent, and a claim there can be false
for as long as nobody re-derives it.

**Where the fix fails, and the mitigation.**

- **This corrects the instances found, not the mechanism.** The next merge can
  falsify a paragraph the same way. *Mitigation:* the real fix is a merge
  checklist item — "grep the prose docs for the behaviour this plan changed" —
  and, better, moving the falsifiable claims into `defectcheck` where they can
  fail the build. Two of the four here are now checked (see KB-31 and
  `defectcheck`'s `KB-30` case).
- **A doc check cannot cover claims needing PostgreSQL**, which is exactly the
  boot-fatality row. *Mitigation:* `defectcheck` reports it `NOT CHECKED` with
  the reason, the convention this file already uses.

**Refuse.** Deleting the paragraphs instead of correcting them. The operational
facts underneath — history *is* lost, migrations *are* manual — are real and
still need saying; it is the specifics that rotted.

---

## KB-31
### `?limit=` silently returns 100 while three other places promise "no limit"

**Status: PARTLY FIXED.** The documentation is corrected. The silent
substitution is **OPEN, by decision**.

**Symptom.** `GET /api/v1/events?limit=0` returns 100 events, not the full
history. So do `limit=-1`, `limit=abc` and an overflowing number. Nothing in the
response says it was truncated.

**Reproduce.** Against a store holding more than 100 events:

```
limit=-1                         status=200 -> 100 events
limit=0                          status=200 -> 100 events
limit=abc                        status=200 -> 100 events
limit=99999999999999999999       status=200 -> 100 events
limit=5&limit=9                  status=200 ->   5 events
limit=10000                      status=200 -> 150 events
```

**Why.** `handleListEvents` sets `limit := 100` and only overwrites it when
`strconv.Atoi` succeeds *and* returns a positive number. Everything else falls
through to the default. Meanwhile `store.Store.ListEvents`, `ListRecords` and
`proto/module.proto` all document `limit <= 0` as "no limit", and both
`OPERATIONS.md` and `TESTING.md` §12.5 restated the store's contract as though
it were the HTTP one. The layers disagree, and the HTTP layer disagrees
*silently* — a caller that asks for everything is given 100 with a `200`.

**Why it survived.** The manual procedure that was supposed to catch it could
not. `TESTING.md` §12.5 ran those queries against a freshly started Core, and
below 100 events the two behaviours are identical — `limit=0` returns every
event there is, and the wrong claim looks confirmed. Demonstrated:

```
store has  50 events; ?limit=0 returned  50 -> doc LOOKS true
store has 250 events; ?limit=0 returned 100 -> doc IS FALSE
```

§12.5 now seeds 150 events before asking.

**The fix, in two halves.**

*Done:* both documents now state the real behaviour, and `defectcheck` asserts
it, so the prose cannot drift back.

*Not done:* rejecting a malformed `limit` with `400` instead of substituting
100. A client that sends `limit=abc` has a bug, and answering `200` with a
plausible-looking body hides it.

**Why the second half would work, and why it is not implemented.** It would work
because silently discarding a caller's explicit parameter is the actual defect —
the value 100 is a fine default, but it should not be the answer to input that
was *meant* to say something else. It is not implemented because it is a
breaking change to a shipped API contract, and this is a defect sweep rather
than a versioning decision. `limit=0` is the sharp case: the store layer defines
it as "no limit", so a caller could reasonably be sending it *deliberately*, and
turning it into a `400` would break a caller that is arguably right while
"fixing" one that is arguably wrong. Making `limit=0` mean "no limit" instead is
worse — an unbounded response is a footgun, which is presumably why the default
exists.

**Where that fix will fail, and the mitigation.**

- **`limit=0` is ambiguous between the two contracts.** *Mitigation:* pick one
  and write it into `store.Store` as well, so there is one meaning; the
  defensible choice is that HTTP has a maximum page size and `limit=0` means
  "the default", stated rather than implied.
- **A `400` can break a client that currently works.** *Mitigation:* the only
  in-repo client (`web/src/api/client.js`) always sends a positive integer, and
  `smoke-test.sh` sends none — so the blast radius inside this repo is zero, and
  the change belongs in whatever release note covers the next API change.
- **Correcting the docs does not stop the truncation.** *Mitigation:* that is
  the point of leaving this PARTLY FIXED; an operator who now knows to write
  `?limit=10000` gets what they wanted today.

**Refuse.** Raising the default to something large so the problem "goes away".
That trades a visible cap for an unbounded response and does nothing about the
silence, which is the part that matters.

---

## KB-32
### Migrations added after your first `docker compose up` are never applied, and the files said they were

**Status: FIXED** (documentation and the compose file). The mechanism is
Postgres's and is not ours to change.

**Symptom.** A developer using `deploy/docker-compose.dev.yml` pulls a branch
that adds a migration, restarts, and the new table is not there. With
`0004_schedules.sql` this is a boot failure naming the file; with
`0005_tasks.sql` it is silent until a module reports a task; with
`0006_module_records_sync.sql` it is a boot failure only if
`NEXUSCORE_SYNC_ENABLED` is set, and otherwise nothing, because nothing reads
the columns.

The same volume mechanism now also hides a `command:` change. `wal_level=logical`
was added to the compose service for the Sync Manager, and unlike a migration
that one *does* take effect on the next `up` — but only after a `down` that
recreates the container. A developer who restarts the container without
recreating it gets a Postgres still running `wal_level = replica`, which Core
reports at startup as a refusal to sync.

**Reproduce.**

```bash
docker compose -f deploy/docker-compose.dev.yml up -d   # creates the volume, runs 0001..0003
git pull                                                # 0004, 0005 arrive
docker compose -f deploy/docker-compose.dev.yml down
docker compose -f deploy/docker-compose.dev.yml up -d
psql "$NEXUSCORE_DATABASE_URL" -c '\dt'                 # no schedules, no tasks
```

**Why.** The compose file mounts `./migrations` at
`/docker-entrypoint-initdb.d`, and the official `postgres` image runs that
directory **only when its data directory is empty**. The data lives in the named
volume `nexuscore-postgres-data`, which survives `docker compose down`. So the
directory is read exactly once, on the very first `up`, and every migration
added afterwards is skipped forever.

What made this a defect rather than a property of Postgres is that four
migration files told the reader the opposite — *"docker compose picks up every
file in this directory automatically"* — with no qualifier. That sentence was
written when `0002` was the newest file and there was no "afterwards" yet, and
it was copied forward into `0003`, `0004` and `0005`.

**The fix.** Say when it applies, and give the command for when it does not.
Every migration file's header now reads "docker compose applies this only when
it creates the database for the first time"; `0002_module_records.sql` carries
the full explanation and the others point at it; and the compose file itself
carries the upgrade recipe at the mount point where someone will actually see
it:

```bash
for f in deploy/migrations/*.sql; do psql "$NEXUSCORE_DATABASE_URL" -f "$f"; done
```

**Why it works.** Every migration in this repo is idempotent — `CREATE TABLE IF
NOT EXISTS`, `CREATE INDEX IF NOT EXISTS` — so re-running the whole directory is
safe and needs no bookkeeping about which have run. That makes the recipe a
single copyable line rather than a procedure, which is what gets used.

**Why it was not caught sooner.** Whoever added `0004` and `0005` ran them by
hand with `psql`, because that is what the second half of the same sentence
tells you to do. The automatic path is only exercised by someone bringing a
database up from nothing, and for them it works perfectly.

**Where the fix fails, and the mitigation.**

- **It is still a manual step, which is KB-16.** *Mitigation:* none here; this
  entry makes the documentation honest, and KB-16 is the entry for making the
  step unnecessary. When a migration runner exists this whole class disappears.
- **`docker compose down -v` re-runs everything and destroys the data.**
  *Mitigation:* offered only for the dev database this compose file describes,
  and labelled as destructive at the point it is offered.
- **A non-idempotent migration would break the loop.** *Mitigation:* all five
  are idempotent today; the convention is now stated at the foot of
  `0002_module_records.sql`, and it is cheap to keep.

**Refuse.** Removing the `/docker-entrypoint-initdb.d` mount because it is
"misleading". It is the thing that makes a first-time setup work with one
command, and the problem was the sentence describing it, not the mount.

---

## Where these came from

| Source | What it contributed |
| --- | --- |
| `AUDIT.md` | A-1→A-3, B-1→B-5, C-2/C-4/C-5, D-3 — a design review as of the Plan D merge, with reproductions |
| `RUNBOOK.md` §4, §8 | The five traps and the defect status table, reproduced against a running Core |
| `PLAN_BDEFGH_MERGE.md` | The lineage's view: which defects each module plan collided with |
| `PLAN_I_MERGE.md` | KB-1's remaining half, and KB-2/KB-9 escalating from hypothetical to reachable |
| Module READMEs | KB-22 through KB-28 — the *Known limits* sections, which were never in this register |
| `web/README.md` | KB-26 |
| This sweep | Fixes and regression checks for KB-1..KB-8, KB-13, KB-14, KB-18, KB-19, KB-21; `defectcheck` |
| The Plan K sweep | KB-29 through KB-32 — the test harness, the compose migrations, and two documents that had drifted away from the code they describe |
| The Plan M merge | No new entries. It found one defect in its own harness — the startup log wrote a peer's database password, because Plan L logged peer addresses and Plan M turned a peer address into a connection string — and fixed it in the same change (`sync.RedactPeerAddr`), so it was never a shipped defect. It also widened KB-16 and KB-32 above, which is where its operational cost lands. |
| The Plan N merge | Two entries, KB-33 and KB-34, both open and both known before the code was written. KB-33 is the one that matters: the workflow engine can publish into a module that charges per event, and KB-2's limits live inside `rules.Engine` where it cannot reach them. KB-34 is a documented compromise rather than an oversight — four of five modules publish no result, so a step against one of them cannot mean more than "the request was sent". |

---

## KB-33
### A workflow step bypasses the rule engine's spend limits entirely

**Status: OPEN.** Known before Plan N was written, and shipped anyway with the
switch off by default. It is the sharpest thing Plan N leaves behind.

**Symptom.** `GET /api/v1/rules/budget` reports actions well under the limit
while a paid module is being asked for completions as fast as a trigger matches.
Nothing refuses, nothing counts, and nothing appears in the rule engine's
`Refused`.

**Reproduce.** Needs Postgres and `0007_workflows.sql`.

```bash
export NEXUSCORE_RULES_ENABLED=true NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE=1
export NEXUSCORE_WORKFLOWS_ENABLED=true
./nexuscore

# A workflow whose step targets the module that costs money.
curl -sS -X POST localhost:8080/api/v1/workflows \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"trigger":"webhook.*","steps":[{"module_id":"ai","action":"completion"}]}'

# Publish twenty webhooks. The rule engine's limit is one action per minute.
# Twenty module.ai.completion_request events appear anyway.
curl -sS localhost:8080/api/v1/rules/budget \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"   # actions: 0
```

**Why.** KB-2's rate limit and total ceiling are fields on `rules.Engine` —
`perMin`, `maxTotal`, `allow()` — consulted by `rules.Engine.act` and by nothing
else. `workflows.Engine.runStep` publishes directly onto the bus. When KB-2 was
argued, the limit was said to belong "on whatever gains the ability to publish
requests", and at the time there was exactly one such component. There are now
two, and the limit is on one of them.

`NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` is not a substitute. It bounds how
many runs are *in flight*, not how many requests get published: 16 concurrent
runs of a five-step workflow is 80 requests, repeatedly, for as long as the
trigger keeps matching. A fire-and-forget step completes in microseconds, so the
concurrency ceiling is not even a throttle.

**The fix.** Lift the limiter out of `rules.Engine` into a small type both
engines hold — a `Limiter` with `Allow() (bool, string)` and the counters behind
`GET /api/v1/rules/budget`, constructed once in `main.go` and passed to both.
The engines keep their own `Refused` counts; the budget becomes one number for
the Core rather than one per component.

**Why it works.** It puts the limit where the argument always said it belonged:
on the boundary between "something in Core decided to act" and "a module was
asked to spend money", which is one boundary crossed by two callers. It is
additive — neither engine's behaviour changes when it is the only publisher —
and it makes the next publisher free instead of making it the third place to
copy the counters into.

**Why it was not done sooner.** Plan N's scope was the workflow engine, and
refactoring the rule engine's internals is Part 3's work, not Part 8's. Doing it
inside this plan would have meant changing a component the plan did not name in
order to ship one it did.

**Where the fix fails, and the mitigation.** A shared limiter makes one runaway
workflow starve the rules that were behaving — which is correct for a *spend*
ceiling and wrong for a fairness one, and this is a spend ceiling. It also still
counts actions rather than money (KB-28). *Mitigation:* keep the per-component
`Refused` counters so "who used the budget" is answerable, and leave
`NEXUSCORE_WORKFLOWS_ENABLED` off by default until it exists.

**Refuse.** Giving the workflow engine its own second limit with its own second
environment variable. Two independent budgets do not add up to a budget: the
question an operator has is "how much will this Core spend", and two numbers
that each refuse separately cannot answer it. Equally refuse treating
`MAX_CONCURRENT_RUNS` as the spend control and documenting it as one.

---

## KB-34
### A workflow step against a module that publishes no result always "succeeds"

**Status: OPEN, BY DECISION.** The alternative makes the engine unusable with
four of five modules.

**Symptom.** A workflow's Discord step is recorded as successful and the next
step runs, when Discord is stopped, misconfigured, or failed the send. The run
reads `done`.

**Reproduce.**

```bash
# A workflow whose first step targets a module that is not running.
curl -sS -X POST localhost:8080/api/v1/workflows \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"trigger":"webhook.*","steps":[
        {"module_id":"discord","action":"send"},
        {"module_id":"obsidian","action":"write"}]}'

# Trigger it with every module stopped. Both steps "succeed"; the run is done.
curl -sS localhost:8080/api/v1/workflows/runs \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
```

**Why.** A step's outcome is decided by its result event, and `Step.ResultTopic`
is optional because only the AI module publishes one. Discord, Telegram,
Obsidian and Notepad++ answer a request with nothing — no result topic, and
deliberately no change event for their own write, which would be an echo loop.
So for those four, the only thing the engine can observe is that the request
reached the bus, and that is exactly what it reports.

This is the same gap `ROADMAP.md` part 1 has recorded since Plan H ("a
`write_request` is still not acknowledged"). Plan N did not create it; it made
it load-bearing, because a rule that fires into a silent module was never
claiming the module did anything, and a workflow step is.

**The fix.** Give the four modules result topics. `ROADMAP.md` part 1 already
specifies how: add `write_result` to **both** folder modules in the same change,
with Plan F's correlation rule verbatim — `request_id` when the publisher
supplied one, otherwise the request event's id, and always `event_id`. Then a
workflow step sets `result_topic` and `result_field`/`result_failure_value` and
the outcome becomes real. No engine change: the field already exists and is
already honoured.

**Why it works.** It fixes the cause rather than the symptom. The engine's
question — "did the module do it?" — is only answerable by the module, and every
other design (a timeout that assumes success, a health check before the step, an
optimistic ack from Core) answers a different question and calls it the same
name.

**Why it was not done sooner.** It is four modules' work across Parts D, E, G
and H, and Plan N's scope was the engine. Building it inside this plan would
have meant changing four components the plan did not name.

**Where the fix fails, and the mitigation.** A result topic tells you the module
*accepted and performed* the local action, not that Discord's API delivered the
message to a human, and not that the file survived the disk. *Mitigation:* say
what the result means in each module's README, and keep `StepResult`'s
distinction between a confirmed step and a fire-and-forget one visible wherever
runs are shown — "succeeded (unconfirmed)" is honest; "succeeded" is not.

**Refuse.** Making `result_topic` required, which removes four of five modules
from every workflow. Equally refuse having Core synthesize a result event on the
module's behalf: Core does not know whether the module did anything, and an
acknowledgement invented by the component that asked is not an acknowledgement.
Also refuse treating "the module is registered and running" as confirmation —
`module.Manager` records status, and KB-3 is the entry about how much that used
to be worth.

The originals are kept at the repo root as history. `AUDIT.md` in particular is
explicitly scoped "as of the Plan D merge" and its counts are stale by design —
this file carries the current ones, and `core/cmd/defectcheck` keeps them
honest.
