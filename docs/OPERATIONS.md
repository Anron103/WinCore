# OPERATIONS — running NexusCore day to day

How the running system behaves, how to see what it is doing, and how to change,
restart or roll back a deployment. Everything marked **verified** was reproduced
against a running Core.

This file is the *operations* half of the old `RUNBOOK.md`. The *defects* half —
the five traps and the known-defect table — now lives in `KNOWN_BUGS.md`, one
entry per problem with its reproduction and its real fix. Where a procedure
below depends on one of them, it says which.

> **Where everything lives:** [README.md](../README.md) has the index of all twelve
> documents. It is the only copy — a nav table repeated in every file drifts,
> and these five had already stopped listing `FIXING.md`, `FIXED_BUGS.md` and
> `MANUAL_TESTS.md`.

**Scope** is what is merged: Core, the module contract, and the six modules
(`echo`, `discord`, `telegram`, `ai`, `obsidian`, `notepadpp`). Plan H's
`notepadpp` is the Obsidian module under another name and another folder, so it
behaves identically everywhere this file names Obsidian — including the
start-wedge trap (`KNOWN_BUGS.md` **KB-4**), which is the one to read before
restarting it.

**Before you touch anything, the five that will cost you an hour.** Each is
verified and each has a full entry in `KNOWN_BUGS.md`:

| # | Trap | Entry | Status |
| --- | --- | --- | --- |
| 1 | Starting a module that is already running used to wedge it permanently. It is now refused with `409` and the running module is untouched. | **KB-4** | **fixed** |
| 2 | Module processes get orphaned — on `kill -9`, on a failed HTTP bind, and on Windows for anything but Ctrl+C. The bind path and the Unix case are fixed; **the Windows job object is unverified on a real Windows host.** | **KB-7** | partly fixed |
| 3 | One open dashboard tab used to hold shutdown for the full 10s. Streams are now closed first and modules get their own budget — measured at 3 ms. | **KB-6** | **fixed** |
| 4 | `echo` used to be in the default module list and doubled every event. The default is now no modules; ask for `NEXUSCORE_MODULES=echo` by name. | **KB-5** | **fixed** |
| 5 | The bus drops at 64 events per subscriber. It still drops — that is the design — but the drop is now counted (`Bus.Stats`) and logged. | **KB-8** | partly fixed |

**The one that shaped what the system could do at all is also fixed.** A rule
can now publish into a module's namespace, and `POST /api/v1/rules` creates
one — so the AI, Obsidian, Notepad++, Discord and Telegram inbound halves are
reachable without a check harness. It is **off by default**
(`NEXUSCORE_RULES_ENABLED`) and rate-limited when on. `KNOWN_BUGS.md` **KB-1**
and **KB-2**, `SETUP.md` §0.

**What is still open and worth knowing before you start:** two folder watchers
can be pointed at one folder and a pair of rules will loop them forever
(**KB-9**); a dropped module subscription is never re-established (**KB-10**);
nothing restarts a module that died (**KB-15**); and `pgstore` still does not
run its own migrations (**KB-16**).

---
## 1. Reading the system in four commands

```bash
TOKEN=$NEXUSCORE_ADMIN_TOKEN; U=http://localhost:8080
curl -s $U/healthz                                        # is the process up
curl -s -H "Authorization: Bearer $TOKEN" $U/api/v1/config    # how it is wired
curl -s -H "Authorization: Bearer $TOKEN" $U/api/v1/modules   # what it thinks of its modules
curl -s -H "Authorization: Bearer $TOKEN" "$U/api/v1/events?limit=20"  # what has happened
```

What each one is worth:

- **`/healthz`** is liveness only, and it is exempt from auth. It returns `200`
  with every module dead. It answers "is the HTTP server up", nothing else.
- **`/api/v1/config`** is the fastest way to catch a misconfigured deployment:
  `database` (`memory` vs `postgres`), `secrets_backend` (`keyring`, `file`,
  `unavailable`), `listen_addr`, `cors_origins`.
- **`/api/v1/modules`** reports a *memory*, not an observation — see §3.
- **`/api/v1/events`** is the real evidence that a module is working: payloads
  are base64 (`Payload` is Go `[]byte`), so pipe through
  `| python3 -c 'import sys,json,base64;[print(base64.b64decode(e["payload"]).decode()) for e in json.load(sys.stdin) if e.get("payload")]'`.

Full request/response detail for every route is in `TESTING.md` §6.

---

## 2. Boot: what is fatal and what is not

Order in `core/cmd/nexuscore/main.go`: config → cluster membership → store →
bus → secrets probe → module *registration* → signal handler → **the HTTP
listener** → `StartAll`. The listener opens *before* the modules are started, so
a slow module no longer delays the port answering — that was `AUDIT.md` B-3 and
it is fixed (`KNOWN_BUGS.md` **KB-14**). Membership is first because it is local
state: a misspelt `NEXUSCORE_ROLE` should be refused before a database
connection is opened.

**Fatal — Core exits 1 and prints `nexuscore: fatal`** (all verified):

| Cause | Error you get |
| --- | --- |
| `NEXUSCORE_ADMIN_TOKEN` or `NEXUSCORE_WEBHOOK_SECRET` unset | `config: config: NEXUSCORE_ADMIN_TOKEN is required but not set` |
| A module listed twice in `NEXUSCORE_MODULES` | `config: config: NEXUSCORE_MODULES lists "echo" more than once` |
| A module in the list that is not built in and has neither `_COMMAND` nor `_ADDR` | `module "nosuch" is not built into Core: set NEXUSCORE_MODULE_NOSUCH_COMMAND …` |
| `_COMMAND`/`_ADDR` set for `echo` (built in) | `module "echo" is built into Core, so it takes no NEXUSCORE_MODULE_ECHO_COMMAND or _ADDR` |
| `NEXUSCORE_DATABASE_URL` set and unreachable | `connecting to NEXUSCORE_DATABASE_URL (did you run deploy/migrations/0001_init.sql …)` |
| `NEXUSCORE_ROLE` is not one of the three roles | `config: NEXUSCORE_ROLE: cluster: unknown role "primary" (want one of client-only, server, server+aggregate)` |
| A peer listed twice in `NEXUSCORE_PEERS` | `config: NEXUSCORE_PEERS: cluster: peer "10.0.0.2:8080" is listed more than once` |
| `NEXUSCORE_SYNC_ENABLED` with `NEXUSCORE_ROLE=client-only` | `config: NEXUSCORE_SYNC_ENABLED is set but NEXUSCORE_ROLE is client-only, which never publishes or subscribes …` |
| `NEXUSCORE_SYNC_ENABLED` with a `host:port` peer | `config: sync: NEXUSCORE_PEERS entry "10.0.0.2:8080" is not a PostgreSQL connection string …` |
| `NEXUSCORE_SYNC_ENABLED` with no database | `NEXUSCORE_SYNC_ENABLED is set but the active store (memory) cannot replicate …` |
| `NEXUSCORE_SYNC_ENABLED` against `wal_level = replica` | `pgstore: this server has wal_level = "replica", so logical replication cannot work …` |
| `NEXUSCORE_SYNC_ENABLED` without migration 0006 | `pgstore: module_records has no sync_scope column — run deploy/migrations/0006_module_records_sync.sql …` |
| The listen address is taken | `listening on :8080 (is another Core already running?): listen tcp :8080: bind: address already in use` |

The doubled `config: config:` prefix is cosmetic — `main.go` wraps an error the
`config` package already labelled.

**Not fatal — Core serves without the module** (verified):

- A module binary that cannot be spawned →
  `spawn module: fork/exec /no/such/binary: no such file or directory`, status
  `failed`, `/healthz` still `200`, every other module unaffected.
- A module whose `Start` returns an error (missing secret, missing vault, bad
  base URL) → status `failed` with the module's own message, e.g.
  `obsidian: NEXUSCORE_OBSIDIAN_VAULT_PATH "/no/such/vault" cannot be opened`.
- No working secrets backend → `secrets_backend: "unavailable"` and a warning at
  boot. Core runs; every module that needs a credential fails to start with that
  probe error until it is fixed.

**The distinction that matters:** a bad module *spec* kills Core at boot; a
module that *fails to start* does not. If Core will not come up at all, the
problem is configuration, not a module.

**One sharp edge (verified).** If the HTTP listener fails to bind, `run` returns
before `StopAll` — so **already-spawned module processes are orphaned** and Core
exits 1 leaving them running. See `KNOWN_BUGS.md` **KB-7**.

---

## 3. What "running" means, and how to actually check a module

`Manager` sets `running` when `Start` returns nil and **never looks again**
(`AUDIT.md` B-1, D-3). Five modules implement `HealthCheck` against real state —
Discord against the live Gateway, Telegram against its poll loop, AI against its
subscription plus the provider, Obsidian and Notepad++ each against their watch
loop plus a live `stat` of the folder — and **nothing in Core calls any of
them.** There is no route that exposes health.

So `status: running` means "it started once". It does not mean the Discord
gateway is connected, the Telegram poll loop is alive, or the watched folder
still exists.

**How to check a module for real, without gRPC tooling — drive it and watch the
bus** (verified for Obsidian; Notepad++ is the same module under another name):

```bash
# Obsidian: touch a note, then look for the event
echo hello > "${NEXUSCORE_OBSIDIAN_VAULT_PATH:?set it to the vault Core is watching}/liveness.md"
sleep 2
curl -s -H "Authorization: Bearer $TOKEN" "$U/api/v1/events?limit=5" | grep note_changed
```

```powershell
# Notepad++: same idea, different topic — and note you do not need Notepad++
# running, because the module watches the folder, not the editor
"hello" | Out-File "$env:NEXUSCORE_NOTEPADPP_FOLDER_PATH\liveness.txt"
# …then look for file_changed in GET /api/v1/events
```

Same shape for the others: send a message in a Discord channel or Telegram chat
the bot can see and look for `module.<id>.message_received`. The AI module
cannot be driven this way — nothing in a running system is allowed to publish
`module.ai.completion_request` (`KNOWN_BUGS.md` **KB-1**).

**To probe `HealthCheck` directly** you need the module's address. For a spawned
module Core picks an ephemeral loopback port and does not report it on any
route — but the module prints it on the stdout it shares with Core:

```
obsidian: ModuleService listening on 127.0.0.1:32937, CoreService at 127.0.0.1:41551
```

Pin it instead if you want it stable: set `NEXUSCORE_MODULE_<NAME>_ADDR` and run
the module yourself, or point Core at that address. The check harnesses
(`core/cmd/*check`) are the supported way to exercise `HealthCheck` end to end;
`TESTING.md` §0 covers them.

---

## 4. Data: what survives, what grows, what is lost

**Events and records**

- Default is `memstore`: **nothing survives a restart**, and it holds at most
  `DefaultMaxEvents` (10,000) events, evicting oldest-first once that is
  reached. It is **not** unbounded — that was true before **KB-5** and this
  paragraph described it for several plans after it stopped being true. What
  matters operationally is the other side of the cap: a busy Core **silently
  loses the oldest history**, and `Evicted()` is the only thing that says how
  much. A Core that needs complete history needs `pgstore`.
- `ListEvents` copies and sorts the whole history on every call, so
  `/api/v1/events` costs more as the store fills — now bounded by the cap
  rather than growing forever.
- `NEXUSCORE_DATABASE_URL` switches to `pgstore`. **`pgstore.Open` does not run
  migrations** — apply everything in `deploy/migrations/` yourself first
  (`0001_init.sql` through `0006_module_records_sync.sql`; every file is
  idempotent, so re-running the set is safe).
  **Be precise about when a missing table bites, because it is not at boot.**
  `Open` connects and pings; it touches no table. So a Core against a database
  with *no* migrations at all still boots, still serves, and still answers
  `/healthz` with `200` — and fails on the first `GET /api/v1/events`. The two
  exceptions are the components that load at startup:
  `NEXUSCORE_RULES_ENABLED` without `0003_rules.sql`, and
  `NEXUSCORE_SCHEDULER_ENABLED` without `0004_schedules.sql`, each of which is a
  real boot failure with a message naming the file. `0005_tasks.sql` is needed
  only once a module reports task status, and its absence is neither a boot
  failure nor visible until then.
- **`?limit=` on `/api/v1/events` defaults to 100, and anything that is not a
  positive integer silently becomes 100 as well** — `limit=0`, `limit=-1`,
  `limit=abc` and an overflowing number all return 100, not the whole history.
  This contradicts `store.Store` and `proto/module.proto`, which both define
  `limit <= 0` as "no limit"; the HTTP layer is the one that differs, and it
  differs *silently*. To read more than 100 events, ask for a number:
  `?limit=10000`. **KB-31**.
- `SaveRecord`/`ListRecords` are implemented and unit-tested but **no module
  uses them**. The first plan that needs durable module state is the one that
  will discover whatever is wrong with them.

**Rules**

- The rule engine is **off unless `NEXUSCORE_RULES_ENABLED` is set**, because a
  rule can publish onto any topic — including the module `*_request` topics
  nothing else in a running Core can reach (**KB-1**) and the AI module's, which
  costs money (**KB-2**). With it off, nothing is loaded and nothing is
  evaluated.
- Rules live in the store alongside events and records: `rules.Store` is its
  own interface, implemented by both `memstore` and `pgstore`, so `store.Store`
  did not have to be widened a third time (**KB-19**).
- With `memstore` the rule set is **empty at every boot** — a rule is
  configuration, and `memstore` loses it with everything else. Rules in
  production means `pgstore`.
- **There is a rules API**, and it is the normal way to write one:
  `GET/POST/PUT/DELETE /api/v1/rules` plus `GET /api/v1/rules/budget`, all
  behind the admin token. Every write calls `Engine.Reload()` before it
  answers, so a rule takes effect at a known moment rather than within a
  polling window. This paragraph used to say the opposite — it was written
  before Plan I closed **KB-1** and was not revisited; `smoke-test.sh` has
  exercised these routes since. SQL against the `rules` table still works and
  is picked up on restart or on `NEXUSCORE_RULES_RELOAD_INTERVAL`, which is
  what a deployment writing rules straight into Postgres needs.
- The startup log line says how many loaded:
  `msg="rules: engine started" rules=1 max_chain_depth=3 reload_interval=30s`.
  A rule the store holds but that fails validation is logged and skipped, not
  fatal — one bad row does not take the others out.
- Events the engine publishes carry `"source":"rules"` and are persisted like
  any other, so they appear in `GET /api/v1/events` and on the SSE stream.
- A rule whose action topic matches its own pattern would loop; the engine
  stops such a chain after 3 hops and logs
  `msg="rules: chain depth limit reached"`. If you see that line, a rule is
  feeding itself.

**Workflows**

- The workflow engine is **off unless `NEXUSCORE_WORKFLOWS_ENABLED` is set**,
  and it is the first component for which *both* earlier reasons apply at once.
  It has the rule engine's capability — a step publishes onto a module's inbound
  `*_request` topic — and the scheduler's migration problem, since turning it on
  against a database without `deploy/migrations/0007_workflows.sql` is a boot
  failure.
- **A workflow step is not counted by the rule engine's budget.** `GET
  /api/v1/rules/budget` reports nothing about workflow steps, because KB-2's
  limits are counters inside `rules.Engine` and a workflow publishes directly.
  `NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` (default 16) bounds *concurrency*,
  not spend: 16 concurrent runs of a five-step workflow is 80 requests,
  repeatedly. If a workflow step targets a module that charges per event, that
  is the number to think about. **KB-33.**
- **There is a workflows API**, and it is the normal way to write one:
  `GET/POST/PUT/DELETE /api/v1/workflows`, `GET /api/v1/workflows/{id}`, and the
  read-only `GET /api/v1/workflows/runs`, `/runs/{id}` and `/stats` — all behind
  the admin token. Every write calls `Engine.Reload()` before it answers. Runs
  are read-only on purpose: the engine is the only thing that may say a run
  happened. SQL against the two tables still works and is picked up on restart
  or on `NEXUSCORE_WORKFLOWS_RELOAD_INTERVAL`.
- **A step against Discord, Telegram, Obsidian or Notepad++ always reports
  success**, because those four publish no result event — the step succeeds when
  its request reaches the bus, which is not the same as the module having done
  anything. Only `module.ai.completion_result` gives a real answer today.
  **KB-34.**
- A step that *does* name a result topic fails on timeout (30s by default, 10
  minutes maximum) rather than hanging, and the failure names the topic it was
  waiting on. A stopped module looks exactly like a slow one until then.
- **Interrupted runs are abandoned, not resumed.** A clean shutdown fails its
  own in-flight runs; a crash leaves them `running` and the next boot sweeps
  them, logging `msg="workflows: runs were still in flight when this Core last
  stopped"`. Either way the row records the step it reached and the reason. The
  engine cannot know whether the step it was waiting on happened, and no module
  here is idempotent, so re-running it would risk duplicating a side effect that
  already landed. Find them with
  `GET /api/v1/workflows/runs?status=failed`.
- The sweep closes every `running` row in **this database**, with no notion of
  which process wrote it. That is correct for one Core per database — runs never
  replicate — and wrong for two Cores sharing one, which is not supported.
- With `memstore` both the workflows *and* their runs are **empty at every
  boot**, so the restart guarantee degrades to "within one process's life".
  Workflows in production means `pgstore`.
- Events the engine publishes carry `"source":"workflows"` and are persisted
  like any other. The engine ignores events carrying that source, which is what
  stops a workflow triggering on `module.*` from feeding itself.
- The startup log line says how many loaded and how many runs it closed out:
  `msg="workflows: engine started" workflows=2 abandoned_runs=0 max_concurrent_runs=16`.
  A workflow the store holds but that fails validation is logged and skipped,
  not fatal.
- A run refused because the concurrency limit was reached is **dropped, not
  queued**, counted in `GET /api/v1/workflows/stats` as `refused`, and logged
  once and then every hundredth.

**Schedules**

- The scheduler is **off unless `NEXUSCORE_SCHEDULER_ENABLED` is set** — but
  not for the rule engine's reason. A schedule can only publish into
  `scheduler.<its name>.fired`, which nothing acts on until a rule says so. It
  is off because turning it on against a database without
  `deploy/migrations/0004_schedules.sql` is a boot failure, and an upgrade
  should not break a running Core by default.
- Schedules live in the store alongside events, records and rules;
  `scheduler.Store` is its own interface on the same types, so `store.Store`
  did not have to be widened a fourth time (**KB-19**).
- With `memstore` the schedule set is **empty at every boot**, and there is no
  API, so a `memstore` Core with the scheduler on will never fire anything.
  Schedules in production means `pgstore`.
- **There is no schedules API.** Schedules are written with SQL against the
  `schedules` table, and picked up on restart, when something calls `Reload()`
  (nothing does yet), or on `NEXUSCORE_SCHEDULER_RELOAD_INTERVAL` if set.
- Cron is the standard five fields plus `@daily`/`@hourly`/`@every 90m`, with
  **no seconds field**, and one second is the shortest `@every` accepted — the
  library rounds anything below it up, so it is refused rather than silently
  slowed. Expressions run in `NEXUSCORE_SCHEDULER_TIMEZONE` (default the host's
  local zone); a single schedule overrides that with `CRON_TZ=Zone …` inline.
  An unknown zone is refused at boot with the variable named.
- The startup log says what is running:
  `msg="scheduler: schedule started" name=nightly-summary cron="0 7 * * *" topic=scheduler.nightly-summary.fired`
  then `msg="scheduler: started" schedules=1 location=Europe/Prague reload_interval=30s`.
  A stored schedule that fails validation is logged and skipped, not fatal.
- Events a schedule fires carry `"source":"scheduler"` and are persisted like
  any other, so they appear in `GET /api/v1/events` and on the SSE stream. The
  payload names the schedule, its id, its expression and the firing time.
- **A missed firing is simply missed.** A Core that is down at 07:00 does not
  catch up, and nothing records that it should have fired. If a schedule
  matters, alert on the *absence* of its event rather than trusting the
  Scheduler to tell you.
- A firing whose store write fails is logged (`msg="scheduler: fired and
  published but failed to persist"`) — the event still reached the bus, so
  subscribers acted and only the history is missing.

**Tasks**

- **There is no switch.** Unlike the rule engine and the scheduler, task
  reporting has no `NEXUSCORE_TASKS_ENABLED`, because a task record causes
  nothing to happen and nothing loads tasks at startup. Opting in is the
  *module's*, done by calling `CoreService.ReportTaskStatus` at all; a module
  that never calls it has no tasks and is unaffected.
- Consequently a Core pointed at a database **without**
  `deploy/migrations/0005_tasks.sql` **still boots and serves**. The missing
  table surfaces as an error on the first module that reports, and only for that
  module. This is the deliberate difference from `0004_schedules.sql`, which is
  a boot failure.
- Tasks live in the store alongside events, records, rules and schedules;
  `tasks.Store` is its own interface on the same types, so `store.Store` did not
  have to be widened a fifth time (**KB-19**).
- **No module reports task status yet.** Until one does, the `tasks` table stays
  empty on any normal deployment.
- **There is no tasks API.** With `pgstore` a task is read with `SELECT`; with
  `memstore` there is no way to see one at all. The query worth having is
  `SELECT module_id, status, count(*) FROM tasks GROUP BY module_id, status`.
- A task's `error` is only ever set on `failed`. Any other status clears it, so a
  task that reads `running` is never carrying the previous attempt's reason —
  and a long message is truncated to 4 KiB rather than the write being refused.
- **Nothing reaps a task.** A module that dies mid-job leaves its task `running`
  for ever; nothing sweeps and nothing marks it stale. If tasks matter to you,
  alert on `status='running' AND updated_at < now() - interval '…'` rather than
  expecting Core to notice.
- **A task transition publishes nothing on the bus**, so no rule can react to a
  job failing. That is intentional for now (an event per status change is four
  events per job on a chatty module) and it is the first thing anyone will want;
  `docs/ROADMAP.md` part 5.
- With `memstore` the cap is `DefaultMaxTasks` (10,000) and it evicts **finished
  tasks only**. A Core holding 10,000 simultaneously unfinished jobs grows rather
  than dropping live work — that is deliberate, and it is also the honest symptom
  of a module that stopped reporting completion. Nothing logs when it happens.

**Cluster membership**

- The boot log says what this node thinks it is, before the port opens:
  `msg="nexuscore: cluster membership" role=server+aggregate peers=2 peer_addrs=postgres://nexuscore:***@10.0.0.2:5432/nexuscore,…`.
  A Core nobody configured logs `role=client-only peers=0`, which is the normal
  single-node case and not a degraded one.
- **Core dials no peer, with sync on or off.** With `NEXUSCORE_SYNC_ENABLED`
  unset — the default — the peer list is inert and a peer being down, wrong or
  imaginary has no effect on this Core at all; `autotest.sh` step 14 asserts that
  by watching an address it owns. With sync on, the replication connection is
  made by the **local PostgreSQL server** to the peer's, and the only thing Core
  itself opens is one catalog read at startup.
- **A peer address is a PostgreSQL connection string** from Plan M on, not
  `host:port`. Older notes and older `.env` files say otherwise; a `host:port`
  entry is now refused at boot. The membership log line **redacts** any password
  in it, so what you see there is not literally what you configured.
- **Changing `NEXUSCORE_ROLE` or `NEXUSCORE_PEERS` takes a restart**, by design —
  membership here is configuration, not something the nodes negotiate. There is
  no route and no signal that changes either at runtime.
- A misspelt role is a **boot failure**, not a fallback to the default: the whole
  point is that a server which quietly came up `client-only` would work perfectly
  and keep nothing. A duplicate peer is likewise refused rather than collapsed.
- **The role now gates one thing: replication.** `client-only` never publishes or
  subscribes, and asked to (`NEXUSCORE_SYNC_ENABLED`) it refuses to boot.
  `server+aggregate` receives rows for modules it does not run; `server` does
  not. Every route is still served identically by all three.
- `GET /api/v1/config` does **not** report the role, the peers or the
  subscription state. Until it does, the boot log is the only place to read them
  from a running process — and for whether replication is actually *flowing*, the
  only place at all is `pg_stat_subscription` on the subscriber.

**Replication (`NEXUSCORE_SYNC_ENABLED`)**

- **Nothing here retries, and that is correct.** Once a subscription exists,
  PostgreSQL's apply worker reconnects on its own. A peer that was unreachable at
  startup is logged as an error and the Core serves without it — but its
  subscription was never created, so **that peer starts flowing only after a
  restart**. One unreachable peer never affects the others.
- **What a running node did is in two places.** `nexuscore: sync manager` lists
  the publications this node offers and which were created or dropped this boot;
  one `nexuscore: sync peer` line per peer gives the subscription name, whether it
  was `created`, `replaced`, `unchanged` or `dropped`, and what it subscribes to.
  Peers are identified by subscription name rather than address, because an
  address can carry a password.
- **Is it actually replicating?** On the subscriber:

  ```sql
  SELECT subname, pid IS NOT NULL AS running, latest_end_lsn, latest_end_time
    FROM pg_stat_subscription;
  ```

  `running = false` with a subscription that exists means the apply worker is
  dying and restarting — the reason is in the **PostgreSQL** log, not Core's.
  The usual causes are a missing column on this side (migration 0006 not applied
  here) and a publication named that the publisher does not have.
- **Rows stopped arriving for one module.** Almost always the publisher no longer
  offers it: check `SELECT pubname FROM pg_publication` there. Core warns at
  startup on the subscriber — *"this peer publishes nothing for some modules this
  node runs"* — naming the modules. Either the peer dropped that module from
  `NEXUSCORE_MODULES`, or it has not restarted since sync was enabled.
- **Widening a node's scope does not back-fill.** Promoting a node to
  `server+aggregate`, or adding a module to its list, applies from the restart
  onward; the rows it filtered out before stay where they are. Replication is
  forward-only by design, because with no conflict resolution an initial copy
  into a table that already holds those primary keys ends as a duplicate-key
  error that stops the apply worker for good. Back-filling is a deliberate
  `pg_dump`-and-load of the rows in question, done while nothing else is writing
  them.
- **Decommissioning a node: drop its subscriptions first, while its peers are
  still up.** `DROP SUBSCRIPTION` also drops the replication slot on the
  publisher, and a slot orphaned on a publisher **pins that publisher's WAL
  indefinitely** — this is the one failure in this area that takes a server down
  rather than making data late. If the peer is already gone:

  ```sql
  -- on the subscriber
  ALTER SUBSCRIPTION "nexuscore_from_abc123def456" SET (slot_name = NONE);
  DROP SUBSCRIPTION "nexuscore_from_abc123def456";
  -- then, on the publisher when it is back
  SELECT pg_drop_replication_slot('nexuscore_from_abc123def456');
  ```

- **Turning it off** is unsetting `NEXUSCORE_SYNC_ENABLED` and restarting, which
  stops Core touching any of it — but leaves the publications and subscriptions
  in place and still streaming. To actually stop replication, drop the
  subscriptions as above and then the publications
  (`DROP PUBLICATION "nexuscore_sync_global"`, `"nexuscore_sync_all"`,
  `"nexuscore_sync_module_<id>"`). The full list is at the foot of
  `deploy/migrations/0006_module_records_sync.sql`.
- **`local-only` rows never leave, and there is no way to make one leave.** They
  are in no publication, so no role, no configuration and no restart carries one
  off the node that wrote it. If you need a row on another node, it was written
  with the wrong scope.

**Secrets**

- `GET /api/v1/config` → `secrets_backend` tells you which of the three is live.
- File backend: `NEXUSCORE_SECRETS_KEY` must be base64 decoding to **exactly 32
  bytes** (`openssl rand -base64 32`). **Change or lose that key and every
  stored secret is unrecoverable** — AES-256-GCM, no derivation, no escrow. The
  file is not corrupt; it is just undecryptable. Recovery is: delete
  `secrets.enc` and re-store every credential.
- Keyring backend: `List` reads a *separate index file*
  (`secrets.index.json`, next to the file-store path or under
  `<UserConfigDir>/nexuscore/`). Credentials written into the OS keyring out of
  band never appear in `GET /api/v1/secrets`, and losing the index empties the
  list while `Get` keeps working. Not a bug — do not go hunting for one.
- Values never come back out over HTTP: `GET /api/v1/secrets` returns names
  only, and there is no read route.

---

## 5. Security surface as configured

- Every route needs `Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN`, compared in
  constant time. Two exemptions, both deliberate: `GET /healthz` and any
  `OPTIONS` (CORS preflight carries no auth header).
- `NEXUSCORE_CORS_ORIGINS` defaults to `*`, and the Plan C widening allows
  `Authorization` plus `PUT`/`DELETE`. That is fine on localhost and wrong the
  moment the port is reachable from elsewhere — set it to the dashboard's origin.
- Webhooks require a hex HMAC-SHA256 of the **raw body** keyed with
  `NEXUSCORE_WEBHOOK_SECRET`, in `X-NexusCore-Signature`; unsigned or wrong →
  `401`. Body cap 1 MiB. **They also require the admin bearer token** — the auth
  middleware wraps the whole handler and exempts only `/healthz` and preflight,
  so a third-party service cannot post one without holding a credential that
  would let it stop your modules. Verified; see `KNOWN_BUGS.md` **KB-12** for
  whether that is intended.
- A module's identity is assigned by Core, never taken from the wire: `Source`
  on every published event comes from the Proxy's configured name, and secret
  keys are forced into `<module_id>.`.
- Module ids are unvalidated bare strings (`AUDIT.md` B-5) — an id containing a
  dot will produce confusing topic namespaces. Keep them `[a-z0-9]`.

---

## 6. Changing it: upgrade, replace, roll back

### Rebuild and hot-swap one module

The supported path, and the reason modules are separate processes. A module
lives in the Core binary now, so the file you replace is that binary — Core
re-resolves its own path on every spawn, so the next `start` runs the new one:

```bash
go build -o bin/nexuscore ./core/cmd/nexuscore   # build the new one first
curl -X POST -H "Authorization: Bearer $TOKEN" $U/api/v1/modules/obsidian/stop
# confirm it really stopped before starting again — see KNOWN_BUGS.md KB-4
curl -s -H "Authorization: Bearer $TOKEN" $U/api/v1/modules
curl -X POST -H "Authorization: Bearer $TOKEN" $U/api/v1/modules/obsidian/start
```

`stop` kills the process; `start` spawns the binary again, so replacing the
file between the two is the swap. **Verify the status
between the two calls** — if `stop` did not take, `start` wedges it
(`KNOWN_BUGS.md` **KB-4**).

Changing a module's *configuration* (vault path, watched folder path, AI base
URL) is not hot-swappable: it is read at spawn time from Core's environment, so
it needs a Core restart.

### Add a module to a running deployment

Configuration, not code (`main.go` has needed no edit since Plan D):

```bash
export NEXUSCORE_MODULES=obsidian,ai
export NEXUSCORE_AI_BASE_URL=... NEXUSCORE_AI_MODEL=...
```

Naming it in `NEXUSCORE_MODULES` is enough: the module is in the binary and
Core spawns itself to run it. Per-module settings follow
`NEXUSCORE_<MODULE_ID>_<SETTING>`; `NEXUSCORE_MODULE_<NAME>_COMMAND` / `_ADDR`
are only for a module that is *not* in this binary. Store
credentials first (`PUT /api/v1/secrets/<module>.<name>`) — a module that starts
without its secret is a `failed` module.

### Change the wire contract

`proto/module.proto` is **additive only**: new fields and new RPCs are fine;
renumbering or removing is not, and five modules now depend on it. Regenerate
with the exact command in `proto/README.md`, then rebuild **every** module —
they consume the stubs through a `replace` directive, so there is no version to
bump, but a stale binary is a stale contract.

### Upgrade a dependency

The workspace is **Go 1.22**, and that bounds what you can take: `fsnotify`
v1.10 requires Go 1.23, which is why `modules/obsidian` and `modules/notepadpp`
both pin v1.9.0. Raising the toolchain is a decision for all eight workspace
modules at once, not a side effect of a library bump. After any change: `go work sync`, then `go mod tidy`
in the module you touched, then `./autotest.sh`.

### Roll back / overwrite

Everything is in git and the tree is clean apart from the current work. A module
is a directory plus one line in `go.work`, one entry in `autotest.sh`'s `PKGS`
and in whichever of `XC_LINUX` / `XC_WINDOWS` claim it, and one step block —
removing it is exactly those four edits and
`rm -rf modules/<name> core/cmd/<name>check`. Core needs no edit, because Core
never referenced it. (`notepadpp` is in `XC_WINDOWS` only: Notepad++ is a
Windows program, so `GOOS=linux` is deliberately not claimed for it even though
the code compiles there.)

### Before you trust any of it

```bash
./autotest.sh
```

22 steps, exit 0 only if all pass; `TESTING.md` §0 says what each proves and
which need optional credentials. It is the single gate — run it after every
change above.

---

## 7. Cold restart: the procedure that always works

When the state is confusing — wedged module, missing events, "it says running
but nothing happens":

```bash
# 1. Stop Core (SIGTERM, not -9, and close any dashboard tab first)
kill -TERM $(pgrep -f bin/nexuscore)

# 2. Clear orphans — Core does not always take them with it
pgrep -laf 'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'
pkill -f 'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'

# 3. Check nothing holds the ports
ss -ltnp | grep -E '8080|1270'

# 4. Start Core and read the first twenty lines of its log — every module
#    registration, every failure, and each module's listening address are there
./bin/nexuscore 2>&1 | tee core.log

# 5. Confirm what it thinks, then confirm what is true
curl -s -H "Authorization: Bearer $TOKEN" $U/api/v1/modules
echo hello > "${NEXUSCORE_OBSIDIAN_VAULT_PATH:?set it to the vault Core is watching}/liveness.md" && sleep 2 && \
  curl -s -H "Authorization: Bearer $TOKEN" "$U/api/v1/events?limit=5" | grep note_changed
```

The same five steps on Windows Core:

```powershell
# 1. Ctrl+C in Core's console window — not Task Manager, or step 2 is guaranteed
# 2. Clear orphans
Get-Process obsidian, notepadpp, ai, discord, telegram -ErrorAction SilentlyContinue | Stop-Process -Force
# 3. Check the ports
netstat -ano | findstr ":8080"
# 4. Start Core, keeping its output where you can read it
.\bin\nexuscore.exe 2>&1 | Tee-Object core.log
# 5. Confirm what it thinks, then confirm what is true
curl.exe -s -H "Authorization: Bearer $env:NEXUSCORE_ADMIN_TOKEN" http://localhost:8080/api/v1/modules
"hello" | Out-File -Encoding utf8 "$env:NEXUSCORE_OBSIDIAN_VAULT_PATH\liveness.md"
curl.exe -s -H "Authorization: Bearer $env:NEXUSCORE_ADMIN_TOKEN" "http://localhost:8080/api/v1/events?limit=5"
```

Step 5 is the whole point: **check what it thinks, then check what is true.**
Until something in Core polls `HealthCheck`, those are two different questions.
