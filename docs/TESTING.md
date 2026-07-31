# TESTING — the suite, and how to test by hand

How to verify NexusCore: the one-command automated suite, what each step
proves, and the manual guide for the parts a script cannot reach.

| Document | Holds |
| --- | --- |
| `SETUP.md` | getting it running and connected |
| `KNOWN_BUGS.md` | what is broken, how to reproduce it, and the real fix |
| `OPERATIONS.md` | running it day to day |
| `TESTING.md` | the automated suite and the manual test guide |
| `ROADMAP.md` | what the next plan should act on |
| `REFERENCE.md` | what each merged plan added, in detail |

Carried from the repo-root `TESTING.md`, which is kept as history.

---

Everything you need to build, configure, and exercise the admin routes
(module start/stop, secrets, config), auth, and the gRPC module contract.

## 0. One command: `./autotest.sh`

For a full pass at any time (e.g. from a second terminal), run from the repo
root:

```bash
./autotest.sh
```

It runs, and reports PASS/FAIL for, every automated check: `gofmt`, `go vet`,
`go build` (host + `linux` + `windows` cross-compile), `go test ./...` (unit +
integration), the gRPC end-to-end loop (`pingcheck` — spawns the out-of-process
`ping` module and confirms its event reaches the real bus and store), the
Discord, Telegram, AI, Obsidian and Notepad++ module end-to-end checks
(`discordcheck`, `telegramcheck`, `aicheck`, `obsidiancheck` and
`notepadppcheck` — below), the rule engine end-to-end check (`rulescheck` —
below), the scheduler end-to-end check (`schedulercheck` — below), the task
manager end-to-end check (`taskcheck` — below), the cluster manager end-to-end
check (`clustercheck` — below), the sync manager end-to-end check
(`synccheck` — below), the workflow engine end-to-end check (`workflowcheck` —
below), the defect
suite (`defectcheck`), the HTTP smoke test
below, and the web dashboard's own tests + build. Exit code is 0 only if
everything passed. Needs Go 1.22+; `curl` + `openssl` are only needed for the
HTTP smoke step and `npm` for the dashboard step (both auto-skipped if absent).
Set `NEXUSCORE_DATABASE_URL` to also run the pgstore integration tests — events,
module records, rules, schedules, tasks, workflows and their runs, and the Sync
Manager's publications (otherwise they self-skip). Every migration
`0001_init.sql` through `0007_workflows.sql` must be applied.

**One step does not fully run by default, and it is the one that matters most
for multi-node.** `synccheck` (step 15) proves the replication *decision*
offline and everything else only when `NEXUSCORE_SYNC_TEST_DB_A` and
`NEXUSCORE_SYNC_TEST_DB_B` point at two **separate** PostgreSQL 15+ databases,
both migrated and both running `wal_level = logical`. Without them it prints
`SKIP` and says what went unchecked. Two local clusters on different ports are
enough — they do not have to be two machines:

```bash
export NEXUSCORE_SYNC_TEST_DB_A='postgres://nexuscore@127.0.0.1:5432/nexuscore?sslmode=disable'
export NEXUSCORE_SYNC_TEST_DB_B='postgres://nexuscore@127.0.0.1:5433/nexuscore?sslmode=disable'
./autotest.sh
```

What the Go tests cover: `memstore` events + `module_records`; `grpcmodule`
scope enforcement (topic namespace, `module_id`, secret prefix) and the full
Proxy→module→CoreService loop in-process; the config-driven module list and how
`main.go` turns each entry into an in-process module or a `grpcmodule.Proxy`;
the Discord module's event payload shapes, 429 backoff, Gateway-backed health,
and token scrubbing; the Telegram module's payload shapes and chat-id forms,
per-chat throttle, `retry_after` backoff, poll-backed health and token
scrubbing; the AI module's request/result payload shapes and correlation rule,
its provider configuration and endpoint derivation, the HTTP provider against a
local test server (success, provider errors, timeouts, key redaction), its
bounded request concurrency and its provider-backed health; the Obsidian
module's path validation and containment rules, its atomic temp-file-plus-rename
write (including mode preservation and leaving no litter), its self-write guard,
and its watcher against a **real folder** — creates, edits, deletes, folders
appearing after `Start`, hidden entries ignored, and a burst of writes coalesced
into one change; the same coverage again for the Notepad++ module, whose unit
tests run on any host even though Windows is the target, because at this tier
the module is a plain folder watcher with nothing Windows-specific in it; the
rule engine's topic and payload-field matching (including the three bus
wildcard cases restated, so a change to `eventbus.Matches` that breaks rules is
caught in the rules package too), rule validation, `memstore`'s rule CRUD, and
the engine itself against the real bus and the real store — matching,
persistence of what it publishes, reload both ways, the chain bound, and
`Publish` not blocking on a wedged engine; the scheduler's cron validation
(including that the one parser `Validate` uses is the one the `Scheduler` runs,
so an accepted expression is always a runnable one) and name validation, the
derived topic against the bus's own matcher, `memstore`'s schedule CRUD, and the
`Scheduler` itself against the real bus and the real store — firing, targeted
reload, the poll, a contained panic and a clean `Stop`; the task manager's
status set and validation, the invariant that an error message is cleared on any
non-`failed` status and truncated when long, `memstore`'s task CRUD and its
finished-only eviction, and the `ReportTaskStatus` handler's scoping, its
refusal of the proto3 zero-value status and the completeness of the wire↔Go
status mapping (a missing entry there would be a status reporting as
"unspecified" without any call failing); the cluster manager's closed role set,
its parsing (case and spacing tolerated, synonyms refused), the peer list's
split-and-dedupe, the fact that `Manager.Peers()` hands out a copy, and both new
variables through `config.Load` including their boot errors; and `pgstore`
events, records, **rules, schedules and tasks** against a real database when one
is configured.

### The Discord module check (`discordcheck`)

Step 6 builds `modules/discord` and drives it through `grpcmodule` and a real
`module.Manager`. It is **offline by default** — Discord is never contacted —
and asserts the module's side of the contract: the bot token is read from Core
over `CoreService.GetSecret` under exactly `discord.bot_token`, a missing token
is a clean `Start` failure that Core survives with the module marked `failed`,
no token appears in the error Core receives, and `Stop` leaves no module
process behind.

To also exercise the real Gateway, set a bot token before running:

```bash
export NEXUSCORE_DISCORD_BOT_TOKEN='<bot token>'
# optional: also send one real message and confirm the module stays connected
export NEXUSCORE_DISCORD_TEST_CHANNEL_ID='<channel id>'
./autotest.sh
```

Without those variables the live part self-skips, exactly like the pgstore test
does without `NEXUSCORE_DATABASE_URL`. See `modules/discord/README.md` for the
event payload shapes and how to run the module under Core.

### The Telegram module check (`telegramcheck`)

Step 7 is the same idea for `modules/telegram`, and likewise **offline by
default**. It asserts one thing `discordcheck` does not: it spawns the module
binary on its own, with no Core at all, and confirms `HealthCheck` reports
**unhealthy before `Start`** — the RPC must reflect whether polling is active,
not whether the process is up, or a health poll would be worthless. Then, through
`grpcmodule` and a real `module.Manager`: the bot token is read from Core under
exactly `telegram.bot_token`, a missing token is a clean `Start` failure Core
survives with the module marked `failed`, neither the token nor its secret half
appears in the error Core receives (Telegram puts the token in the request
*path*, so a leaked URL is a leaked credential), and `Stop` leaves no module
process behind.

To also exercise real polling, set a bot token before running:

```bash
export NEXUSCORE_TELEGRAM_BOT_TOKEN='<bot token from @BotFather>'
# optional: also send one real message and confirm the module keeps polling
export NEXUSCORE_TELEGRAM_TEST_CHAT_ID='<chat id, or @channelusername>'
./autotest.sh
```

See `modules/telegram/README.md` for the event payload shapes, the `chat_id`
forms accepted, and how to run the module under Core.

### The AI module check (`aicheck`)

Step 8 is the same idea for `modules/ai`, and covers more ground offline than
either of the others — because the AI module is provider-agnostic, "some other
endpoint" is a supported configuration rather than a workaround. `aicheck`
serves a **fake OpenAI-compatible endpoint on loopback**, points the module at
it with `NEXUSCORE_AI_BASE_URL`, and drives the entire trigger loop through
Core's real event bus:

- `HealthCheck` reports **unhealthy before `Start`**, as for Telegram;
- a missing `NEXUSCORE_AI_BASE_URL` is a clean `Start` failure that names the
  variable — the module has no default base URL on purpose, since a default
  would be the vendor lock-in it exists to avoid;
- a missing `ai.api_key` is likewise a clean `Start` failure Core survives with
  the module marked `failed`;
- a `module.ai.completion_request` published on the bus comes back as a
  `module.ai.completion_result` carrying the completion, correlated by the
  request's `request_id` (and by the event id when it had none), on the bus
  **and** in the store, with `source` assigned by Core;
- the API key reached the provider as a bearer token — proof it was read from
  Core under exactly `ai.api_key`, not from the environment;
- a provider `500` becomes a **failed result event** (`ok:false`), not silence
  and not a dead module, and `HealthCheck` goes unhealthy because the provider
  is not usable;
- an API key the provider echoes back in its own error body is redacted before
  it can reach that event.

To also run one completion against a real provider, set all three:

```bash
export NEXUSCORE_AI_TEST_BASE_URL='https://api.example.com/v1'
export NEXUSCORE_AI_TEST_MODEL='<model name>'
export NEXUSCORE_AI_TEST_API_KEY='<api key>'
./autotest.sh
```

Without them the live part self-skips. See `modules/ai/README.md` for the event
payload shapes and how to run the module under Core.

### The Obsidian module check (`obsidiancheck`)

Step 9 is the same idea for `modules/obsidian`, with one difference worth
knowing: **there is nothing to opt into and nothing self-skips.** This module's
outside dependency is the filesystem, so the harness creates a real vault folder
in the OS temp directory and the entire loop — both directions — runs offline by
construction. Obsidian itself is never needed: a vault *is* a folder of Markdown
files.

- `HealthCheck` reports **unhealthy before `Start`**, as for Telegram and AI;
- a missing `NEXUSCORE_OBSIDIAN_VAULT_PATH`, and one pointing at something that
  is not a folder, are each clean `Start` failures naming what is wrong, which
  Core survives with the module marked `failed`;
- a change made in the vault **by anything else** becomes a
  `module.obsidian.note_changed` event on Core's real bus **and** in the store,
  carrying the vault-relative path, the size and the SHA-256 of the file, with
  `source` assigned by Core;
- so does a change in a folder created *after* `Start` — the watch is
  maintained, not established once, because `fsnotify` watches one directory at
  a time;
- a `module.obsidian.write_request` writes the note, atomically, and leaves no
  temp file behind;
- and publishes **nothing** back for it, while a later external edit of that
  same note *is* published. This is the loop the module must not close:
  announcing its own write would make any rule that answers a `note_changed`
  with a `write_request` run forever;
- a request naming a path outside the vault (`../escape.md`) writes nothing,
  anywhere, and the module keeps serving the requests after it;
- `HealthCheck` goes **unhealthy when the vault folder disappears** underneath
  the running module — the loop is still running and there is nothing left to
  watch;
- `Stop` leaves no module process behind, and no secret was ever read: a vault
  path is configuration, not a credential, and this is the first NexusCore
  module with no credential at all (the harness counts the reads).

See `modules/obsidian/README.md` for the event payload shapes, what is refused
from a `write_request` and why, and how to run the module under Core against a
real vault.

### The Notepad++ module check (`notepadppcheck`)

Step 10 is step 9 again for `modules/notepadpp`, and like it **nothing self-
skips**: the outside dependency is the filesystem, so the harness creates a real
folder in the OS temp directory and drives the entire loop offline.

**Notepad++ is never involved, deliberately.** At this tier the module is a
plain folder watcher pointed at whatever folder is being edited — Notepad++ has
no inbound network control API, and a plugin DLL for live-buffer awareness is a
separate, later task (`modules/notepadpp/README.md`, *Out of scope*). That is
also why this step runs on a Linux host: nothing in the module is
Windows-specific, even though **Windows is the target** and step 3 only claims
the `GOOS=windows` cross-compile for it.

- `HealthCheck` reports **unhealthy before `Start`**;
- a missing `NEXUSCORE_NOTEPADPP_FOLDER_PATH`, and one pointing at something
  that is not a folder, are each clean `Start` failures naming what is wrong,
  which Core survives with the module marked `failed`;
- a change made in the folder **by anything else** — which is what saving from
  Notepad++ looks like from here — becomes a `module.notepadpp.file_changed`
  event on Core's real bus **and** in the store, carrying the folder-relative
  path, the size and the SHA-256 of the file, with `source` assigned by Core;
- so does a change in a folder created *after* `Start`;
- a `module.notepadpp.write_request` writes the file, atomically, and leaves no
  temp file behind;
- and publishes **nothing** back for it, while a later external edit of that
  same file *is* published;
- a request naming a path outside the watched folder (`../escaped.txt`) writes
  nothing, anywhere, and the module keeps serving the requests after it;
- `HealthCheck` goes **unhealthy when the watched folder disappears** underneath
  the running module;
- `Stop` leaves no module process behind, and no secret was ever read — a folder
  path is configuration, not a credential (the harness counts the reads).

See `modules/notepadpp/README.md` for the event payload shapes, what is refused
from a `write_request` and why, what this module cannot see (unsaved edits in an
open Notepad++ tab), and how to run it under Core.

### The rule engine check (`rulescheck`)

Step 11, and the odd one out: there is no module and no process boundary. The
rule engine is Core code, so the harness stands up the real event bus and the
real `memstore` in one process, builds a real `rules.Engine` against them, and
drives it. It takes no `-binary` flag, has nothing to opt into and skips
nothing.

```bash
go run nexuscore/core/cmd/rulescheck
```

- a rule matching only on its **topic pattern** republishes the event on its
  action topic, with the payload carried through **byte-for-byte** — putting an
  existing payload in front of a different consumer is the whole point of the
  action, so rewriting it would break the consumer's contract — and with
  `source` set to `rules`;
- the follow-on event is in the **store** as well as on the bus, so
  `GET /api/v1/events` matches what the SSE stream announced;
- an event on an unrelated topic produces nothing;
- a **payload field condition** narrows one topic to one of three payloads: the
  wrong value and a payload missing the field both produce nothing;
- a **disabled** rule is stored, listed and never fires — disabling is not
  deleting;
- **`Reload()`** picks up a rule created after the engine started, and drops one
  that was deleted;
- the optional **reload interval** does the same with nobody calling `Reload`;
- a **self-feeding rule** — its action topic matches its own pattern, the
  easiest infinite loop to write — stops after `DefaultMaxChainDepth` hops
  instead of running forever;
- **`Publish` never blocks**, even with the engine wedged inside a slow action:
  the harness holds the engine inside an action that never returns and then
  publishes 6096 events, which must complete in milliseconds. This is the
  plan's one hard constraint, and it holds for the same reason it holds for
  every other subscriber — the bus drops for a slow one rather than waiting;
- a **notify** action reaches its callback with the module name and the event;
- and `Close` stops evaluation: nothing acts after it.

**What this does not prove.** There is no rules CRUD API yet, so nothing
demonstrates a rule reaching the store in a *running* Core. With `memstore` the
rule set is always empty at boot; with `pgstore` it is whatever someone wrote
into the `rules` table by hand. `KNOWN_BUGS.md` **KB-1** has the consequence.

### The scheduler check (`schedulercheck`)

Step 12, and the other one with no module and no process boundary. The scheduler
is Core code, so the harness stands up the real event bus and the real
`memstore` in one process, builds a real `scheduler.Scheduler` against them, and
drives it. It takes no `-binary` flag, has nothing to opt into and skips
nothing. Its only outside dependency is the clock, which is also why it is the
slowest harness here per assertion — every timing check waits on a real cron
entry at the one-second floor.

```bash
go run nexuscore/core/cmd/schedulercheck
```

- a stored schedule becomes a **cron entry**, and that entry becomes an event on
  exactly the topic the convention promises — `scheduler.<name>.fired` — with
  `source` set to `scheduler`, a **distinct event id each firing**, and a
  payload naming the schedule, its id, its expression and the firing time;
- the fired event is in the **store** as well as on the bus, byte-for-byte, so
  `GET /api/v1/events` matches what the SSE stream announced. This matters more
  here than anywhere else: a schedule is precisely the event nobody was watching
  for when it happened;
- a **rule** on `scheduler.<name>.fired` turns a firing into
  `module.ai.completion_request` with the schedule's payload carried through.
  This is the composition the plan's Constraints describe — the Scheduler
  publishes and never calls a module; the rule engine is what acts — and it is
  the one thing neither package can demonstrate alone;
- a **disabled** schedule is stored, listed, given no timer and never fires;
- **`Reload()` restarts only the affected timer.** Across a reload that changes
  one schedule, deletes another, adds a third and touches a fourth's
  `updated_at`, the untouched schedule keeps its **exact next firing time**.
  Rebuilding every entry would be correct and would also reset every schedule's
  phase — a daily schedule reloaded at 06:59 would wait another day, and a Core
  reloading on every write would have daily schedules that never fire at all;
- the optional **reload interval** picks up a schedule with nobody calling
  `Reload`;
- a firing whose store write **fails**, and one whose store write **panics**,
  each leave the other schedules running. This is the plan's one hard
  constraint. cron starts each job on its own goroutine, so an unrecovered panic
  would take the process — and every other schedule — with it;
- a schedule **name** that would redraw the topic namespace (a dot, a wildcard,
  an uppercase letter) and an **`@every` below one second** are both refused on
  write. The second is not obvious: the cron library silently rounds a
  sub-second interval up, so `@every 100ms` would parse cleanly and then fire
  ten times slower than it reads;
- and **`Stop`** cancels every timer and the poll goroutine, waits for anything
  mid-fire, and is idempotent: nothing fires after it.

**What this does not prove.** There is no schedules CRUD API, so nothing
demonstrates a schedule reaching the store in a *running* Core — the same gap
`rulescheck` has, for the same reason. With `memstore` the schedule set is
always empty at boot; with `pgstore` it is whatever someone wrote into the
`schedules` table by hand. §15 is the manual procedure.

### The task manager check (`taskcheck`)

Step 13, and the harness that sits between the two shapes above. The task store
is Core code like the rule engine's, but the feature only exists because a
*module* can reach it — so a check that never crossed the wire would prove the
store works and leave the contract untested.

`taskcheck` therefore stands up the real event bus, the real `memstore` and a
real `module.Manager`, registers real `grpcmodule.Proxy` instances **with no
spawn command** (the supported "the module process is managed out of band and
only needs to be dialed" shape), and then calls `CoreService` over a genuine
gRPC connection using the generated client stubs. Everything on Core's side of
that connection is the real thing; only the caller is local. That caller is the
"fake caller" Plan K sanctions building against — no module reports task status
yet, and adding it to one is Part F's work.

It takes no `-binary` flag, has nothing to opt into and skips nothing. Its only
outside dependency is a loopback port.

```bash
go run nexuscore/core/cmd/taskcheck
```

- a module with **no task id** opens a task, and Core assigns the id, the
  **owner** and the timestamps — the module supplies none of them, and there is
  no `module_id` field on the request to supply;
- reporting against that id moves the **same** task rather than opening a second
  one: `pending → running → done` leaves exactly one row in the store the Core
  is actually using, and a later report does not blank the `kind` set at open;
- a **failed** report carries its reason, and **any later status clears it** —
  even when the caller supplies one anyway, because the invariant is Core's. A
  task that reads `running` while still holding the previous attempt's error is
  the record that gets misread at three in the morning;
- a second module reporting against the first module's task is **refused**, and
  refused as **`NotFound` rather than `PermissionDenied`**: confirming that an id
  exists and belongs to someone else is itself a fact about tasks the caller does
  not own. The check also confirms the task did not move;
- an **unset status** is refused rather than defaulted, and nothing is written.
  `TASK_STATUS_UNSPECIFIED` is proto3's zero value, so it is exactly what a
  caller sends by forgetting the field, and defaulting it to `pending` would turn
  that omission into a claim about the job;
- `ListTasks` narrows by **module**, by **status**, by both and by limit, newest
  first;
- and the plan's one hard constraint: a module that **never reports task status**
  starts, publishes into its namespace, saves a record and runs with **no task
  ever created**. Task reporting is opt-in per module, and this is what keeps
  that true rather than merely intended.

**What this does not prove.** No real module reports task status from its own
process — `taskcheck`'s caller is in-process, so what is untested is a module
*choosing* to report, not the contract it would use. And there is no tasks API,
so nothing demonstrates reading a task back from a running Core; with `memstore`
there is no way to see one at all, and with `pgstore` it is a `SELECT`. §16 is
the manual procedure.

### The cluster manager check (`clustercheck`)

Step 14, and the first harness here with nothing on the other side of anything.
Plan L is multi-node membership with the networking deliberately left out, so
there is no second node to stand up, no process to dial — and, the claim worth
checking hardest, nothing that *should* be dialled.

So it is shaped around what one node can still prove. The parsing is driven in
process against the real `config.Load`; the two claims only the wired-up program
can make are driven against **a real Core binary**, which the step builds and
spawns. That is why it takes a `-core` flag, and it is the only harness here
that runs the actual `nexuscore` command.

```bash
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go run nexuscore/core/cmd/clustercheck -core /tmp/nexuscore
```

- an **unset `NEXUSCORE_ROLE`** loads as `client-only` with no peers: the
  single-node deployment needs no configuration to be correct;
- **all three roles load**, with surrounding whitespace and letter case tolerated
  (`" Server "` → `server`), and `aggregate`, `primary`, `client` and
  `server-aggregate` are each refused — a second name for a role is a second
  vocabulary;
- an **unrecognized role stops the Core at boot**, with the variable and the
  three valid values named, exiting non-zero **before the listener opens**. The
  failure that prevents is quiet: a typo that fell back to the default would give
  a server that runs perfectly and keeps nothing;
- **`NEXUSCORE_PEERS` splits like the CORS allowlist** — trimmed, blanks dropped,
  order kept — but a **repeated address is refused**, naming the variable;
- **each peer's role and last-seen are unknown**, not guessed. A statically
  configured peer's id is its address, because identity comes out of a handshake
  and there is none yet;
- the **Manager is read-only**: `Peers()` hands out a copy that cannot be
  mutated back into it, and the type carries no `Set*`/`Add*`/`Remove*` method at
  all — asserted on the method set, because "changing role requires a restart" is
  a decision that should fail the build rather than fade;
- the **running Core logs its role and its peers before it serves**, so a machine
  that came up as the wrong kind of node is visible immediately rather than when
  somebody goes looking for missing data;
- and the part's hard constraint: a **fully started Core with two peers
  configured connects to neither**. One of the two is a listener the harness owns
  and watches; the other is unreachable, so a Core that tried would either be
  seen or hang. No networking in this part means none.

**What this does not prove.** Anything involving a second node — which is
`synccheck`'s job, below. What is tested here is that the configuration is
parsed, held and reported correctly. §17 is the manual procedure for the two
configurations worth eyeballing.

**Note that the no-dial check survived Plan M and was not inverted.** The
Sync Manager made replication real, and Core still dials no peer: the
replication connection is made by the local PostgreSQL server, and Core's only
outbound call happens when sync is switched on, which this harness never does.
So the negative is still a true statement about a Core with the default
configuration, and `synccheck`'s `sync-off` check asserts the same thing from
the database's side.

### The sync manager check (`synccheck`)

Step 15, and the first check in this suite that cannot fully prove its subject
on its own. Plan M said so in advance: replication needs a second node the way
`pgstore` needed a real PostgreSQL. So the harness is in two halves.

**The offline half** needs only the Core binary and always runs:

```bash
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go run nexuscore/core/cmd/synccheck -core /tmp/nexuscore
```

- the **decision** the whole part exists to make: a `server+aggregate` node
  keeps a row for a module it does not run and a `server` node does not, so the
  third role has behaviour rather than a second spelling — and **no publication
  so much as mentions `local-only`**, because none should be able to select one;
- three Cores that must **refuse to boot**, each naming what is wrong and none
  of them opening its listener: a `client-only` node asked to sync, a `memstore`
  node asked to sync, and a node whose `NEXUSCORE_PEERS` entry is the
  `host:port` form that older documentation used.

**The two-node half** runs when `NEXUSCORE_SYNC_TEST_DB_A` and
`NEXUSCORE_SYNC_TEST_DB_B` are set to two separate PostgreSQL 15+ databases,
both migrated and both `wal_level = logical`. It starts **two real Core
processes**, one against each — node A running `discord,obsidian`, node B
running `discord,telegram`, so they share one module and each has one the other
does not — lets them build their own publications and subscriptions, and then
writes on A and watches B:

- the **shared module's** `module-match` row arrives;
- the **publisher-only module's** `module-match` row does not, which is the
  filter working rather than everything replicating;
- a **`global`** row arrives whatever B runs;
- **neither `local-only` row arrives**, on the shared module or the other one;
- **restarting B reports the subscription `unchanged`** — one re-created on
  every boot would, being forward-only, silently lose whatever happened in the
  gap;
- **restarting B as `server+aggregate` starts delivering the module it does not
  run**, and still no `local-only` row;
- an **unreachable peer** (given deliberately, with a password in it) is
  reported by subscription name, does not stop the reachable peer, and **its
  password appears nowhere in the log**;
- and with **`NEXUSCORE_SYNC_ENABLED` unset**, the same node with the same role
  and the same peer creates no subscription at all.

**What this does not prove.** Two nodes on two *machines* rather than two
clusters on one host; three or more nodes; a peer on a different PostgreSQL
major version; and behaviour under sustained write load. Nothing about the
event half either — events have no `sync_scope`, so nothing replicates them.

## Plan A admin surface (manual)

## 1. Prerequisites

- **Go 1.22+**. The repo is a Go *workspace* (`go.work` uses both `./core`
  and `./core/internal/store/pgstore`), so build from the repo root.
- **curl** (any recent version) for the manual tests below.
- Nothing else for the default in-memory setup.

## 2. Build

From the repo root:

```bash
# Linux / macOS
go build -o nexuscore ./core/cmd/nexuscore

# Windows (PowerShell)
go build -o nexuscore.exe ./core/cmd/nexuscore
```

Cross-compile checks (optional):

```bash
GOOS=linux   GOARCH=amd64 go build ./core/...
GOOS=windows GOARCH=amd64 go build ./core/...
```

## 3. Configuration (environment variables)

| Variable                  | Required | Default   | Purpose |
|---------------------------|----------|-----------|---------|
| `NEXUSCORE_WEBHOOK_SECRET`| **yes**  | —         | HMAC secret for `/api/v1/webhooks/*`. Core refuses to start without it. |
| `NEXUSCORE_ADMIN_TOKEN`   | **yes**  | —         | Bearer token for every admin route. Core refuses to start without it. |
| `NEXUSCORE_LISTEN_ADDR`   | no       | `:8080`   | HTTP listen address. |
| `NEXUSCORE_CORS_ORIGINS`  | no       | `*`       | Comma-separated allowlist, or `*`. |
| `NEXUSCORE_DATABASE_URL`  | no       | (unset)   | If set → PostgreSQL (`database: postgres`); else in-memory (`database: memory`). |
| `NEXUSCORE_SECRETS_KEY`   | see §4   | —         | Base64 of 32 bytes; enables the file secrets backend on machines with no OS keyring. |

### Generating the token and the secrets key

```bash
# Admin bearer token (any strong secret string works)
openssl rand -hex 32

# Secrets encryption key — must decode to exactly 32 bytes
openssl rand -base64 32
```

Windows PowerShell, no openssl:

```powershell
# 32 random bytes as base64 (used for both, though the token can be any string)
$b = New-Object byte[] 32
[Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
[Convert]::ToBase64String($b)
```

## 4. Which secrets backend you get

`GET /api/v1/config` reports it as `secrets_backend`. Selection is automatic:

- **`keyring`** — a desktop machine with an OS credential store (Windows
  Credential Manager, macOS Keychain, or Linux with GNOME Keyring / Secret
  Service running). Nothing to configure; this is the default. Key *names*
  are tracked in a small side-index file next to the config dir so
  `GET /api/v1/secrets` can list them (the OS keyring has no enumeration
  API); the values live only in the keyring.
- **`file`** — a headless Linux server with no keyring. Set
  `NEXUSCORE_SECRETS_KEY` and the Core stores secrets in an AES-256-GCM
  encrypted file (`<config-dir>/nexuscore/secrets.enc`). This is the
  easiest way to test the secrets routes on a machine without a keyring.
- **`unavailable`** — no keyring *and* no key. The Core still runs and the
  module/config routes work, but the `/api/v1/secrets` routes return 500.

## 5. Run

Linux / macOS:

```bash
export NEXUSCORE_WEBHOOK_SECRET=dev-secret
export NEXUSCORE_ADMIN_TOKEN=$(openssl rand -hex 32)
export NEXUSCORE_LISTEN_ADDR=:8080
# On a headless box (no keyring), also:
export NEXUSCORE_SECRETS_KEY=$(openssl rand -base64 32)
./nexuscore
```

Windows PowerShell:

```powershell
$env:NEXUSCORE_WEBHOOK_SECRET = "dev-secret"
$env:NEXUSCORE_ADMIN_TOKEN    = "paste-a-strong-token-here"
$env:NEXUSCORE_LISTEN_ADDR    = ":8080"
.\nexuscore.exe
```

On Windows the OS keyring is present, so you'll get `secrets_backend: keyring`
and don't need `NEXUSCORE_SECRETS_KEY`.

Note your token so you can send it below. Keep the process running in one
terminal and run the tests from another.

## 6. Exercise every route

Set a couple of shell variables first:

```bash
ADDR=localhost:8080
TOKEN=<the NEXUSCORE_ADMIN_TOKEN you used>
AUTH="Authorization: Bearer $TOKEN"
```

### Auth checks

```bash
# No token -> 401 {"error":"unauthorized"}
curl -i $ADDR/api/v1/config

# Wrong token -> 401
curl -i -H "Authorization: Bearer nope" $ADDR/api/v1/config

# /healthz is exempt -> 200 even with no token
curl -i $ADDR/healthz
```

### Config

```bash
curl -H "$AUTH" $ADDR/api/v1/config
# -> {"cors_origins":"*","database":"memory","listen_addr":":8080","secrets_backend":"file"}
```

### Secrets (names only ever come back — never a value)

```bash
# Empty list -> []
curl -H "$AUTH" $ADDR/api/v1/secrets

# Store two -> 204 each
curl -i -X PUT -H "$AUTH" -d '{"value":"my-discord-token"}'  $ADDR/api/v1/secrets/discord.bot_token
curl -i -X PUT -H "$AUTH" -d '{"value":"my-telegram-token"}' $ADDR/api/v1/secrets/telegram.bot_token

# List -> ["discord.bot_token","telegram.bot_token"]  (names only)
curl -H "$AUTH" $ADDR/api/v1/secrets

# Bad body -> 400 ; empty value -> 400
curl -i -X PUT -H "$AUTH" -d 'not-json'      $ADDR/api/v1/secrets/x
curl -i -X PUT -H "$AUTH" -d '{"value":""}'  $ADDR/api/v1/secrets/x

# Delete existing -> 204 ; delete missing -> 204 (idempotent)
curl -i -X DELETE -H "$AUTH" $ADDR/api/v1/secrets/telegram.bot_token
curl -i -X DELETE -H "$AUTH" $ADDR/api/v1/secrets/does-not-exist
```

### Modules

```bash
# echo is NOT registered by default any more (KB-5) — start Core with
# NEXUSCORE_MODULES=echo for these.
curl -X POST -H "$AUTH" $ADDR/api/v1/modules/echo/stop
# -> {"name":"echo","status":"stopped"}

curl -X POST -H "$AUTH" $ADDR/api/v1/modules/echo/start
# -> {"name":"echo","status":"running"}

# Starting it again is refused, and the running module is untouched (KB-4).
curl -i -X POST -H "$AUTH" $ADDR/api/v1/modules/echo/start
# -> 409 {"error":"module: already running: \"echo\" is already running; stop it first"}

# Unknown module -> 500 {"error":"module: \"nope\" is not registered"}
curl -i -X POST -H "$AUTH" $ADDR/api/v1/modules/nope/start

# Confirm state
curl -H "$AUTH" $ADDR/api/v1/modules
# -> [{"name":"echo","status":"running"}]
```

> **The reported status is not proof the module works.** `running` records that
> `Start` returned nil, and for `echo` restarted through this route it does so
> while doing nothing at all — the module is handed the HTTP request's context
> and is cancelled when the response is written. Verify a restart by observing
> behaviour (send a webhook and look for the echoed event), not by reading the
> status. `AUDIT.md` A-1 and A-2 have the reproduction; section 12.4 below has
> the short version.

### Webhook route

The webhook route is behind the admin bearer token like every other route —
`auth.Middleware` exempts only `OPTIONS` and `GET /healthz` — *and* it checks
the HMAC signature. Both are required; a valid signature alone gets a 401 from
the middleware before the handler ever runs.

The signature is the **bare hex digest** of the raw body. There is no
`sha256=` prefix; sending one fails verification.

```bash
BODY='{}'
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$NEXUSCORE_WEBHOOK_SECRET" | cut -d' ' -f2)
curl -X POST $ADDR/api/v1/webhooks/github \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H "X-NexusCore-Signature: $SIG" -d "$BODY"
# -> 202 {"id":"...","topic":"webhook.github"}
```

## 7. Confirm values never leak (file backend)

With the `file` backend, look at the on-disk file — you'll see the key
*name* but only AES-GCM ciphertext for the value:

```bash
cat "${XDG_CONFIG_HOME:-$HOME/.config}/nexuscore/secrets.enc"
# {"values":{"discord.bot_token":"<base64 nonce+ciphertext, not plaintext>"}}
```

`GET /api/v1/secrets` reads names only and never touches these values.

## 8. Testing the PostgreSQL path (optional)

```bash
# Bring up Postgres and apply the schema, then point the Core at it.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0001_init.sql
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0002_module_records.sql
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0003_rules.sql
export NEXUSCORE_DATABASE_URL=postgres://user:pass@localhost:5432/nexuscore?sslmode=disable
./nexuscore   # GET /api/v1/config now reports "database":"postgres"
```

With all three applied, `go test` also runs the pgstore rules round trip, and
the `rules` table is where a rule can actually be put in front of a running
Core today — see §14.

`deploy/docker-compose.dev.yml` has a ready Postgres for local use.

---

# Manual verification guide

Everything below is what `./autotest.sh` **cannot** check for you: it needs a
real network, a real browser, a real bot token, or a deliberately broken
system. Each section is a numbered procedure with the expected result stated,
so a failure is unambiguous.

Run them in order the first time. After that, section 9 is the one to repeat
whenever the Discord module or its credentials change, and section 12 is the
one to repeat after any change to an API handler.

## 9. Discord module: live network verification

`./autotest.sh` step 6 proves the *contract* offline. This proves the module
actually talks to Discord. It needs a bot token and outbound internet.

### 9.1 Prepare the Discord application (once)

1. At <https://discord.com/developers/applications>, create an application and
   add a **Bot**.
2. On the Bot page, enable the **Message Content Intent** under *Privileged
   Gateway Intents*. **Without this, `content` arrives empty on every message**
   and everything below will look like it works while publishing blank events.
3. Copy the bot token. Treat it as a password — the module is written so that
   it never appears in a log or an error, and you should hold up your end too.
4. Invite the bot to a test server with the `bot` scope and, at minimum, the
   *Send Messages* and *Read Message History* permissions.
5. Note the channel id of a test channel (Discord → User Settings → Advanced →
   Developer Mode, then right-click the channel → Copy Channel ID).

### 9.2 Check outbound connectivity first

If this fails, nothing below will work, and the module's error will be a
network error rather than anything to do with your token:

```bash
curl -sS -o /dev/null -w '%{http_code}\n' https://discord.com/api/v10/gateway
# -> 200
```

A proxy-only or egress-filtered host needs `HTTPS_PROXY` set in the
environment Core spawns the module in; DiscordGo honours it.

### 9.3 Store the token in Core, not in the environment

Start Core (section 5), then:

```bash
curl -X PUT $ADDR/api/v1/secrets/discord.bot_token \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"value":"<bot token>"}'
# -> 204

curl -s $ADDR/api/v1/secrets -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
# -> ["discord.bot_token"]   (names only — never the value)
```

**Expected:** the key appears in the list. If you are on the OS-keyring
backend and stored the token out of band, it will *not* appear here — that is
a known keyring limitation, not a failure (see `web/README.md`).

### 9.4 Run Core with the module

```bash
go build -o bin/discord ./modules/discord

export NEXUSCORE_MODULES=echo,discord
export NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord
./nexuscore
```

**Expected:** the log shows `module registered module=discord
out_of_process=true`, then no error. Confirm:

```bash
curl -s $ADDR/api/v1/modules -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
# -> [{"name":"echo","status":"running"},{"name":"discord","status":"running"}]
```

If `discord` is `"failed"`, the `error` field says why. The three you are
likely to see:

| `error` contains | Cause |
| --- | --- |
| `secret "discord.bot_token" is not set` | 9.3 was skipped, or Core is on a different secrets backend than the one you wrote to |
| `open gateway … 401` | the token is wrong or was regenerated |
| `open gateway … dial tcp` / `no such host` | 9.2 fails — network, DNS or proxy |

### 9.5 Inbound: a Discord message becomes an event

Post a message in the test channel from your own (non-bot) account, then:

```bash
curl -s $ADDR/api/v1/events -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  | python3 -m json.tool | head -20
```

**Expected:** an event with `"topic": "module.discord.message_received"` and
`"source": "discord"`. `payload` is base64 (Go marshals `[]byte` that way);
decode it and check every field is populated:

```bash
curl -s $ADDR/api/v1/events -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  | python3 -c 'import sys,json,base64
for e in json.load(sys.stdin):
    if e["topic"]=="module.discord.message_received":
        print(json.loads(base64.b64decode(e["payload"]))); break'
# -> {"message_id": "...", "channel_id": "...", "guild_id": "...",
#     "author_id": "...", "author_username": "...", "author_bot": false,
#     "content": "your message", "timestamp": "2026-..."}
```

**Check `content` is not empty.** An empty `content` with everything else
populated means the Message Content Intent (9.1 step 2) is off.

Then send a **direct message** to the bot and repeat: `guild_id` must be
absent, and the rest populated.

### 9.6 Outbound: an event becomes a Discord message

The module consumes `module.discord.send_request` off Core's bus. Anything
that reaches the bus can drive it; the webhook route is the simplest way to
get an arbitrary event onto it from the shell. Easier still, use the harness:

```bash
export NEXUSCORE_DISCORD_BOT_TOKEN='<bot token>'
export NEXUSCORE_DISCORD_TEST_CHANNEL_ID='<channel id>'
go run ./core/cmd/discordcheck -discord bin/discord
```

**Expected:** `live: Gateway open, HealthCheck healthy`, then
`live send: published module.discord.send_request …`, then `PASS`. **Look at
the channel** — the message must actually be there. The harness confirms the
module accepted and processed the request and stayed connected; only your eyes
confirm Discord accepted it.

Then check the loop does not feed itself: the message the bot just posted must
**not** produce a `module.discord.message_received` event. A module that
echoes its own output turns any reply rule into an infinite loop.

### 9.7 Reply threading

Publish a send request carrying `reply_to_message_id` set to the id of a real
message in the same channel.

**Expected:** the message appears in Discord rendered as a reply to that
message, not as a plain message.

### 9.8 Clean shutdown

With the module running, send Core `SIGINT` (Ctrl-C).

**Expected:** Core exits within a second or two, the log shows no panic, and
the spawned `discord` process is gone:

```bash
pgrep -f bin/discord   # -> no output
```

A leftover process means `Stop` did not return, which is the failure the
module's `runState` exists to prevent.

## 10. Web dashboard verification

`./autotest.sh` step 17 runs the dashboard's unit tests and production build.
It cannot open a browser. This does.

### 10.1 Install and build from clean

```bash
cd web
rm -rf node_modules            # see the note at the end of this section
npm install
npm test                       # -> 14 passing
npm run build                  # -> dist/ written, no errors
```

### 10.2 Against the bundled mock Core (no Go needed)

Two terminals:

```bash
npm run mock    # zero-dependency stand-in on :8080, token: dev-token
npm run dev     # http://localhost:5173
```

Open <http://localhost:5173> and work through:

1. **Token gate** — the app asks for a token before showing anything. Enter a
   wrong one: an error appears and you stay on the gate. Enter `dev-token`:
   the dashboard renders.
2. **No console errors** — open DevTools before logging in and keep it open.
   Any red is a failure.
3. **Status bar** — shows the backend, the secrets backend, and the listen
   address from `GET /api/v1/config`.
4. **Module rail** — lists modules with their statuses. Click stop on one: the
   status changes and stays changed after a reload.
5. **Event stream** — the live badge goes green and events append on their own
   over SSE, without a reload.
6. **Secrets panel** — add a key, see it in the list, delete it, see it gone.
   The value is never displayed anywhere, at any point.
7. **Reload the page** — you are returned to the token gate. The token is held
   in memory only, never in `localStorage`.

### 10.3 Against a real Core

Stop the mock, start the real Core (section 5), and repeat 10.2 with the real
admin token. Everything must behave identically. Then:

8. **Cross-origin** — serve the production build from a *different* origin
   than the Core (e.g. `npx serve web/dist -l 4173`) and log in. This is the
   path that needs the widened CORS: preflights for `Authorization` and for
   `PUT`/`DELETE` on secrets must succeed. In dev the Vite proxy makes
   everything same-origin and skips preflight entirely, so this step is the
   only one that actually exercises it.
9. **Discord module visible** — with section 9 running, the module rail shows
   `discord` and its status, and Discord messages appear in the event stream
   as they arrive.

> **If `npm run build` fails with `Cannot find module @rollup/rollup-<os>`:**
> `node_modules` was installed on a different operating system than the one
> you are building on — a shared checkout between Windows and WSL/Linux does
> this. `rm -rf node_modules && npm install` fixes it. It is not a code fault,
> and it is why 10.1 starts by deleting `node_modules`.

## 11. Failure injection: what must survive

The rule this system is built on is that **one broken module must not take
Core down**. These procedures break things on purpose and state what must
still be true. Each has an automated counterpart in
`core/internal/module/grpcmodule/failure_test.go`; run these when you change
startup, shutdown or the module seam.

For each: Core must still be serving (`curl $ADDR/healthz` → `200`), the log
must contain no `panic`, and the broken module must be reported `"failed"`
with a usable `error` on `GET /api/v1/modules`.

| # | Break it like this | Expected |
| --- | --- | --- |
| 11.1 | `NEXUSCORE_MODULE_DISCORD_COMMAND=/no/such/binary` | `failed`, error names the spawn failure. Core serves. |
| 11.2 | Module binary that exits immediately (`=/bin/true`) | `failed`, `connection refused` after the dial timeout. Core serves. |
| 11.3 | `NEXUSCORE_MODULE_DISCORD_ADDR=127.0.0.1:1`, no command | `failed`, `DeadlineExceeded` after ~15s. Core serves. |
| 11.4 | Start with no `discord.bot_token` stored | `failed`, error names the missing secret. Core serves. |
| 11.5 | Kill the spawned module process while Core runs (`pkill -f bin/discord`) | Core serves. See the note below. |
| 11.6 | Revoke the bot token in the Discord portal while running | Sends fail and are logged; Core serves. See the note below. |
| 11.7 | `NEXUSCORE_MODULES=echo,echo` | Core **refuses to start** with a config error naming the duplicate. This one is meant to be fatal. |
| 11.8 | `NEXUSCORE_MODULES=nosuch` with no command or address | Core refuses to start, error names the setting to add. Fatal by design. |
| 11.9 | `NEXUSCORE_MODULES=echo` plus `NEXUSCORE_MODULE_ECHO_COMMAND=/bin/true` | Core refuses to start: `echo` is built in and takes no command. Fatal by design. |

Recover from 11.1–11.4 without restarting Core:

```bash
# fix the cause (store the token, correct the path), then:
curl -X POST $ADDR/api/v1/modules/discord/start \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
```

**Expected:** `200` and the module goes to `running`. A still-broken cause
returns `500` with the same error — which is the right diagnosis loop.

> **Known gaps these procedures will expose.** 11.5 and 11.6 do *not*
> currently self-heal, and 11.5's status stays `running`: nothing supervises a
> module after a successful start, and a dropped `SubscribeEvents` stream is
> not re-established. Both are recorded in `AUDIT.md` (D-1, D-2) with the
> reasoning. Restart the module through the admin API to recover.

### 11.10 Startup is serial — a failing module delays the HTTP listener

Modules start one at a time, before the HTTP server binds. A module that fails
by timing out (11.3) therefore holds up `GET /healthz` for its full dial
timeout — 15 seconds each, additively.

**Verify:** configure two unreachable modules and time how long `/healthz`
takes to answer. Roughly 30s is expected behaviour today, not a hang. Keep it
in mind before pointing a container liveness probe at a Core with several
out-of-process modules.

## 12. Invalid input: what the API must reject

Run these against a live Core. The point is that **every one of them returns a
status code, and none of them takes the process down** — check the log for
`panic` afterwards.

```bash
A="Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
J='Content-Type: application/json'
```

### 12.1 Auth

| Request | Expected |
| --- | --- |
| No `Authorization` header | `401` |
| Wrong token | `401` |
| `Authorization: Bearer` with an empty token | `401` |
| `Authorization: Basic …` | `401` |
| Lower-case `bearer` scheme | `401` — the scheme is compared exactly |
| `GET /healthz` with no token | `200` — the one exempt route |
| `OPTIONS` on any route with no token | `204` — preflight is exempt so browsers work |

### 12.2 Secrets

```bash
curl -X PUT $ADDR/api/v1/secrets/a.b -H "$A" -H "$J" -d '{"value":null}'    # 400
curl -X PUT $ADDR/api/v1/secrets/a.b -H "$A" -H "$J" -d '{"value":123}'     # 400
curl -X PUT $ADDR/api/v1/secrets/a.b -H "$A" -H "$J" -d '[1,2,3]'           # 400
curl -X PUT $ADDR/api/v1/secrets/a.b -H "$A" -H "$J" -d '{"value":'         # 400
curl -X PUT $ADDR/api/v1/secrets/a.b -H "$A" -H "$J" \
  --data-binary @<(python3 -c 'import json;print(json.dumps({"value":"x"*10_000_000}))')   # 400
curl -X PUT "$ADDR/api/v1/secrets/../../etc/passwd" -H "$A" -H "$J" -d '{"value":"v"}'     # 404
curl -X DELETE $ADDR/api/v1/secrets/never.existed -H "$A"                   # 204 (idempotent)
```

**Expected:** the codes in the comments. Note that the oversized body reports
`invalid JSON body` rather than "too large" — the size cap truncates the body
and the decoder then fails on it. Confusing, not dangerous (`AUDIT.md`, A-3).

Two things the API deliberately does **not** police, so do not report them as
failures: a key may be any non-empty path segment (`ключ.секрет`, a 2 KB name,
or `a%2Fb` are all accepted — the `<module_id>.<credential>` convention is a
convention, and Core enforces scoping only on the gRPC side), and duplicate
JSON object keys take the last value, per the Go decoder.

### 12.3 Webhooks

```bash
BODY='{"n":1}'
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$NEXUSCORE_WEBHOOK_SECRET" | cut -d' ' -f2)

curl -X POST $ADDR/api/v1/webhooks/github -H "$A" -H "X-NexusCore-Signature: $SIG" -d "$BODY"   # 202
curl -X POST $ADDR/api/v1/webhooks/github -H "$A" -H "X-NexusCore-Signature: bad"  -d "$BODY"   # 401
curl -X POST $ADDR/api/v1/webhooks/github -H "$A"                                  -d "$BODY"   # 401
curl -X POST $ADDR/api/v1/webhooks/github -H "$A" -H "X-NexusCore-Signature: $SIG" -d '{"n":2}' # 401 (body changed)
curl -X POST $ADDR/api/v1/webhooks/github      -H "X-NexusCore-Signature: $SIG" -d "$BODY"      # 401 (no admin token)
```

**Signature spoofing check.** Post to
`/api/v1/webhooks/module.discord.message_received` with a valid signature. It
succeeds — `202` — but look at the topic it produced:

```
"topic": "webhook.module.discord.message_received"
```

**Expected: the `webhook.` prefix is still there.** That prefix is what stops
a webhook from forging a module's event; a subscriber listening on
`module.discord.*` never sees it. If a change ever lets a webhook produce a
bare `module.*` topic, that is a security regression.

### 12.4 Module control

```bash
curl -X POST $ADDR/api/v1/modules/nope/start -H "$A"   # 500, "is not registered"
curl -X POST $ADDR/api/v1/modules/a/b/start  -H "$A"   # 404 (not a valid route)
curl -X POST $ADDR/api/v1/modules/echo/stop  -H "$A"   # 200
curl -X POST $ADDR/api/v1/modules/echo/stop  -H "$A"   # 200 again — idempotent
```

**Do not re-start an already-running module.** `POST …/start` on a module that
is already running calls its `Start` a second time, which for `echo` orphans
the first goroutine permanently. See `AUDIT.md` (C-1, C-2) — this is a real
defect, documented rather than fixed, and it is easy to trip over here.

### 12.5 Event list parameters

**Run this against a Core with more than 100 events in its store**, or it
proves nothing — see below.

```bash
# Make sure there is history to truncate: 150 webhook events.
for i in $(seq 1 150); do
  BODY='{"n":'"$i"'}'
  SIG="$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$NEXUSCORE_WEBHOOK_SECRET" -hex | sed 's/.* //')"
  curl -s -o /dev/null -X POST "$ADDR/api/v1/webhooks/limittest" -H "$A" \
    -H "X-NexusCore-Signature: sha256=$SIG" -H 'Content-Type: application/json' -d "$BODY"
done

for q in 'limit=-1' 'limit=0' 'limit=abc' 'limit=99999999999999999999' 'limit=5&limit=9' 'limit=10000'; do
  printf '%-32s ' "$q"
  curl -s "$ADDR/api/v1/events?$q" -H "$A" | python3 -c 'import sys,json;print(len(json.load(sys.stdin)))'
done
```

**Expected:** every one returns `200`. The first four return **100**, not the
full list — anything that is not a positive integer is silently replaced by the
default of 100. `limit=5&limit=9` returns **5** (Go's `Query().Get` takes the
first value). Only `limit=10000` returns everything.

**This section used to claim the opposite** — that a non-positive integer meant
"no limit" — and the reason the error survived so long is worth keeping, because
it is a trap in the *procedure*, not just in the prose: run without the seeding
loop above, on a fresh Core holding fewer than 100 events, and `limit=0` returns
every event there is. The wrong claim and the right behaviour are
indistinguishable until the store passes 100. **KB-31**, which also records why
the HTTP layer's 100 disagrees with `store.Store`'s documented `limit <= 0`
meaning "no limit".

## 13. Known limits worth knowing before you debug

These are documented behaviours, not bugs. Each has cost someone an hour.

- **The event bus drops, it does not block.** Each subscriber has a 64-event
  buffer; a subscriber that falls behind loses events silently, and only for
  itself. Publishing 200 events to an idle subscriber delivers 64 and drops
  136 — measured, not estimated. A burst of more than 64
  `module.discord.send_request` events faster than the module drains them will
  lose some.
- **`memstore` is not persistence.** Without `NEXUSCORE_DATABASE_URL`
  everything is in memory and a restart is a clean slate. `GET
  /api/v1/config` reports which one is live.
- **`pgstore.Open` does not run migrations.** Apply all three —
  `0001_init.sql`, `0002_module_records.sql` and `0003_rules.sql` — yourself.
- **The rule engine is off unless `NEXUSCORE_RULES_ENABLED` is set,** and with
  it off no rule is loaded or evaluated whatever the `rules` table holds. With
  it on and `memstore` active, the rule set is empty at every boot, because
  `memstore` loses rules with everything else.
- **Event payloads are base64 over HTTP**, because `Payload` is Go `[]byte`.
  Decode before reading.
- **The secrets list shows only keys written through the API.** With the OS
  keyring backend, a credential placed in the keyring out of band will not
  appear.
- **Config errors are prefixed twice** — `config: config: …`. Cosmetic;
  `main.go` wraps an error the `config` package already labelled.

## 14. Rule engine: driving it by hand (optional, needs Postgres)

`rulescheck` proves the engine against the real bus and store. This proves the
*deployment* — that a rule written to the database is loaded by a running Core
and fires on a real webhook. It needs Postgres, because with `memstore` there
is no way to get a rule in front of a running Core at all.

There is **no rules API yet** (`KNOWN_BUGS.md` **KB-1**), so the rule goes in
with SQL. That is the point of doing this by hand once.

```bash
# 1. Schema, including the rules table.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0003_rules.sql

# 2. One rule: any signed webhook from "github" whose payload says
#    action=opened becomes a Notepad++ write request.
psql "$NEXUSCORE_DATABASE_URL" -c "
INSERT INTO rules (name, topic, match_field, match_value, action_kind, action_topic, enabled)
VALUES ('github opened -> notepadpp', 'webhook.github', 'action', 'opened',
        'publish', 'module.notepadpp.write_request', true);"

# 3. Start Core with the engine on. It logs the rule count at startup.
export NEXUSCORE_RULES_ENABLED=true
./nexuscore
#   level=INFO msg="rules: engine started" rules=1 max_chain_depth=3 …

# 4. Send a signed webhook whose payload matches (see §6, Webhook route, for
#    the signature). A payload with "action":"opened" and the path/content the
#    Notepad++ module expects should write the file; "action":"closed" should
#    write nothing.
```

**Expected:** the matching webhook produces **two** events in
`GET /api/v1/events` — the `webhook.github` one, and a
`module.notepadpp.write_request` with `"source":"rules"` and the *same* payload
— and the file appears in the watched folder. The non-matching one produces
only the first.

**After changing a rule in the database**, either restart Core or set
`NEXUSCORE_RULES_RELOAD_INTERVAL=30s` before starting it. There is nothing to
call `Reload()` until a rules API exists.

**Do not point a rule at `module.ai.completion_request` and leave it running.**
Nothing caps spend yet — `KNOWN_BUGS.md` **KB-2**.

## 15. Scheduler: driving it by hand (optional, needs Postgres)

`schedulercheck` proves the Scheduler against the real bus and store. This
proves the *deployment* — that a schedule written to the database is loaded by a
running Core and fires on the clock. It needs Postgres, because with `memstore`
there is no way to get a schedule in front of a running Core at all.

There is **no schedules API yet**, so the schedule goes in with SQL. That is the
point of doing this by hand once.

```bash
# 1. Schema, including the schedules table.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0004_schedules.sql

# 2. One schedule. Use a short interval for the test — a real one would be
#    "0 7 * * *". The name is the topic, so it must be lowercase letters,
#    digits and hyphens.
psql "$NEXUSCORE_DATABASE_URL" -c "
INSERT INTO schedules (name, cron_expr, enabled)
VALUES ('heartbeat', '@every 1m', true);"

# 3. Start Core with the scheduler on. It logs the schedule count, the zone it
#    resolved, and one line per schedule started.
export NEXUSCORE_SCHEDULER_ENABLED=true
./nexuscore
#   level=INFO msg="scheduler: schedule started" schedule=… name=heartbeat cron="@every 1m" topic=scheduler.heartbeat.fired
#   level=INFO msg="scheduler: started" schedules=1 location=Europe/Prague reload_interval=0s
```

**Expected:** within a minute, `GET /api/v1/events` contains a
`scheduler.heartbeat.fired` event with `"source":"scheduler"` and a payload
naming the schedule, its id, its expression and the firing time — and the same
event arrives live on `GET /api/v1/events/stream`.

```bash
curl -s -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  'http://localhost:8080/api/v1/events?limit=5' | jq '.[] | select(.source=="scheduler")'
```

**To make it do something**, add a rule — this is the composition the two plans
exist for, and the Scheduler on its own is deliberately inert:

```bash
psql "$NEXUSCORE_DATABASE_URL" -c "
INSERT INTO rules (name, topic, action_kind, action_topic, enabled)
VALUES ('heartbeat -> notepadpp', 'scheduler.heartbeat.fired',
        'publish', 'module.notepadpp.write_request', true);"
export NEXUSCORE_RULES_ENABLED=true
```

Each firing should now produce **two** events: the `scheduler.heartbeat.fired`
one, and a `module.notepadpp.write_request` with `"source":"rules"` and the
*same* payload.

**Checking the timezone.** `0 7 * * *` means seven o'clock in
`NEXUSCORE_SCHEDULER_TIMEZONE`, defaulting to the host's local zone. Set it to
something obviously different (`NEXUSCORE_SCHEDULER_TIMEZONE=UTC`) and confirm
the startup log's `location=` says so. An unknown zone is refused at boot with
the variable named, not silently ignored.

**After changing a schedule in the database**, either restart Core or set
`NEXUSCORE_SCHEDULER_RELOAD_INTERVAL=30s` before starting it. There is nothing
to call `Reload()` until a schedules API exists.

**Two things worth knowing before you rely on this.** A Core that is down when a
schedule was due simply misses that firing — there is no catch-up and no record
that it was missed. And a schedule pointed (via a rule) at
`module.ai.completion_request` is unattended recurring spend: the rule engine's
limits apply, but `NEXUSCORE_RULES_MAX_ACTIONS_TOTAL` is a process-lifetime
ceiling, so a long-running Core with a daily schedule will reach it eventually
and stop firing with only a log line to say so. `docs/ROADMAP.md` part 4.

## 16. Task manager: reading tasks by hand (optional, needs Postgres)

`taskcheck` proves the RPC and the store against a real gRPC connection. This
proves the *deployment* — that a task a module reports is readable afterwards.
It needs Postgres, because there is **no tasks API** and with `memstore` there
is no way to see a task at all.

There is a second reason this section is short: **no module reports task status
yet**. `modules/ai` is the obvious first caller and building it is Part F's
work, so until then the only way to create a task against a running Core is a
client of your own speaking `CoreService`. What you can verify today is the
schema and the read path.

```bash
# 1. The tasks table. Note that unlike 0004, a Core started without this
#    migration boots and serves normally — nothing loads tasks at startup.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0005_tasks.sql

# 2. There is no environment variable to set. Task reporting is on for every
#    module that chooses to use it, and invisible to every module that does not.
./nexuscore

# 3. Read the table. This is the query a GET /api/v1/tasks would answer.
psql "$NEXUSCORE_DATABASE_URL" -c "
SELECT id, module_id, kind, status, error, updated_at
  FROM tasks ORDER BY updated_at DESC LIMIT 20;"

# What is still running, per module — the question the feature exists for.
psql "$NEXUSCORE_DATABASE_URL" -c "
SELECT module_id, status, count(*)
  FROM tasks GROUP BY module_id, status ORDER BY module_id;"
```

**To confirm the missing-table behaviour is what it claims**, start a Core
against a database *without* `0005_tasks.sql` applied. It should boot, serve and
pass `/healthz` exactly as before; only a module that calls `ReportTaskStatus`
sees an error, and only that module. This is the difference from
`NEXUSCORE_SCHEDULER_ENABLED`, which fails the whole boot against a database
missing `0004_schedules.sql`.

**Three things worth knowing before you rely on this.** Nothing reaps a task, so
a module that dies mid-job leaves its task `running` for ever and nothing marks
it stale. A task changing status publishes **nothing** on the bus, so no rule can
react to a failed job. And with `memstore` the finished-task cap
(`DefaultMaxTasks`, 10,000) evicts terminal tasks only — a Core with 10,000
simultaneously unfinished jobs grows instead of forgetting live work, which is
deliberate and is also the honest symptom of a module that stopped reporting
completion. `docs/ROADMAP.md` part 5.


## 17. Cluster membership: checking it by hand (no database needed)

Plan L adds two variables and one log line. There is nothing to write into a
store and nothing to call, so the whole manual procedure is starting a Core and
reading what it says about itself.

**The default — a single node, nothing configured:**

```bash
NEXUSCORE_WEBHOOK_SECRET=dev NEXUSCORE_ADMIN_TOKEN=dev ./nexuscore
# msg="nexuscore: cluster membership" role=client-only peers=0 peer_addrs=""
```

That is the normal single-machine case, not a degraded one.

**A server that knows about two others:**

```bash
NEXUSCORE_ROLE=server+aggregate \
NEXUSCORE_PEERS=10.0.0.2:8080,10.0.0.3:8080 \
NEXUSCORE_WEBHOOK_SECRET=dev NEXUSCORE_ADMIN_TOKEN=dev ./nexuscore
# msg="nexuscore: cluster membership" role=server+aggregate peers=2 \
#   peer_addrs=10.0.0.2:8080,10.0.0.3:8080
```

Both addresses can be complete fiction and the Core will not notice: **nothing
dials a peer**. If you want to see that rather than take it on trust, point one
peer at a port you are watching (`nc -l 9999` on another terminal, then
`NEXUSCORE_PEERS=127.0.0.1:9999`) and confirm nothing ever connects — which is
what `clustercheck` does automatically, with the connection counted rather than
watched.

**The two failures worth provoking:**

```bash
NEXUSCORE_ROLE=primary … ./nexuscore
# nexuscore: fatal … config: NEXUSCORE_ROLE: cluster: unknown role "primary"
#   (want one of client-only, server, server+aggregate)   → exit 1, no listener

NEXUSCORE_PEERS=10.0.0.2:8080,10.0.0.2:8080 … ./nexuscore
# nexuscore: fatal … config: NEXUSCORE_PEERS: cluster: peer "10.0.0.2:8080"
#   is listed more than once                              → exit 1
```

Neither falls back to a default, deliberately: a typo that quietly demoted a
server to a client would produce a Core that works perfectly and keeps nothing.

**Two things not to look for.** `GET /api/v1/config` does **not** report the
role yet — the boot log is the only place to read it from a running process —
and no behaviour anywhere depends on the value, so a `client-only` Core serves
exactly what a `server` does. Both are noted in `docs/ROADMAP.md` part 6.

## 17a. The defect register, executed (`defectcheck`)

Step 17 runs `core/cmd/defectcheck`, which provokes each `KNOWN_BUGS.md` entry
on purpose. Most checks drive real Core infrastructure. Four do not, and they
are the interesting ones:

- **KB-29** reads `autotest.sh` and asserts it gives each run its own output
  file. The old fixed `/tmp/autotest.out` failed a *green* tree and printed
  another run's output as the reason; a grep is the right assertion because the
  shared path is unsafe whether or not this machine happens to trip over it.
- **KB-30** reads `docs/OPERATIONS.md` against `core/internal/api/server.go` and
  fails if the document denies that the rules API exists — which it did, for
  three plans after Plan I built it. It also asserts `pgstore.Open` still issues
  no query, which is why a missing migration is not a boot failure.
- **KB-31** seeds 150 events and asserts `?limit=0` still answers 100.
- **KB-33 and KB-34** are the two Plan N left open, and both are *open* checks —
  they assert the defect still happens. KB-33 runs both engines on one bus with
  the rule engine limited to one action a minute, and requires all twenty
  workflow steps to reach the paid module's topic with the rule budget reporting
  zero. KB-34 runs a two-step workflow with nothing subscribed to either request
  topic and requires the run to come back `done`. If either starts failing,
  something was fixed and `KNOWN_BUGS.md` now overstates what is broken.

The prose ones are the pattern worth copying. **Nothing else in this repo tests
prose**, which is precisely why `KNOWN_BUGS.md` stayed accurate (it is executed)
while `OPERATIONS.md` drifted (it is not). A falsifiable claim in a document is
worth a check here.

```bash
go run nexuscore/core/cmd/defectcheck
```

To confirm a check is real rather than decorative, reintroduce the defect and
watch it fail — for KB-30, putting the sentence "There is no rules API" back
into `OPERATIONS.md` is enough.

---

## 17b. Workflow engine end-to-end (`workflowcheck`)

Step 16 runs `core/cmd/workflowcheck`. Like `rulescheck` and `schedulercheck`
there is no module and no process boundary — the engine is Core code — but
unlike them a step is a **conversation**, so this harness plays the module half
itself: it subscribes to a module's request topic on the real bus and answers on
the result topic using the correlation convention `modules/ai/payload.go`
implements (`event_id` echoes the request event's id). That is the only way to
prove the thing the plan is about, which is that a step waits for the *right*
answer and the next step depends on it.

```bash
go run nexuscore/core/cmd/workflowcheck
```

Ten checks, none of which skip and none of which need anything installed:

| Check | Asserts |
| --- | --- |
| `fire-forget` | both steps go out on `module.<id>.<action>_request` and the payload is carried through byte-for-byte |
| `confirmed` | a step waits for its correlated result; `ok:false` stops the chain, `ok:true` continues it |
| `correlation` | a result answering a *different* request does not end the wait |
| `timeout` | a module nothing is listening for is a failed step within its timeout, not a hang |
| `branching` | `on_failure` and `always` run, `on_success` is skipped, and the run still reads failed |
| `in-progress` | the run record says "step 2 of 3" *while* it is on step 2 |
| `restart` | a run left in flight is abandoned as failed with the step it reached preserved |
| `non-blocking` | 5000 publishes complete in milliseconds with a run wedged inside a ten-minute step |
| `clean-stop` | `Close` cancels the stuck run instead of waiting out its timeout, and leaves no row marked running |
| `self-trigger` | a `module.*` workflow does not re-trigger on the request it published |

The `non-blocking` and `clean-stop` pair is the plan's second constraint, and it
is worth reading the timings it prints rather than just its PASS: a wedged run
that cost 3 ms of publish latency is a different claim from one that cost 300.

---

## 18. Workflows: driving one by hand (optional, needs Postgres)

`workflowcheck` (step 16) proves the engine offline against the real bus. This
is the same thing against a real Core, over HTTP, with no SQL — which is the
difference Plan N shipped an API for.

```bash
# 1. Schema, including the workflows and workflow_runs tables.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0007_workflows.sql

# 2. Start Core with the engine on. It logs how many workflows loaded and how
#    many runs it closed out from a previous process.
export NEXUSCORE_WORKFLOWS_ENABLED=true
./nexuscore
#   level=INFO msg="workflows: engine started" workflows=0 abandoned_runs=0 \
#     reload_interval=0s max_concurrent_runs=16

# 3. Create one. Two fire-and-forget steps and a failure branch, so it runs
#    with no modules at all — which is the point of check 6 below.
A="Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
curl -sS -X POST localhost:8080/api/v1/workflows -H "$A" \
  -H 'Content-Type: application/json' -d '{
    "name":"push -> note",
    "trigger":"webhook.github",
    "steps":[
      {"name":"tell the channel","module_id":"discord","action":"send"},
      {"name":"write the note","module_id":"obsidian","action":"write"}
    ]}'
# -> 201 with the stored workflow: note that every step came back with
#    "condition":"on_success" and "timeout":30000000000 filled in.

# 4. Trigger it. The webhook route needs both the HMAC and the admin token.
BODY='{"action":"opened","number":42}'
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$NEXUSCORE_WEBHOOK_SECRET" -hex | awk '{print $2}')
curl -sS -X POST localhost:8080/api/v1/webhooks/github -H "$A" \
  -H "X-NexusCore-Signature: $SIG" -H 'Content-Type: application/json' -d "$BODY"

# 5. Read what happened.
curl -sS "localhost:8080/api/v1/workflows/runs" -H "$A"
# -> [{"id":"…","workflow_id":"…","trigger_event_id":"…","status":"done",
#      "step":2,"step_count":2,…}]

curl -sS localhost:8080/api/v1/workflows/stats -H "$A"
# -> {"started":1,"completed":1,"failed":0,"refused":0,"in_flight":0,
#     "max_concurrent_runs":16}

# 6. The events the steps published are in the ordinary event history, with
#    "source":"workflows".
curl -sS 'localhost:8080/api/v1/events?limit=10' -H "$A" \
  | grep -o '"topic":"[^"]*"'
# -> "module.obsidian.write_request", "module.discord.send_request",
#    "webhook.github"
```

**What to notice, and what not to be reassured by.**

- **That run says `done` with no modules running at all.** Both steps are
  fire-and-forget, so "succeeded" means the request reached the bus. This is
  `KNOWN_BUGS.md` **KB-34**, and it is the single most important thing to
  understand before trusting a run record.
- To see a *real* answer, add a step against the AI module with a result topic,
  and stop the module to watch it fail:

```bash
curl -sS -X PUT "localhost:8080/api/v1/workflows/$ID" -H "$A" \
  -H 'Content-Type: application/json' -d '{
    "name":"ask, then file",
    "trigger":"webhook.github",
    "steps":[
      {"module_id":"ai","action":"completion",
       "result_topic":"module.ai.completion_result",
       "result_field":"ok","result_failure_value":"false",
       "timeout":5000000000},
      {"module_id":"obsidian","action":"write"},
      {"module_id":"discord","action":"send","condition":"on_failure"}
    ]}'

# Trigger it with the AI module stopped. Five seconds later:
curl -sS 'localhost:8080/api/v1/workflows/runs?status=failed' -H "$A"
# -> "step":3, "error":"step 1 (module.ai.completion_request): no result on
#     module.ai.completion_result within 5s — the module may be stopped,
#     unresponsive, or may not publish a result at all"
```

  Step 3 ran (the `on_failure` branch), step 2 did not, and the run still reads
  `failed` — compensation happening does not mean the failure did not.

**The restart behaviour, which is the thing plan N step 5 is about.** Start a
workflow whose first step waits, then kill Core mid-run with `-9` so it cannot
close the run itself:

```sql
-- While the run is in flight, in another terminal:
SELECT id, status, step, step_count FROM workflow_runs ORDER BY updated_at DESC LIMIT 1;
--  … | running | 1 | 3
```

```bash
kill -9 $(pgrep nexuscore)
./nexuscore
#   level=WARN msg="workflows: runs were still in flight when this Core last
#     stopped; they were abandoned, not resumed" runs=1
```

```sql
SELECT status, step, step_count, error FROM workflow_runs ORDER BY updated_at DESC LIMIT 1;
--  failed | 1 | 3 | core restarted while this run was in flight; it was
--                    abandoned rather than resumed, because a step whose result
--                    never arrived may or may not have already happened
```

The step it reached is preserved, which is the only thing that makes the row
worth reading afterwards. A **clean** shutdown (SIGTERM) produces the same
`failed` status with a different reason — "the Core is shutting down" — because
the engine cancels its own runs rather than holding shutdown open for a step's
whole timeout.

**Things that should be refused, and what they say:**

```bash
# An action that already ends in _request, which is the easiest mistake here.
curl -sS -X POST localhost:8080/api/v1/workflows -H "$A" \
  -H 'Content-Type: application/json' \
  -d '{"trigger":"webhook.*","steps":[{"module_id":"discord","action":"send_request"}]}'
# -> 400 … action "send_request" already ends in "_request", which would produce
#    the topic module.discord.send_request_request — the action is the verb
#    alone ("send", not "send_request")

# A condition on the first step, which nothing would ever consult.
#   -> 400 … step 1 has condition "on_failure", but the first step has no
#      previous step to have succeeded or failed

# A result topic that is a pattern, which would let one step eat another's
# results.
#   -> 400 … result_topic "module.ai.*" must be a literal topic, not a pattern

# With the engine off, every route says how to switch it on rather than 404ing:
#   -> 503 {"error":"the workflow engine is not enabled: start Core with
#      NEXUSCORE_WORKFLOWS_ENABLED=true (and, with NEXUSCORE_DATABASE_URL set,
#      apply deploy/migrations/0007_workflows.sql)"}
```

**Not covered by this procedure, or by `workflowcheck`:** a workflow step
reaching a real module *process*. Every automated check plays the module half
in-process, so the topic convention is implemented twice and never
cross-checked. Doing step 6 above with a real Discord module running, and
watching the message arrive, is the manual version of that gap.
