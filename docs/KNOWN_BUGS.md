# KNOWN_BUGS — what is broken, and what actually fixes it

One register for everything wrong with NexusCore as it stands, merged from
`AUDIT.md` (the Plan D design review), `RUNBOOK.md` §4 and §8 (behaviour
reproduced against a running Core) and the module lineage's merge notes.

Each entry has the same five parts, because every one of these has a tempting
non-fix next to it:

- **Symptom** — what you see.
- **Reproduce** — how to see it on purpose.
- **Why** — the mechanism.
- **The fix** — what actually resolves it.
- **Refuse** — the workaround that hides it, removes a feature, or moves the
  cliff. Named so nobody reaches for it by accident.

Ordered by how much they block the system doing what it was built for, not by
severity in the abstract.

**Nothing in this file has been fixed.** `AUDIT.md` §F records two defects that
*were* fixed during Plan D's review (a panic when a module binary could not be
spawned, and `StartAll`'s error being treated as fatal); both have regression
tests and are not repeated here.

| Ref | What | Blocks | Old ref |
| --- | --- | --- | --- |
| [KB-1](#kb-1) | Nothing can publish a request into a module's namespace | Automation, entirely | `RUNBOOK.md` §5 |
| [KB-2](#kb-2) | No quota or budget cap on AI completions | Safe automation | — |
| [KB-3](#kb-3) | `status: running` is a memory, not an observation | Knowing it works | `AUDIT.md` B-1, D-3 |
| [KB-4](#kb-4) | Starting a running module wedges it permanently | Routine operation | `AUDIT.md` A-2 |
| [KB-5](#kb-5) | `echo` doubles every event; the store is unbounded | Long uptime | `RUNBOOK.md` §4.4 |
| [KB-6](#kb-6) | One SSE client eats the whole shutdown budget | Clean restarts | `RUNBOOK.md` §4.3 |
| [KB-7](#kb-7) | Module processes get orphaned | Clean restarts | `RUNBOOK.md` §4.2 |
| [KB-8](#kb-8) | The bus drops at 64 events per subscriber, silently | Bursty workloads | `RUNBOOK.md` §4.5 |
| [KB-9](#kb-9) | Two folder watchers can be pointed at one folder | Correctness | Plan H |
| [KB-10](#kb-10) | A dropped subscription is never re-established | Uptime | `AUDIT.md` B-2 |
| [KB-11](#kb-11) | `SubscribeEvents` has no readiness signal | Reliability | Contract |
| [KB-12](#kb-12) | The webhook route requires the admin token | Third-party webhooks | New |
| [KB-13](#kb-13) | An in-process module's `Start` context dies with the HTTP response | `echo` only | `AUDIT.md` A-1 |
| [KB-14](#kb-14) | Startup is serial and precedes the listener | Boot time | `AUDIT.md` B-3 |
| [KB-15](#kb-15) | Nothing restarts a module that failed or died | Unattended running | `AUDIT.md` B-1 |
| [KB-16](#kb-16) | `pgstore` does not run its own migrations | First Postgres deploy | `RUNBOOK.md` §8 |
| [KB-17](#kb-17) | Losing `NEXUSCORE_SECRETS_KEY` is unrecoverable | Data loss | `RUNBOOK.md` §6 |
| [KB-18](#kb-18) | Module ids are unvalidated | Latent | `AUDIT.md` B-5 |
| [KB-19](#kb-19) | `store.Store` carries two unrelated responsibilities | Extending it | `AUDIT.md` B-4 |
| [KB-20](#kb-20) | Six near-identical modules and six near-identical harnesses | Every future change | `AUDIT.md` C-2, C-4, C-5 |
| [KB-21](#kb-21) | Cosmetic: doubled error prefix, oversized-body message, stale doc comment | Nothing | `AUDIT.md` A-3 |

---

## KB-1
### Nothing in a running system can publish a request into a module's namespace

**This is the one that matters.** Everything else on this list is an
inconvenience; this one is why the system cannot yet do the thing it was built
for.

**Symptom.** The AI, Obsidian, Notepad++, Discord and Telegram modules all
implement an inbound half — `completion_request`, `write_request`,
`send_request` — and there is no way to trigger any of them. The system observes
beautifully and acts on nothing.

**Reproduce.** Sign a webhook correctly, name the source after the module, and
watch it land somewhere else:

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
asymmetry is the whole gap. In-process Core code has no such restriction, which
is exactly what `aicheck`, `obsidiancheck` and `notepadppcheck` exploit — and
why all three loops are provably correct and none is reachable.

**The fix.** One of three, in order of preference:

1. **A rule/orchestration component inside Core** that publishes on behalf of
   triggers. Most work, and the only one that answers "who is allowed to ask for
   what" rather than dodging it. It is also the piece the system is missing
   conceptually — right now there is nothing that turns an observation into an
   action.
2. **A narrow relaxation** letting a module publish into another module's
   namespace for `*_request` topics only. Much smaller. Cost: it weakens the
   impersonation guarantee the scope check exists for, and it still leaves
   nothing that writes the rules.
3. **An authenticated admin route** (`POST /api/v1/events`) that publishes an
   arbitrary topic. Smallest, and it makes the system hand-drivable
   immediately — but it bypasses the namespace model rather than extending it,
   and an admin-token holder can then impersonate any module.

Whichever is chosen, **pair it with KB-2 in the same change.**

**Refuse.** Removing the namespace scope check outright. It is the only thing
stopping one module from impersonating another, and "it is in the way" is not a
reason to delete a security boundary. Equally refuse: leaving the harnesses as
the only way to drive the system and calling the loops "proven".

---

## KB-2
### A completion costs money and nothing bounds how many get asked for

**Symptom.** None today — and that is the problem. The AI module answers every
request it sees, four at a time, with no quota, no budget cap and no idea who
asked. It is harmless only because KB-1 means nothing can ask.

**Why it becomes urgent the moment KB-1 is fixed.** Two modules now watch
folders, and a folder is an unbounded source of triggers: a sync client
replaying a backup, a `git checkout`, a build writing into a watched source
tree. Each is thousands of events. Wire that to a paid API without a cap and the
first restore is the bill.

**The fix.** Put the limit **above the modules**, in whatever gains the ability
to publish requests (KB-1). A module cannot know the policy — it does not know
who asked, what the budget is, or whether this is the tenth or ten-thousandth
request this minute. Concretely: a per-source rate limit and a spend ceiling on
the orchestration component, with a documented behaviour when it trips.

**Refuse.** A retry limit or a concurrency cap inside `modules/ai`. That bounds
*parallelism*, not *spend*, and it puts policy in the one place that cannot see
it. Also refuse the AI module retrying failed completions — a failed completion
is deliberately not retried today, because it costs money and may not be
idempotent for the caller.

---

## KB-3
### `status: running` only means `Start` returned nil

**Symptom.** `GET /api/v1/modules` reports `running` for a module whose Discord
gateway has dropped, whose Telegram poll loop is dead, or whose watched folder
has been unmounted. The dashboard shows a green rail over a system doing
nothing.

**Reproduce.** Delete the watched folder under a running Obsidian or Notepad++
module. `HealthCheck` flips to false; `/api/v1/modules` keeps saying `running`.
`obsidiancheck` and `notepadppcheck` both assert exactly this flip.

**Why.** `Manager` records `running` when `Start` returns nil and never looks
again. **Five modules implement `HealthCheck` against real state** — Discord
against the live Gateway, Telegram against its poll loop, AI against its
subscription plus the provider, Obsidian and Notepad++ against their watch loop
plus a live `stat` — and **nothing in Core calls any of them.** No route
exposes it either.

**The fix.** A poll loop in `Manager`, a fifth status (`unhealthy`) for "running
but not working", and the dashboard's module rail rendering it.
`PLAN_C_MERGE.md` confirms the rail already handles unknown statuses. This is
the largest gap between what the system is designed to do and what it does.

**Refuse.** Deleting the `HealthCheck` RPC because "nothing uses it". It is the
only thing in the system that knows the truth. Also refuse treating process
liveness as health — every module deliberately reports unhealthy *before*
`Start`, precisely so that a running process cannot be mistaken for a working
one.

**Meanwhile,** the only real check is to drive the module and watch the bus.
`OPERATIONS.md` §3 has the commands.

---

## KB-4
### Starting a module that is already running wedges it permanently

**The trap most likely to cost you an hour.**

**Symptom.** One `POST /modules/{name}/start` too many, and the module is
reported `failed` forever while its process keeps running and working. `stop`
returns `200 {"status":"stopped"}` and does nothing.

**Reproduce** — verified, in full:

```console
$ curl -X POST -H "$AUTH" $U/api/v1/modules/notepadpp/start
start-while-running=500

$ curl -s -H "$AUTH" $U/api/v1/modules
[{"name":"notepadpp","status":"failed",
  "error":"grpcmodule \"notepadpp\": start module: rpc error: code = Unknown desc = notepadpp: already started"}]

$ echo "still alive" > "$FOLDER/after-wedge.txt"     # the ORIGINAL still works
notepadpp module.notepadpp.file_changed {"path":"after-wedge.txt","op":"created",…}

$ curl -X POST -H "$AUTH" $U/api/v1/modules/notepadpp/stop
{"name":"notepadpp","status":"stopped"}              # a lie; nothing stopped
```

**Why.** `Manager.Stop` guards on status; `Manager.Start` does not. The Proxy
stands up a *second* CoreService listener and spawns a *second* process,
overwriting its references to the first. The second cannot bind, or the running
module answers `already started`, so `Start` fails and the unwind kills the
second — leaking the first listener and marking the module `failed`. `Stop` then
no-ops because the status is `failed`, not `running`.

**There is no recovery through the API.** Restart Core, and kill the orphan if
Core did not (KB-7).

**The fix.** Two small changes in `Manager`: a guard in `Start` that refuses
when the module is already `running`, and making `Stop` act on the proxy's real
state rather than on the recorded status. Both are self-contained. **Do this
before anything adds supervised restart (KB-15)** — automatic restart calling
the same unguarded `Start` would wedge modules automatically instead of
manually.

**Refuse.** Documenting "check `/api/v1/modules` before every start" and leaving
it. That is what `OPERATIONS.md` has to do today, and it makes a manual
precondition out of a routine operation on a remote-control API.

---

## KB-5
### `echo` doubles every event, and the store is unbounded

**Symptom.** Event count and memory grow at twice the rate;
`/api/v1/events?limit=20` is half echoes.

**Why.** `echomodule` subscribes to `*` and republishes everything as
`echo.<topic>` (skipping its own, so it does not loop). It is in the **default**
`NEXUSCORE_MODULES`. Separately, `memstore` has no cap and no TTL, so an
in-memory Core grows until it is restarted.

**And you cannot turn it off the obvious way.** `NEXUSCORE_MODULES=""` does not
mean "no modules" — `getEnv` treats empty as unset and returns the default, so
you get `echo` back. Verified:

```console
$ NEXUSCORE_MODULES=""  ./bin/nexuscore   →  [{"name":"echo","status":"running"}]
$ NEXUSCORE_MODULES=" " ./bin/nexuscore   →  []
$ NEXUSCORE_MODULES=","  ./bin/nexuscore  →  []
```

A space or a comma works only because the parser skips blank entries *after*
the empty-means-default check. Neither is documented, and neither is obvious to
anyone who has not read `loadModules`.

**The fix.** Three things: drop `echo` from the default module list; bound
`memstore` with a cap or a TTL; and make "no modules" expressible — either
distinguish unset from empty, or accept a documented `none`. The second matters
independently of the others, because every event source eventually fills an
unbounded store.

**Refuse.** Keeping `echo` in the default because it is a useful demo. It is a
demo with a per-event cost in every deployment that never edited its
configuration. And refuse leaving `NEXUSCORE_MODULES=" "` as folklore.

**Meanwhile:** set `NEXUSCORE_MODULES` explicitly to the modules you want.
`SETUP.md` §5.

---

## KB-6
### One open dashboard tab costs you a clean shutdown

**Symptom.** Core takes exactly 10 seconds to exit, and modules are killed
rather than stopped gracefully. Leftover `.nexuscore-obsidian-*.tmp` /
`.nexuscore-notepadpp-*.tmp` files in watched folders are the visible trace.

**Reproduce.** Attach one browser tab or `curl -N .../api/v1/events/stream`,
then stop Core. Measured: 10s with a stream attached, immediate without.

**Why.** The 10s budget is shared — `httpServer.Shutdown` first, `StopAll`
second. `Shutdown` waits for active connections, and an SSE stream is a
connection that never ends on its own, so it consumes the whole budget.
`StopAll` then runs with an already-expired context: each module's graceful
`Stop` RPC fails immediately and the Proxy falls through to SIGINT, then SIGKILL
after 3s. The modules die; they just do not get to unwind.

**The fix.** Shut the SSE subscribers down explicitly before or alongside
`httpServer.Shutdown`, or give `StopAll` its own budget rather than the
remainder of one.

**Refuse.** Raising the shutdown timeout. It moves the cliff; it does not remove
it — one stream still consumes whatever the new number is.

**Meanwhile:** close the dashboard before a planned restart.

---

## KB-7
### Module processes get orphaned

**Symptom.** Core is gone and `bin/obsidian` is still running, still holding its
port, still watching, and failing every publish. Nothing warns you.

**Reproduce.** Any of: `kill -9` on Core; Core exiting because the HTTP port was
taken; the wedged-module case in KB-4. All three verified.

**Why.** Spawned modules are ordinary child processes with no process-group kill
and no parent-death signal. The bind-failure path is the sharpest: `run` returns
*before* `StopAll`, so Core exits 1 with its children still running.

**Windows makes this the normal case, not the exception.** There is no SIGTERM,
so Core unwinds only on a console `Ctrl+C`. Task Manager, closing the console
window, and `taskkill /F` are each the `kill -9` case, every time.

**The fix.** Two parts: make the bind-failure path run `StopAll` before
returning, and give spawned modules a **job object** on Windows / a process
group on Linux so the OS reaps them when Core dies.

**Refuse.** Telling operators to `pgrep` and kill leftovers as the answer. It is
a fine emergency procedure — `OPERATIONS.md` has it — and a poor design.

```bash
pgrep -laf 'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'
pkill -f  'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'
```

```powershell
Get-Process obsidian, notepadpp, ai, discord, telegram -ErrorAction SilentlyContinue | Stop-Process -Force
```

A stale process holding a **pinned** `_ADDR` makes the new one fail to listen —
check this before blaming a module that "will not start". A module Core spawned
on an ephemeral port does not collide.

---

## KB-8
### The bus drops at 64 events per subscriber, silently

**Symptom.** Events are missing. No error, no log line, no metric.

**Why.** `eventbus.New(0)` gives every subscriber a 64-event buffer and **drops
rather than blocks** when it is full — per subscriber. Each SSE client is one
subscriber; each module's `SubscribeEvents` is one.

**Why it is getting worse.** There are now two modules that can *produce* a
burst larger than the buffer: restoring a folder from backup, or a checkout,
rewrites thousands of files. Each module coalesces per path, which does not help
when the paths are all different. The AI module is the first whose work is slow
enough for a consumer to fall behind.

**The fix.** Make the drop observable first — a counter per subscriber and a log
line — because today you cannot even tell it happened. Then decide policy:
a larger buffer is a bigger cliff, not a fix; blocking risks one slow subscriber
stalling every publisher. A bounded queue with an explicit overflow event is the
honest middle.

**Refuse.** Raising the buffer to a big number and calling it done.

---

## KB-9
### Two folder watchers can be pointed at the same folder

**Symptom.** Every save produces two events on two topics, and each module
announces the other's writes.

**Why.** `modules/obsidian` and `modules/notepadpp` are the same watcher under
two names, and each self-write guard is **per-process** — it suppresses that
module's own writes and knows nothing about its twin's. Nothing in the design
says which module owns a folder, and nothing checks for overlap at startup.

**Why it is a real loop, not a cosmetic one.** Once KB-1 is fixed, a rule that
answered `module.obsidian.note_changed` with a `module.notepadpp.write_request`
(and vice versa) would run forever.

**The same problem, one scale up:** two *Cores* — the Windows one and the Linux
one, which is a stated goal — pointed at the same synced folder do this across
machines, and no per-process guard can ever help.

**The fix.** Short term, a startup check that refuses overlapping roots. Long
term, ownership of a resource stated somewhere Core can see, which is the same
answer the two-Cores case needs.

**Refuse.** Making the guard shared between the two modules in one process. It
fixes the single-machine case, hides the design question, and does nothing for
two Cores.

---

## KB-10
### A dropped `SubscribeEvents` stream is never re-established

**Symptom.** Core restarts, or the stream drops; the module's inbound half goes
permanently silent while its outbound half keeps publishing — and `HealthCheck`
still says healthy.

**Why.** All five modules' watch goroutines exit when the stream ends, and
nothing restarts them. The AI module at least reports it, because its health
includes its subscription. Discord, Telegram, Obsidian and Notepad++ do not:
their health covers the *connection or the watch*, not the subscription, so half
the contract dies invisibly.

**The fix.** Resubscribe-with-backoff in the shared module-side helper (KB-20),
so it is fixed once for every module.

**Refuse.** Widening each module's `HealthCheck` to cover its subscription. That
converts a silent failure into a visible one without fixing it, and multiplies
the work by the number of modules — which is the same mistake KB-20 describes.

**Meanwhile:** restart the module (`POST /api/v1/modules/{name}/start`) — after
reading KB-4.

---

## KB-11
### `SubscribeEvents` has no readiness signal

**Symptom.** An event published in the microseconds after a module's `Start`
returns reaches nobody.

**Why.** The module's `SubscribeEvents` call returns a stream as soon as the RPC
is *sent*; Core's handler — which is what actually calls `Bus.Subscribe` — may
not have run yet. There is nothing in the contract to wait for.

**Evidence it is real:** `aicheck` hit it intermittently, and `obsidiancheck`
and `notepadppcheck` both republish on a timer for exactly this reason. Three
harnesses working around the same gap is a design signal, not three
coincidences.

**The fix.** Either have Core's `SubscribeEvents` handler call
`grpc.SendHeader` once the bus subscription exists (the module then blocks on
`stream.Header()`), or send one sentinel `Event` as the first message. The first
is invisible to any module that does not opt in, so it is the safer of the two.
Document whichever is chosen in `proto/module.proto` next to the RPC.

**Refuse.** Sleeping after `Start`. And refuse treating "every publisher
republishes forever" as the design — that is a harness affordance for a gap in
the contract.

---

## KB-12
### The webhook route requires the admin token, so third parties cannot use it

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

**Why it matters.** The HMAC signature exists precisely so an untrusted caller
can prove a payload without holding an admin credential. Requiring both means
either the third party holds your admin token — in which case it can start and
stop modules and read your secrets, and the signature is redundant — or the
route cannot be used for its stated purpose.

**Is it a bug?** Defensible either way, and that is the point: nothing in the
code or the docs says which was intended. Decide it deliberately. If webhooks
are meant to be reachable by outside services, exempt the route from the bearer
check and let the signature do its job. If they are not, say so in
`proto`/`api` docs and drop the signature machinery's implied promise.

**Refuse.** Leaving it ambiguous, or exempting the route without deciding
whether `webhook.<source>` events should be publishable by anyone who holds the
webhook secret.

---

## KB-13
### An in-process module's `Start` context dies when the HTTP response is written

**Symptom.** `echo` reports `running` and echoes nothing, after being started
through `POST /api/v1/modules/echo/start`.

**Why.** The admin API passes the **HTTP request's** context into
`Module.Start`, while `main.go` passes a process-lifetime one. An in-process
module that derives long-running work from the ctx therefore dies when the
response is written. `echomodule` does exactly that.

**Out-of-process modules are immune** — they build their own
`context.Background()` and the Proxy uses the ctx only to bound `callStart`. All
five real modules do this. The choice is settled in practice; it is simply not
written down.

**The fix.** Two parts. Pass a process-lifetime context from the admin route,
*and* state in `Module.Start`'s doc comment what the ctx means — because the
next module author will read that and nothing else.

**Refuse.** Fixing `echomodule` alone. The next in-process module makes the same
mistake for the same reason.

---

## KB-14
### Startup is serial and precedes the listener

**Symptom.** Core takes N × 15 seconds to open its port when N modules are slow
or failing.

**Why.** Order is: config → store → bus → secrets probe → module registration →
signal handler → `StartAll` → **then** the HTTP listener. Each failing module
can burn its full 15s dial timeout before the next is tried.

**Why it is getting worse.** This lineage keeps adding modules. Six today.

**The fix.** Start modules concurrently, or open the listener first and let
`StartAll` run behind it. The second also makes `/healthz` answer during a slow
boot, which is what a health probe is for.

**Refuse.** Trimming the dial timeout. It trades a slow boot for a flaky one.

---

## KB-15
### Nothing restarts a module that failed at start, and nothing notices one that dies

**Symptom.** A module that failed to start stays failed until someone notices. A
folder on a removable drive goes away, the module goes unhealthy, and it never
recovers on its own even after the folder comes back — its watch is gone.

**Why.** `StartAll` isolates the failure and Core keeps serving, which is
correct. Recovery is a manual `POST /api/v1/modules/{name}/start` — and per KB-4
that call is itself a trap.

**The fix.** A supervised-restart policy, as a plan of its own: backoff, a
failure budget, and a rule for what "dead" means (which needs KB-3's health
polling to be answerable at all). **Fix KB-4 first**, or restart automates the
wedge. Keep the AI module's distinction when writing it: a failed completion is
deliberately not retried, because it costs money and may not be idempotent.

**Refuse.** Retry loops bolted into individual modules. Plans D, E, F, G and H
were each explicitly told not to do this, and the reason holds: a module cannot
know whether restarting is safe.

---

## KB-16
### `pgstore` does not run its own migrations

**Symptom.** Setting `NEXUSCORE_DATABASE_URL` against a fresh database fails at
boot.

**Why.** The migrations in `deploy/migrations/` (`0001_init.sql`,
`0002_module_records.sql`) are an operator step. Core's error message says so,
which is the only thing saving this from being worse.

**The fix.** Run migrations at startup, or ship a migration command. Until then
it is a documented manual step — `OPERATIONS.md`.

**Refuse.** Auto-creating tables ad hoc from the store code. That is how schemas
drift between deployments.

---

## KB-17
### Losing `NEXUSCORE_SECRETS_KEY` is unrecoverable

**Symptom.** Every secret in the file backend is permanently unreadable.

**Why.** The file store encrypts with that key and nothing else. There is no
escrow, no passphrase derivation, no recovery path — deliberately.

**The fix.** This is a property, not a defect. What is missing is the operational
half: say it loudly at the point of use, and give operators a documented rotation
procedure (write the new key, re-`PUT` every secret, verify, retire the old
file).

**Refuse.** Deriving the key from something "convenient" like the hostname or
the admin token. That trades an unrecoverable key for a guessable one.

---

## KB-18
### Module ids are unvalidated

**Symptom.** None yet.

**Why.** A module id is a bare string used to build env-var names, topic
prefixes and secret prefixes. Nothing validates it. A module named `a.b` or with
a leading dot would produce topics and secret keys that do not mean what they
look like.

**The fix.** Validate at registration: lowercase, alphanumeric plus hyphen, no
dots. One function, called from `config` and `Manager`.

**Refuse.** Relying on "nobody would do that" — the id is operator-supplied via
`NEXUSCORE_MODULES`.

---

## KB-19
### `store.Store` carries two unrelated responsibilities

**Symptom.** Adding a store backend means implementing events *and* module
records; `pgstore`'s compile-time assertion breaks the build until both exist.

**The fix.** Split into `EventStore` + `RecordStore`, composed into `Store`. The
next addition is then a new interface rather than a four-place lockstep edit.
Prefer additive migrations and struct fields over interface changes regardless.

Related and worth doing at the same time: `module_records` still lacks
`sync_scope` and `updated_at` from the design, omitted because nothing reads
them. Adding them later is an additive migration plus additive struct fields —
keep it that way.

**Refuse.** Widening `Store` again.

---

## KB-20
### Six near-identical modules and six near-identical harnesses

**Symptom.** Every cross-cutting fix — KB-10, KB-11, the lifecycle, the
env-var names — has to be made six times, and will drift.

**Why.** A module may not import `core/internal/*`, and there is nowhere else to
put shared code, so each plan copied the previous one. `modules/ping`, `discord`,
`telegram`, `ai`, `obsidian` and `notepadpp` re-declare the spawn env-var names
and have the same `main.go` six times; `runState`, the teardown ordering and the
refuse-then-drain lifecycle are the same code five times. Plan H went further:
`modules/notepadpp` is `modules/obsidian` with different nouns — a second
complete copy of a folder watcher, a self-write guard, a path validator and an
atomic write. The six `core/cmd/*check` harnesses are the same program six
times.

**The fix.** A small helper under `proto/` — the one place both sides may
import — holding the env-var constants, a `Serve(ModuleServiceServer)` entry
point and the lifecycle, plus a shared "stand up real Core infrastructure and
register one out-of-process module" test helper for the harnesses. Then a second
helper for "watch a folder, write into it safely, do not echo yourself". **Do it
before a third folder watcher exists.**

One real constraint on the design: `proto/` currently contains only generated
code. Putting hand-written code there is a decision to make deliberately, not to
slide into.

**Refuse.** A seventh copy. Also refuse moving the shared code into
`core/internal/*` — the import ban is what keeps modules genuinely
out-of-process.

---

## KB-21
### Cosmetic

- **Doubled error prefix.** `config: config: NEXUSCORE_ADMIN_TOKEN is required`
  — `main.go` wraps an error the `config` package already labelled.
- **An oversized `PUT /secrets/{key}` body is reported as `invalid JSON body`**
  rather than as too large (`AUDIT.md` A-3). The 64 KiB cap itself works.
- **`config.Config.DatabaseURL`'s doc comment still claims Core refuses to start
  when it is set.** It does not — `pgstore` has been wired in since Plan B. Two
  lines of stale comment that will mislead the next reader.
- **Nine Go files cite two design documents that are not in the repo:**
  `docs/NexusCore_Consolidated_Architecture.md` (the bus design, the secrets
  design, "About pgstore", "what comes next") and `docs/architecture-review.md`
  (the webhook timing-attack reasoning, the module design rationale). Neither
  has ever been here. The reasoning they carry is load-bearing — it is why the
  bus drops rather than blocks, and why the signature comparison is
  constant-time — so this is a real loss, not a broken link.
- **Stray build artefacts in the repo root:** a `telegram` binary and two empty
  `*-go-tmp-umask` files, from someone running `go build ./modules/telegram`
  without `-o`. Not gitignored (`.gitignore` covers `/nexuscore` and `/bin/`,
  not other module names).

**The fix.** Each is a one-line change, except the missing design documents —
find them, or replace the citations with the reasoning they were carrying. They
are here so they stop being rediscovered.

---

## Where these came from

| Source | What it contributed |
| --- | --- |
| `AUDIT.md` | A-1→A-3, B-1→B-5, C-2/C-4/C-5, D-3 — a design review as of the Plan D merge, with reproductions |
| `RUNBOOK.md` §4, §8 | The five traps and the defect status table, all reproduced against a running Core |
| `PLAN_BDEFGH_MERGE.md` | The lineage's view: which defects each module plan collided with |
| This session | KB-9 (Plan H), KB-12 (webhook auth), and fresh reproductions of KB-1 and KB-4 |

The originals are kept as history. `AUDIT.md` in particular is explicitly scoped
"as of the Plan D merge" and its counts are stale by design — this file carries
the current ones.
