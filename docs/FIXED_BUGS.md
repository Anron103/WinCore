# FIXED_BUGS — defects that are closed, and why they stay closed

Twenty-six entries: fourteen split out of `KNOWN_BUGS.md`, and twelve found and
closed during verification sweeps after the split. Split out so that file could
answer *what is broken now* without two dozen closed cases in front of it.

**Do not delete these.** Each one is load-bearing in three ways:

1. **`core/cmd/defectcheck` asserts every one of them still holds.** If a check
   here fails, a fix was undone — the entry is how you find out what the fix
   was for. Deleting the entry orphans real test code.
2. **Source comments cite them by number.** Twenty-odd Go files carry
   `docs/KNOWN_BUGS.md KB-N` next to the line that implements the fix. The
   index in [KNOWN_BUGS.md](KNOWN_BUGS.md) forwards every number here.
3. **Each records the tempting non-fix** in its *Refuse* section. That is the
   part that stops the same defect being reintroduced by someone solving it a
   second time, worse.

An entry leaves this file only if the feature it concerns is deleted outright —
and then its `defectcheck` case goes with it, in the same change.

| Ref | What | Verified by |
| --- | --- | --- |
| [KB-1](#kb-1) | Nothing could publish a request into a module's namespace | **FIXED** | `defectcheck`, `smoke-test.sh`, `rulescheck` |
| [KB-2](#kb-2) | No quota or budget cap on rule-driven actions | **FIXED** | `defectcheck` ×2 |
| [KB-3](#kb-3) | `status: running` was a memory, not an observation | **FIXED** | `defectcheck` |
| [KB-4](#kb-4) | Starting a running module wedged it permanently | **FIXED** | `defectcheck` ×2, `smoke-test.sh` |
| [KB-5](#kb-5) | `echo` doubled every event; the store was unbounded | **FIXED** | `defectcheck` ×3 |
| [KB-6](#kb-6) | One SSE client ate the whole shutdown budget | **FIXED** | `defectcheck`, measured live |
| [KB-13](#kb-13) | An in-process module's `Start` context died with the response | **FIXED** | `defectcheck` |
| [KB-14](#kb-14) | Startup was serial and preceded the listener | **FIXED** | measured live: 13 ms vs 15 s |
| [KB-18](#kb-18) | Module ids were unvalidated | **FIXED** | `defectcheck` |
| [KB-19](#kb-19) | `store.Store` carried two unrelated responsibilities | **FIXED** | compiles; no behaviour to check |
| [KB-21](#kb-21) | Cosmetic: error prefixes, body messages, stale comments, missing docs | **FIXED** | `defectcheck` ×2 |
| [KB-29](#kb-29) | `autotest.sh` failed a green tree and blamed another run's output | **FIXED** | reproduced live, then `defectcheck` |
| [KB-30](#kb-30) | `OPERATIONS.md` described a Core that had not existed for three plans | **FIXED** | `defectcheck` ×3 |
| [KB-32](#kb-32) | Migrations added after the first `docker compose up` are never applied | **FIXED** (docs) | not checked — needs Docker |
| [KB-35](#kb-35) | `defectcheck` reported a missing file as a regression | **FIXED** | `root_test.go` ×5, `autotest.sh` step 17 ×2 |
| [KB-36](#kb-36) | A crash mid-write to the secrets file lost every credential | **FIXED** | `secrets` package tests ×13 |
| [KB-45](#kb-45) | A module's identity was compiled in, so one template could not serve two instances | **FIXED** | `identity_test.go` ×5, `scenario-test.sh` ×4 |
| [KB-47](#kb-47) | A workflow test's own noise evicted the event it was waiting for | **FIXED** | `-count=20`: 7/20 fail before, 0/20 after |
| [KB-48](#kb-48) | `scenario-test.sh` compared a Windows pid against bash's job number | **FIXED** | step 20 prints the pid it matched |
| [KB-49](#kb-49) | A write request with no `content` field wrote an empty file over your data | **FIXED** | `defectcheck`, `scenario-test.sh` step 9 |
| [KB-50](#kb-50) | A module's settings were compiled in, so two instances shared one folder | **FIXED** | `defectcheck`, `modulekit` tests, `scenario-test.sh` step 11 |
| [KB-51](#kb-51) | A lock naming a recycled pid refused every future boot | **FIXED** | `defectcheck`, `instance` tests ×2 |
| [KB-52](#kb-52) | Running the test suite wrote into the developer's real credential store | **FIXED** | `defectcheck`, `scenario-test.sh` step 2 |
| [KB-63](#kb-63) | Every document told you to build module binaries that no longer exist | **FIXED** | `defectcheck`, `windows_test.ps1` 5/5 — Windows 11, 2026-08-19 |
| [KB-64](#kb-64) | Git Bash rewrote the secrets key, and Core blamed the operator | **FIXED** | `secrets` tests ×4, `scenario-test.sh` 42/42 |
| [KB-65](#kb-65) | Two documents were deleted with fifty-three references still pointing at them | **FIXED** | `defectcheck` ×5 |

Bodies are verbatim from the register; nothing was rewritten in the move.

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
The sentences were never revisited, because a merge adds a `ROADMAP.md` part and
nothing asks "which existing paragraph does this make false?". `KNOWN_BUGS.md` is executable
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
  `defectcheck`'s `KB-30` case). A third class joined them on 2026-08-10: the
  suite counts the documents quote. `autotest.sh` had grown a 21st step while
  six documents still said 20 and `OPERATIONS.md` said 12, and `defectcheck`
  had grown from 24 checks to 34 while §0.2 still quoted 24 — the number a
  session compares its own run against.
- **A doc check cannot cover claims needing PostgreSQL**, which is exactly the
  boot-fatality row. *Mitigation:* `defectcheck` reports it `NOT CHECKED` with
  the reason, the convention this file already uses.

**Refuse.** Deleting the paragraphs instead of correcting them. The operational
facts underneath — history *is* lost, migrations *are* manual — are real and
still need saying; it is the specifics that rotted.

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

## KB-35
### `defectcheck` reported a missing file as a regression, in the tool that adjudicates every other entry

**Status: FIXED.** Found by running `defectcheck` from `/tmp` during a
verification sweep, not by a check — nothing was looking at this.

**Symptom.** Run from anywhere other than the repository root, `defectcheck`
prints three failures against fixes that are not broken:

```console
$ cd /tmp && ./defectcheck
KB-29 FIXED FAIL  autotest.sh gives each run its own output file
             read autotest.sh: open autotest.sh: no such file or directory
KB-30 FIXED FAIL  the rules API exists, so OPERATIONS.md may not say otherwise
KB-30 FIXED FAIL  pgstore.Open touches no table, so a missing one is not a boot failure
FAIL: 3 of 24 checks did not hold
```

`FIXED FAIL` has exactly one documented meaning: *a fix was undone*. Three green
fixes therefore looked like regressions, and the tree looked like it had rotted.

**Reproduce.** `go build -o /tmp/dc nexuscore/core/cmd/defectcheck && cd /tmp && ./dc`

**Why.** Four checks read repository files — `autotest.sh`,
`core/internal/api/server.go`, `core/internal/store/pgstore/pgstore.go`,
`docs/OPERATIONS.md` — through a `repoFile` helper that walked up from the
working directory looking for `go.work`. The walk was right. Its **fallback**
was not:

```go
	return rel   // walk failed: hand back the bare relative path
```

`os.ReadFile("autotest.sh")` then ran against whatever directory the process
started in. The resulting `no such file or directory` was returned as a check
*error*, and a check error is rendered as `FAIL` — a verdict about the code,
not about the harness. The helper's own comment said the walk existed "rather
than failing with a confusing `no such file`", which is precisely what the
fallback produced. It had been true since the helper was written.

**The fix.** Resolve the root **once, in `main`, before any check runs**, and
refuse to continue without it:

- `findRepoRoot(from, override)` returns `(string, error)` — never a fallback.
- `main` calls it first and, on failure, prints an actionable message and exits
  **2**, distinct from `1` = "a check did not hold".
- `NEXUSCORE_REPO_ROOT` overrides the walk, and is itself validated: an
  override with no `go.work` in it is rejected by name rather than used.
- `repoFile` joins against the resolved root and is now always absolute.

**Why it works.** It removes the state in which a check can run against the
wrong filesystem. Either the root is known and all four file-reading checks are
meaningful, or it is not and none of them run. The distinct exit status is what
lets `autotest.sh` tell "defectcheck refused" apart from "a defect came back" —
a distinction the caller could not previously make, because both were exit 1.

**Why it was not done sooner.** `autotest.sh` always ran it from the repository
root, so the fallback was never taken in the one path anybody exercised. It
surfaced the first time someone built the binary into a temp directory and ran
it by hand, which is the natural way to run a single check while working on it.

**Where the fix fails, and the mitigation.**

- **A `go.work` in an unrelated parent directory is still accepted.** Someone
  with `~/go.work` gets `~` as the root and four checks read files that are not
  there — the same class of failure, one directory further out. *Mitigation:*
  the failure is now loud (`read autotest.sh` against an absolute path that is
  visibly wrong) instead of relative and ambiguous. A stricter check — require
  `core/`, `docs/` and `autotest.sh` alongside `go.work` — would close it, and
  is worth doing if it ever bites.
- **It does not make the checks independent of the filesystem.** Four of them
  still assert things about source text, so they still need a checkout.
  *Mitigation:* that is inherent — KB-29 and KB-30 are defects *in the tooling
  and the prose*, and the only way to check prose is to read it.
- **Exit 2 is a convention, not an enforced type.** Anything parsing exit
  statuses has to know it. *Mitigation:* `autotest.sh` asserts the exact value,
  so a change to it fails the suite rather than silently reinterpreting a
  refusal as a pass.

**Refuse.** Making the four file-reading checks "skip when the file is missing".
That converts a loud wrong answer into a quiet one: the suite would go green
having checked twenty of twenty-four things, and KB-29 and KB-30 — both of
which exist *because* nothing was executing the prose — would rot again with
nothing to notice. Equally refuse hard-coding the root at build time with
`-ldflags`, which makes the binary non-relocatable and breaks `go run`.

**Verified by** `go test nexuscore/core/cmd/defectcheck` (five cases in
`root_test.go`) and two assertions in `autotest.sh` step 17, which run the
built binary from a temporary directory and require exit 2 with an actionable
message, then require the `NEXUSCORE_REPO_ROOT` escape hatch to work from the
same place.

---

## KB-36
### A crash mid-write to the secrets file loses every credential, not one

**Status: FIXED.** Found by reading `FileStore.save` while writing this
package's first tests, not by a failure — the window is small and nothing was
watching for it.

**Symptom.** `FileStore.save` replaced the encrypted file with
`os.WriteFile`, which truncates the target and then writes into it. Between
those two operations the file on disk is short or empty. A crash, a power loss,
or an out-of-space error in that window does not lose the value being written —
it loses **all** of them, because every credential lives in that one file. The
same applied to `nameIndex.save`, the keyring backend's list of key names.

**Reproduce.** Read the file from another process while writing it:

```console
$ go test -run TestSaveIsAtomic ./core/internal/secrets/
--- FAIL: TestSaveIsAtomic
    concurrent readers saw the secrets file in 37 unparseable states;
    save must write to a temp file and rename over the target, never truncate in place
```

Each of those states is an instant at which a crash would have left that file
on disk permanently.

**Why.** `os.WriteFile` opens with `O_TRUNC`. The whole file becomes the write
window, so the exposure grows with the number of secrets stored — the more
credentials a deployment has, the wider the window in which it can lose them
all. Nothing about it is wrong for a cache or a log; it is wrong for the only
copy of something unrecoverable.

**The fix.** A shared `writeFileAtomic` in the package: write to a temp file in
the *same directory*, `Sync` it, `Chmod` it to `0600`, then `os.Rename` over
the target. Every failure path removes the temp file. Both `FileStore.save` and
`nameIndex.save` now go through it.

**Why it works.** `rename(2)` is atomic within a filesystem, and `MoveFileEx`
with `MOVEFILE_REPLACE_EXISTING` is the Windows equivalent, so a reader sees
either the whole old file or the whole new one. The `Sync` before the rename is
what stops a power loss leaving the file renamed into place but empty — which
would be worse than damage, because an empty secrets file reads as *no secrets
are configured*. The temp file must share the directory because a rename is
only atomic within one filesystem, and on Windows within one volume.

**Why it was not done sooner.** The project had already worked this out —
`modules/notepadpp/folder.go` does exactly this for notes, with the comment *"A
direct write would truncate the file first, and a crash in that instant would
lose it"*, and both folder-watching module harnesses assert it. The reasoning
never crossed to `secrets`, which had no tests at all and so had never had
anyone look at its write path. The note got the careful write; the credentials
did not.

**Where the fix fails, and the mitigation.**

- **It does not survive a filesystem that reorders rename before data.** `Sync`
  covers the file's contents, not the directory entry; a crash immediately
  after the rename can, on some filesystems, leave the directory entry
  unflushed. *Mitigation:* the outcome is the *old* file, which is the safe
  direction. Syncing the directory too would close it and is cheap to add if
  anyone ever sees it.
- **It is a second copy of the notepad++ helper.** That is KB-20's complaint.
  *Mitigation:* deliberate — `secrets` and `modules/notepadpp` share no
  dependency, and inventing a package to hold six lines is the worse trade.
  Both copies now cite each other, so a fix to one is findable from the other.
- **`os.Rename` fails on Windows if another process holds the target open
  without `FILE_SHARE_DELETE`.** *Mitigation:* it fails rather than corrupts,
  and the old file is left intact — the outcome to prefer for this file above
  all others. The error names the path.
- **It does not make concurrent multi-process writers safe.** Two Cores sharing
  one secrets file will still lose one of the two updates, last-writer-wins.
  *Mitigation:* out of scope here; that needs a lock, and no deployment does it
  today.

**Refuse.** Writing a `.bak` copy before truncating. It doubles the number of
files holding credentials, and the failure it covers is narrower than the one
`rename` covers, for more disk exposure. Equally refuse "the window is tiny, so
it does not matter" — the window scales with the number of secrets, and KB-17
already establishes that what is in this file cannot be regenerated.

**Verified by** `go test nexuscore/core/internal/secrets` —
`TestSaveIsAtomic` (which fails on the truncating implementation in 6 runs out
of 6) and `TestSaveLeavesNoTempFiles`, alongside eleven other cases covering
round-trip, wrong-key rejection, tamper detection, nonce freshness and file
permissions.

---

## KB-45
### A module's identity was compiled in, so one template could not serve two instances

**Status: FIXED.** The single largest thing standing between this system and
what it was built to do.

**Symptom.** Two bots from one module — two Telegram bots with different
commands and different tokens, the entire reason a module is a template — could
not be configured. Any module registered under a name other than its own
literal one failed at Start, and no combination of settings helped:

```console
$ NEXUSCORE_MODULES=ping-a,ping-b \
  NEXUSCORE_MODULE_PING_A_COMMAND=./bin/ping \
  NEXUSCORE_MODULE_PING_B_COMMAND=./bin/ping ./nexuscore
$ curl -X POST -H "$AUTH" $U/api/v1/modules/ping-a/start
{"error":"module: \"ping-a\" failed to start: … publish event: topic
 \"module.ping.started\" must be within this module's namespace \"module.ping-a.\""}
```

**Reproduce.** The three lines above. Both instances fail; the store stays
empty.

**Why.** Two halves of one fact, kept in two places that could not see each
other. Core enforces a module's topic and secret namespace from the **name in
the configuration** — `coreservice.PublishEvent` rejects anything outside
`module.<configured id>.`, and `GetSecret` outside `<configured id>.`. Every
module answered "who am I" with a **compile-time constant**:

```go
const moduleID = "telegram"
const secretBotToken = moduleID + ".bot_token"
```

Core spawned modules with `NEXUSCORE_CORE_ADDR` and `NEXUSCORE_MODULE_ADDR` —
where to call and where to listen — and never told the process its own name.
The two halves agreed only while the configured name happened to equal the
constant, which is to say only for the first instance of anything.

**The fix.** Core passes `NEXUSCORE_MODULE_ID` at spawn, beside the two
addresses it already passed. Each module reads it and falls back to its
historical constant when it is unset:

```go
var moduleID = resolveModuleID()   // NEXUSCORE_MODULE_ID, else "telegram"
```

The topic and secret names derived from it become `var` rather than `const`.
Core's environment is *appended* to the parent's, so an operator who exported
`NEXUSCORE_MODULE_ID` while debugging one instance does not silently give every
module the same identity — `exec` resolves a duplicate to the last occurrence.

**Why it works.** It makes the two halves one fact with one source: the
configuration. Every namespace a module touches is then derived from the name
Core registered it under, so `bot-alpha` reads `bot-alpha.api_key` and
publishes `module.bot-alpha.started` without knowing anything about
`bot-beta` — and Core's scope checks are unchanged, because they were never
wrong. Two Telegram bots are now two entries in `NEXUSCORE_MODULES` and two
secrets.

**Why it was not done sooner.** Nothing needed it. Every module shipped as one
instance, the constant matched, and all six module harnesses start exactly one
instance under its own name — so the entire suite passed while the capability
was absent. The gap was not in any component; it was in the agreement between
two of them, which is the kind nothing looks at until someone tries the thing.

**Where the fix fails, and the mitigation.**

- **The fallback can still be silently wrong.** A module started by hand with
  no `NEXUSCORE_MODULE_ID`, against a Core that registered it as something
  else, fails exactly as before. *Mitigation:* Core always sets it for a module
  it spawns, so this needs an out-of-band process — and that case now has a
  second problem (KB-46) that surfaces first.
- **A module registered under a name is not verified to be the right binary.**
  `NEXUSCORE_MODULE_BOT_ALPHA_COMMAND=./bin/discord` and
  `NEXUSCORE_MODULE_BOT_BETA_COMMAND=./bin/telegram` is a perfectly valid,
  entirely confusing configuration. *Mitigation:* the module list shows the
  command; nothing checks that the binary agrees with the name, and nothing
  reasonably could.
- **Per-instance settings that are not secrets still come from the
  environment.** Two Obsidian instances need two vault paths, and
  `NEXUSCORE_OBSIDIAN_VAULT_PATH` is one variable. *Mitigation:* the two chat
  modules and the AI module take everything per-instance from secrets and are
  fully multi-instance today; the two folder watchers need their paths moved to
  `<id>.`-scoped configuration before a second instance of *those* is useful.
  That is worth its own entry, not a silent half-capability.

**Refuse.** Making one process serve several bots internally from a config
list. It looks like fewer moving parts and it removes the thing that makes
modules worth having: one crash takes down every bot, and Core's per-module
status, health polling, restart and process reaping all stop meaning anything,
because there is no longer one process per module to observe. Equally refuse
building a separate binary per bot — that turns adding a bot into a code change
and a release.

**Verified by** `go test nexuscore/core/internal/module/grpcmodule`
(`identity_test.go`, five cases including the inherited-variable one),
`./scenario-test.sh` checks 1-4, and all six module harnesses, which pass
unchanged and prove the fallback.


---

## KB-47
### A workflow test's own noise evicted the event it was waiting for

**Status: FIXED.** Found by a full `go test` run failing once during the doc
sweep; it had been flaky since the test was written.

**Symptom.** `TestAStuckRunBlocksNothing` fails roughly one run in five:

```
--- FAIL: TestAStuckRunBlocksNothing (3.05s)
    engine_test.go:753: timed out waiting for 1 event(s) on "module.discord.send_request"; saw 0
```

The message accuses the workflow engine of not publishing. The engine published.

**Reproduce.** `go test -count=20 -run TestAStuckRunBlocksNothing ./core/internal/workflows/`
— 7 failures in 20 at the old buffer size, 0 in 20 at the new one.

**Why.** The harness observes by subscribing to `*` with a buffered channel and
appending everything it sees. The bus **drops rather than blocks** when a
subscriber falls behind — KB-8, deliberate, the property the whole system is
built on. The test then publishes **2000 noise events in a tight loop** to prove
a wedged run does not stall `Publish`.

2000 > the harness's 1024 buffer. The publishing goroutine outruns the observer,
the bus does exactly what it is supposed to, and the observer loses events —
sometimes including the one the assertion is waiting for. The test defeated its
own instrument.

**The fix.** One number: the observer's buffer now exceeds the largest burst any
test in the file publishes.

```go
h := &harness{t: t, bus: eventbus.New(8192), store: &fakeStore{}}
```

**Why it works.** An observer is not a subscriber under test — its job is to see
everything, and a dropped observation is a false negative about the code rather
than a true fact about the bus. Sizing it above the burst removes the only path
by which the harness can lie. The drop policy itself is untouched, because it is
correct.

**Why it was not done sooner.** It passed four times out of five, and the fifth
looked like an unrelated timing blip in a test that already has three timeouts
in it.

**Where the fix fails, and the mitigation.** A future test that publishes more
than 8192 events reintroduces it, silently and intermittently. *Mitigation:* the
constant carries a comment naming the largest current burst (2000) and the
reason, so raising the burst without raising the buffer is a visible mistake at
the point of the change. A harness that could not drop at all would be better
and needs an unbounded observer, which is a different design.

**Refuse.** Retrying the assertion, raising its 3-second deadline, or marking the
test flaky. All three keep an instrument that loses data and make its failures
rarer rather than impossible — and a rare wrong answer is worse than a frequent
one, because it gets believed.

**Verified by** `go test -count=20 -run TestAStuckRunBlocksNothing`, run at both
buffer sizes: 7/20 failures before, 0/20 after.

---

## KB-48
### `scenario-test.sh` compared a Windows pid against bash's job number

**Status: FIXED.** Reported from a real Windows run of `./autotest.sh`, where
step 20 failed against behaviour that was entirely correct.

**Symptom.** On Windows, one check fails and nothing else does:

```
== 6. a second copy of this Core is refused, by name ==
PASS  a second copy refused to start (exit 1)
FAIL  the refusal does not name the holding pid
      error="another NexusCore is already running this configuration: node "scenario",
      pid 20112 on DESKTOP-050C1NV listening on 127.0.0.1:8340, running since …"
```

Read the two lines together: the refusal **did** name a pid, 20112. The check
says it did not. The product was right and the harness said otherwise — on a
green tree, in the suite's newest step.

**Reproduce.** Run `./autotest.sh` on Windows under Git Bash. Passes on Linux,
which is why it shipped.

**Why.** The check was:

```bash
CORE_PID=$!                       # bash's job pid
...
if echo "$out" | grep -q "pid $CORE_PID"; then
```

`$!` under Git Bash/MSYS is the **MSYS job pid**. Go's `os.Getpid()`, which is
what goes in the lock file and the message, is the **Win32 pid**. One process,
two numbers, and the harness compared the wrong pair. On Linux they are the same
number, so every run here agreed and the disagreement only existed on the
platform the project targets first.

**The fix.** Read the pid from the lock file the test already knows the path of:

```bash
held_pid="$(sed -n 's/.*"pid"[: ]*\([0-9]*\).*/\1/p' "$WORK/scenario.lock" | head -1)"
if [ -n "$held_pid" ] && echo "$out" | grep -q "pid $held_pid"; then
```

**Why it works.** The lock file is the record the message is generated from and
the record a person cross-references, so message-against-record is both
platform-independent and a *stronger* assertion than message-against-shell-guess
— it now catches a message that disagrees with the file, which the old check
could not. `$!` survives only for `kill` in the cleanup trap, where the MSYS pid
is the correct one to use.

**Why it was not done sooner.** It was written and verified on Linux, where the
two numbers coincide. Nothing about the check looked platform-specific.

**Where the fix fails, and the mitigation.** The `sed` assumes the lock file's
JSON keeps `"pid"` on its own line with a numeric value — true of
`json.MarshalIndent`, and it would break under a compact encoder.
*Mitigation:* an empty `held_pid` now fails loudly and prints what it read,
rather than silently comparing against nothing and passing.

**Refuse.** Deleting the check because "it only fails on Windows". Windows is
the primary target — `modules/notepadpp` exists for it and KB-7's whole open
half is Windows-only. A check that is wrong on the main platform and right on
the build machine is worse than no check, because it trains you to ignore step
20. Equally refuse translating the pid in the harness (`ps`, `/proc`,
`winpty`): the correct number was already on disk.

**Verified by** step 20 of `./autotest.sh`, which now prints the pid it matched
(`the refusal names the pid holding the lock (87)`) so a future mismatch shows
both numbers instead of neither.

---

## KB-49
### A write request with no `content` field wrote an empty file over your data

**Status: FIXED.** The defect that made the whole Notepad++ → Obsidian hop look
like it worked while producing blank notes.

**Symptom.** The obvious wiring of the system's headline scenario — a file saved
in one watched folder becoming a note in the other — produced a note with the
right name and **nothing in it**. No error, no log line, nothing on the bus to
say so.

**Reproduce.** One rule, on any build before this:

```console
$ curl -X POST -H "$AUTH" -d '{"topic":"module.notepadpp.file_changed",
    "action":{"kind":"publish","topic":"module.obsidian.write_request"}}' \
    $U/api/v1/rules
$ echo hello > "$NOTES/handoff.txt"
$ cat "$VAULT/handoff.txt"      # empty
```

**Why.** `file_changed` carries `{path, op, size, hash}` — deliberately, so
saving a large file does not put its bytes on the bus and into the event store
for every subscriber. `write_request` consumes `{path, content}`. The rule
engine carries a matched payload through unchanged (docs/ARCHITECTURE.md §4a),
so the payload arrived with a `path` and no `content`, `encoding/json`
zero-valued the missing field, and the module wrote the empty string. Every part
behaved exactly as documented.

**The fix.** Two halves, because the symptom had two causes:

1. **Transport.** `read_request` / `read_result` on both folder modules, so
   contents can be *asked for*. They are events, not RPCs, so there is no proto
   change, no regenerated stub and no migration.
2. **Silence.** The parser now distinguishes an *absent* `content` from an empty
   one. An empty string is still honoured — creating an empty file is a
   legitimate request — and a missing field is an error naming the likely cause.

**Why it works.** `read_result` spells its fields the way `write_request` reads
them, so the copy hop is **two pass-through rules with no payload building
anywhere**:

```
module.notepadpp.file_changed (op == created) → module.notepadpp.read_request
module.notepadpp.read_result                  → module.obsidian.write_request
```

That naming is the whole trick. The rule engine's refusal to build a payload is
load-bearing (docs/SCENARIO_AUDIT.md §2.2), and this hop needs no exception to
it — the fields were made to line up instead.

**Why it was not done sooner.** Nothing could see it. Each module's tests assert
its own payloads and both were correct; `scenario-test.sh`'s "a rule drives a
module" check used the **ping** module, which proves routing and says nothing
about payload adequacy. The gap lived exactly between two things that were each
right.

**Where the fix fails, and the mitigation.** A read is bounded by
`folderkit.MaxHashBytes` (8 MiB) and **refuses rather than truncates** — a
truncated file forwarded to a `write_request` is a silent partial overwrite,
which is this defect again in a worse form. *Mitigation:* the refusal is
reported on `read_result.error`, so a consumer can tell "too big" from "not
there". A file over the cap simply cannot be copied this way.

**Refuse.** Putting `content` on `file_changed`. It would fix the symptom in one
line and put every saved file's bytes in front of every subscriber *and into the
persisted event store* — a storage cost, a KB-8 drop amplifier, and any file
with a credential in it living in the database forever.

**Verified by** `defectcheck` (KB-49) and `scenario-test.sh` step 9, which
writes a file into one folder and asserts the **bytes** arrive in the other. The
check was written first and watched failing.

---

## KB-50
### A module's settings were compiled in, so two instances shared one folder

**Status: FIXED.** [KB-45](#kb-45) made a module's *identity* configuration and
left its *settings* behind.

**Symptom.** Two instances of one folder module, each given its own path,
watched the **same** folder. Every save was published twice, and each instance
saw the other's writes as external edits. Nothing errored.

**Reproduce.** Measured, not reasoned about:

```console
$ NEXUSCORE_MODULES=notes-a,notes-b \
  NEXUSCORE_MODULE_NOTES_A_COMMAND=./bin/notepadpp \
  NEXUSCORE_MODULE_NOTES_B_COMMAND=./bin/notepadpp \
  NEXUSCORE_NOTES_A_FOLDER_PATH=/tmp/a \
  NEXUSCORE_NOTES_B_FOLDER_PATH=/tmp/b \
  NEXUSCORE_NOTEPADPP_FOLDER_PATH=/tmp/a ./nexuscore
notepadpp: started; watching /tmp/a
notepadpp: started; watching /tmp/a      ← both
```

**Why.** Every module read a constant: `envFolderPath =
"NEXUSCORE_NOTEPADPP_FOLDER_PATH"`. Non-secret configuration reaches a module
through the environment at spawn time, and `grpcmodule` spawns with
`os.Environ()`, so both instances saw one value. The same shape applied to
`NEXUSCORE_AI_BASE_URL` and `NEXUSCORE_AI_MODEL`: two AI instances could not be
two providers.

**The fix.** `modulekit.Setting` resolves
`NEXUSCORE_<THIS INSTANCE>_<SETTING>`, falling back to the module's historical
variable. The derivation matches `config.envName` exactly, which is the other
half of the same contract — an operator who wrote
`NEXUSCORE_MODULE_NOTES_A_COMMAND` expects `NEXUSCORE_NOTES_A_FOLDER_PATH` to
configure that instance.

**Why it works.** It is [KB-45](#kb-45)'s rule applied one layer down: *a
module's configuration is configuration, never code.* The fallback means every
deployment written before this keeps working unchanged — for a module running
under its own name the two variable names are the same string.

**Why it was not done sooner.** KB-45 fixed the half that failed loudly. A
module that could not start at all is a bug report; two modules quietly watching
one folder is a system that looks like it works.

**Where the fix fails, and the mitigation.** The fallback means a *typo* in a
per-instance variable silently uses the template's value rather than failing.
*Mitigation:* the error message for an unset setting names the **per-instance**
variable, not the historical one, so the name an operator is told to set is the
one that takes precedence.

**Refuse.** Dropping the fallback to "make it strict". It would break every
existing deployment and both live-API procedures at once, to catch a typo.

**Verified by** `defectcheck` (KB-50), `proto/modulekit`'s own tests, and
`scenario-test.sh` step 11 — which is *behavioural*: a file created in folder A
must be announced by A and by nobody else.

---

## KB-51
### A lock naming a recycled pid refused every future boot

**Status: FIXED.** [KB-46](KNOWN_BUGS.md#kb-46)'s guard, turned against itself.

**Symptom.** After a crash or a power loss, Core refused to start — naming a pid
that had nothing to do with NexusCore — and kept refusing. The only way out was
deleting the lock file, which is the exact habit KB-46's design notes say must
never be taught.

**Reproduce.** Write a lock naming any live process and a start time older than
that process:

```console
$ printf '{"pid":%d,"node_id":"crashed","started_at":"2020-01-01T00:00:00Z"}\n' $$ > core.lock
$ NEXUSCORE_INSTANCE_LOCK=core.lock ./nexuscore
another NexusCore is already running this configuration: node "crashed", pid 4242 …
```

**Why.** `processAlive` asked one question — *does a process with this pid
exist* — and pids are not unique over time. Linux restarts numbering low after a
reboot, so the pid a crashed Core held is very likely to belong to something
ordinary by the time the machine comes back.

**The fix.** Compare the holder's recorded time against the process's **own**
start time: `/proc/<pid>/stat` on Linux, `GetProcessTimes` on Windows. A process
that started *after* the lock was written cannot be the process that wrote it.

**Why it works.** The `(pid, start time)` pair is unique where a pid alone is
not, and this is not a new idea — it is what PostgreSQL's `postmaster.pid`
records, for this reason.

**Why it was not done sooner.** The guard was written and verified within one
uptime, where pids do not repeat. Reboots are where this bites, and no test
reboots.

**Where the fix fails, and the mitigation.** The Linux half reconstructs the
process start time from boot time plus clock ticks and assumes USER_HZ is 100 —
true of every Linux this will meet, and fixed in the kernel's `/proc` ABI rather
than by `CONFIG_HZ`. On a Unix without `/proc` (macOS, the BSDs) the start time
is unknown. *Mitigation:* unknown means "believe the pid", which is exactly the
old behaviour, so nothing regresses where the answer cannot be had. The
tolerance is 30 seconds and asymmetric on purpose: being wrong towards "stale"
runs two Cores, being wrong towards "held" refuses a boot.

**Refuse.** An advisory lock (`flock`, `LockFileEx`) "because the OS releases
it". KB-46 already answered that: it cannot say *who*, and the message naming
the process to stop is the entire user experience of this feature.

**Verified by** `defectcheck` (KB-51) and two tests in `core/internal/instance`
— one that a recycled pid is reclaimed, one that a live holder is still refused.
Both were verified by removing the comparison and watching them fail.

---

## KB-52
### Running the test suite wrote into the developer's real credential store

**Status: FIXED.**

**Symptom.** `./autotest.sh` left entries in
`<user config dir>/nexuscore/secrets.enc` — the same file a real Core on that
machine uses. `scenario-test.sh` stores credentials for its throwaway
instances, and they went into the developer's own store. Because each run
invents a fresh `NEXUSCORE_SECRETS_KEY`, what it left behind could never be
decrypted again.

**Reproduce.** `rm ~/.config/nexuscore/secrets.enc && ./scenario-test.sh`, then
look: the file is back, holding `bot-alpha.api_key` and `bot-beta.api_key`.

**Why.** `secrets.Config.FilePath` existed and its own comment said *"Normally
set this from the same config source as everything else — see
core/internal/config"*. `core/internal/config` had no such variable, and
`main.go` passed `secrets.Config{}`. The setting had been documented and never
wired, for the life of the project.

**The fix.** `NEXUSCORE_SECRETS_PATH` in config, passed to `secrets.New`, and
set by every Core `scenario-test.sh` starts.

**Why it works.** The default stays what it was, so nothing changes for a normal
run; what changes is that a *second* Core — a harness, a second node on one
machine, a CI job — can be told to keep its credentials to itself.

**Why it was not done sooner.** The field, the comment and the default all
looked finished. Nothing failed: a harness writing into a shared store is
invisible until somebody looks in the file.

**Where the fix fails, and the mitigation.** Redirecting the file was only half
of it: on a desktop session `secrets.New` **prefers the OS keyring**, so the
redirect covered a backend that was not selected and a developer running
`scenario-test.sh` still seeded their own keyring with `bot-alpha.api_key`.
`NEXUSCORE_SECRETS_FORCE_FILE` closes that — it was unwired for the same reason
`FilePath` was, and `scenario-test.sh` now sets both on every Core it starts.
What remains is that this is opt-*out* of the keyring rather than opt-in: a
harness someone writes tomorrow gets the desktop default unless it says
otherwise. *Mitigation:* `secrets.Config`'s own comment already tells a headless
server and CI to set it, and `defectcheck` KB-52 now fails if either half stops
reaching `secrets.New`.

**Refuse.** Having the harness delete the secrets file afterwards. It would
destroy a real store on the run where the redirect is what broke.

**Verified by** `defectcheck` (KB-52), and by `scenario-test.sh` asserting its
credentials landed in the run's own working directory. Verified by unwiring the
path again and watching both the check fail and the developer's store reappear.

---

## KB-63
### Every document told you to build module binaries that no longer exist

**Status: FIXED.** Six documents and two scripts corrected; `defectcheck` KB-63
now fails on the command itself, in every runnable document and every script.

**Symptom.** You follow [SETUP.md](SETUP.md) §2 to the letter, start Core, and
it starts **no modules at all**. Each one is `failed`, and the reason names your
operating system rather than anything you did:

```text
module "notepadpp" failed to start: spawn module: fork/exec bin/notepadpp:
This version of %1 is not compatible with the version of Windows you're running.
```

On Linux the same thing reads `exec format error`. Neither says which of the
two commands you pasted was wrong, and the file it names is right there, the
right size, freshly built, with the executable bit set.

**Reproduce.**

```bash
go build -o /tmp/obsidian nexuscore/modules/obsidian   # exits 0
head -c 8 /tmp/obsidian                                # !<arch>
```

**Why.** The one-binary change made every module a **library**: Core imports
`nexuscore/modules/<id>`, and runs one by spawning *itself* as
`nexuscore module <id>`. `go build -o <file> <library package>` is not an error
— it compiles the package and writes the **Go archive** under the name you
asked for. Exit status 0, plausible size, unrunnable file.

Nothing in the tree noticed. `go build` succeeds, so step 3 of `autotest.sh` is
green; `bash -n` parses the line, so KB-58's check is green; the harnesses had
all been migrated to `-core` and stopped exercising the documented path. The
instructions were the only copy of the old model left, and they were the copy
an operator uses.

**The fix.** The documents build one binary and name modules in
`NEXUSCORE_MODULES`; `NEXUSCORE_MODULE_<NAME>_COMMAND` is now documented as what
it has become — the way to reach a module built *outside* this repository, and
the way to point an *instance* id at the module it runs
(`./bin/nexuscore module telegram`). `scripts/manual/windows_test.ps1` built
`ping.exe` this way and had been failing at check 2 ever since; it builds Core
and matches on the spawned command line instead.

**Why it works.** It removes the step rather than correcting it. There is no
module binary to get wrong, no per-module `_COMMAND` to keep in step with the
module list, and the path an operator follows is now the path `onecheck` proves
on every run.

**Why it was not done sooner.** The one-binary change was verified by adding
`onecheck` — which starts the shipping configuration and needs none of this —
rather than by re-reading what the old configuration told people to do. A new
check that passes is not evidence about the instructions it replaced.

**Where the fix fails, and the mitigation.** `defectcheck` reads command blocks
and shell scripts; a module built by a Makefile, a CI file or a README outside
`runnableDocs` is not covered. *Mitigation:* the check names the class in its
failure text, and the trap only exists for `nexuscore/modules/*`, which is a
closed set this repository owns.

**Refuse.** Adding a `main.go` to each module package to make the old commands
work again. That is six binaries to ship and six more to keep in step, to
restore instructions nobody needs — the one-binary change was made to delete
exactly that.

**Verified by** `defectcheck` (KB-63), negatively as well as positively — the
check was run against a document with the bad command restored, and it named
the file and the line. `scripts/manual/windows_test.ps1` passes 5/5 on Windows
11 for the first time since the change (2026-08-19).

---

## KB-64
### Git Bash rewrote the secrets key, and Core blamed the operator

**Status: FIXED.** The harnesses exclude the one variable; Core's error now
names the cause.

**Symptom.** About one run in ten, `scenario-test.sh` fails its whole secrets
section — two `500`s storing a credential, `failed to list secrets`, and *"no
secrets file in this run's working directory"* — and the Core log says:

```text
secrets: NEXUSCORE_SECRETS_KEY is not valid base64: illegal base64 data at input byte 1
```

about a key the script generated correctly, one line earlier, with the exact
command every document recommends. The next run passes. Nothing changed.

**Reproduce.** On Windows, in Git Bash, against any native binary:

```bash
NEXUSCORE_SECRETS_KEY='/abcd/efgh' printenv NEXUSCORE_SECRETS_KEY
# C:/Program Files/Git/abcd/efgh
```

**Why.** MSYS2 — which Git Bash is — converts an environment value that looks
like a POSIX path into a Windows one before handing it to a native executable.
`openssl rand -base64 32` produces a key whose first character is `/` **one time
in sixty-four**, and such a key looks exactly like an absolute path. What Core
receives is `C:/Program Files/Git/<the rest of the key>`, or `X:/<rest>` when
the second character happens to be a `/` as well. The original is not
recoverable from it.

This is why it presented as flakiness rather than as a defect: five Cores per
`scenario-test.sh` run, each with its own key, is a one-in-thirteen chance of a
red suite on a tree that is fine — and a different step each time.

**The fix.** Two halves, neither sufficient alone:

- Every harness that generates a key exports
  `MSYS2_ENV_CONV_EXCL='NEXUSCORE_SECRETS_KEY'`. **One variable, not all of
  them:** the same harnesses pass `NEXUSCORE_OBSIDIAN_VAULT_PATH` and half a
  dozen other POSIX paths that MSYS2 must go on converting, so
  `MSYS_NO_PATHCONV=1` would trade this failure for six worse ones.
- `secrets.newFileStoreFromEnv` recognises a value that is a Windows path and
  says so, with the variable to set. An operator who exports a key by hand is
  not covered by the first half and gets an error that can be acted on.

**Why it works.** The exclusion is read by the MSYS2 runtime in the shell, which
is the only place the original value still exists. The detection is on the
*shape of the value* rather than on `GOOS`, so a key mangled on a Windows
workstation and pasted into a Linux deployment's settings is diagnosed in the
place it fails.

**Why it was not done sooner.** One run in ten, on one platform, in a different
step each time, with a correct-looking generator command in view. It was read as
a slow machine or a stray Core three times before anyone printed the value.

**Where the fix fails, and the mitigation.** A key that is mangled into
something *still valid base64* would decode to the wrong bytes and produce
"decrypt failed" against an existing store instead. No conversion MSYS2
performs has that shape — every one of them inserts a `:` or a `\` — but it is
the case the hint cannot catch. *Mitigation:* the decrypt error already names
`NEXUSCORE_SECRETS_KEY` as the suspect.

**Refuse.** Regenerating the key until it does not start with `/`, in the
harness or in `nexuscore setup`. It makes this instance of the bug rare rather
than absent, leaves every hand-exported key exposed, and teaches nobody what
happened.

**Verified by** `secrets` package tests (`TestMangledKeyNamesTheShellThatMangledIt`,
four cases including one ordinary typo that must *not* get the hint), and by
`scenario-test.sh` 42/42 — the run that found it was 38/42.

---

## KB-65
### Two documents were deleted with fifty-three references still pointing at them

**Status: FIXED.** `docs/MANUAL_TESTS.md` restored; the index moved to the root
`README.md` and `defectcheck` reads it there; every link on the front page is
now asserted to resolve.

**Symptom.** `./autotest.sh` step 17 fails five checks, all with the same shape:

```text
KB-56 FIXED FAIL  every rule and workflow body in the docs is one the API accepts
             read docs/MANUAL_TESTS.md: The system cannot find the file specified.
KB-30 FIXED FAIL  every document in docs/ has a row in README.md saying what it answers
             read docs/README.md: The system cannot find the file specified.
```

Five green fixes reported as regressions, which is precisely the failure
[KB-35](#kb-35) exists to prevent, arriving by a route KB-35's guard does not
cover: the repository root *was* found, and the files inside it were gone.

**Reproduce.** `git show e6fca74 --stat` — the commit that wrote the new root
`README.md` also deleted `docs/README.md` (108 lines) and `docs/MANUAL_TESTS.md`
(2 326 lines), while 53 references to the second one stayed where they were, in
eleven documents, fifteen Go files and three shell scripts.

**Why.** `docs/README.md` was **moved** — its table is the one now at the top of
the root `README.md` — and `MANUAL_TESTS.md` was deleted with it, in a commit
whose subject is "Debloated and cleaner". The row naming `MANUAL_TESTS.md` was
copied into the new index along with the other eleven, so the front page went on
advertising a document that was no longer there. The twelve rows moved up one
directory unchanged as well, so every link in the index pointed at a sibling of
`README.md` that has never existed.

**The fix.** `MANUAL_TESTS.md` restored from the commit before the deletion —
`TESTING.md` defines the suite's coverage gap as *"exactly the size of
MANUAL_TESTS.md"*, so the file is load-bearing for a claim the register makes.
`defectcheck`'s `activeDocs` names the root `README.md` as the index, and
`checkDocsIndexed` asserts the link as the whole `docs/NAME.md` path rather than
the bare filename — a basename test passes on exactly the breakage that
happened. The second index table further down the same file, which listed eleven
of the twelve, is deleted.

**Why it works.** The register's list and the filesystem are checked against each
other in both directions, as before, and now the *link text* is checked too. A
document cannot be deleted while the index names it, cannot be added without a
row, and a row cannot name a path that is not there.

**Why it was not done sooner.** The check was there and was correct about the
rule it enforced. It read `docs/README.md`, so deleting `docs/README.md` did not
make it fail — it made it unable to run, and an unrunnable check reports the
same word as a broken one.

**Where the fix fails, and the mitigation.** The sweep covers the thirteen
documents in `activeDocs` — and widening it from `README.md` alone to all of
them immediately found four more, in `ARCHITECTURE.md`, `OPERATIONS.md`,
`ROADMAP.md` and `SETUP.md`, each still pointing at the index in its old place.
A link inside a Go file's comment, a module `README.md` or a shell script is
still invisible. *Mitigation:* those cite `docs/KNOWN_BUGS.md KB-N` by number
rather than by link, and the index forwards every number.

**Refuse.** Deleting the 53 references instead. It is the larger change, it
throws away nine manual procedures no script can reach, and it would leave
`TESTING.md` defining its own coverage gap by the size of a file that is not
there.

**Verified by** `defectcheck` (KB-30 ×3 and KB-56, KB-58 — the five that failed,
green again at 37/37).
