# TESTING — the automated suite, and what each step proves

The 20 steps `./autotest.sh` runs, what each one would catch, and what it
skips. **Run it from the repository root** — `defectcheck` reads source files
and refuses (exit 2) if it cannot find the repository.

Anything a script cannot reach is [MANUAL_TESTS.md](MANUAL_TESTS.md), not here.

> **Where everything lives:** [README.md](README.md) has the index of all ten
> documents. It is the only copy — a nav table repeated in every file drifts,
> and these five had already stopped listing `FIXING.md`, `FIXED_BUGS.md` and
> `MANUAL_TESTS.md`.

Carried from the repo-root `TESTING.md`, which is kept in `history/`.

## 0. One command: `./autotest.sh`

For a full pass at any time (e.g. from a second terminal), run from the repo
root:

```bash
./autotest.sh
```

Every step reports PASS or FAIL. Exit code is 0 only if all of them pass.

| # | Step | Skips when |
| --- | --- | --- |
| 1 | `gofmt` | — |
| 2 | `go vet` | — |
| 3 | `go build` — host, `GOOS=linux`, `GOOS=windows` | — |
| 4 | `go test` — every package | — |
| 5 | `pingcheck` — the gRPC loop end to end | — |
| 6 | `discordcheck` | live half, without `NEXUSCORE_DISCORD_BOT_TOKEN` |
| 7 | `telegramcheck` | live half, without `NEXUSCORE_TELEGRAM_BOT_TOKEN` |
| 8 | `aicheck` | live half, without `NEXUSCORE_AI_TEST_*` |
| 9 | `obsidiancheck` | — |
| 10 | `notepadppcheck` | — |
| 11 | `rulescheck` | — |
| 12 | `schedulercheck` | — |
| 13 | `taskcheck` | — |
| 14 | `clustercheck` | — |
| 15 | `synccheck` | replication, without `NEXUSCORE_SYNC_TEST_DB_A`/`_B` |
| 16 | `workflowcheck` | — |
| 17 | `defectcheck` — the register, executed, + 2 KB-35 assertions | 9 entries declared NOT CHECKED, each with its reason |
| 18 | `smoke-test.sh` — 26 assertions over HTTP | without `curl` or `openssl` |
| 19 | web — `node --test`, then `vite build` | without `npm` |
| 20 | `scenario-test.sh` — 16 checks, the system as a whole | — |

**A green run covers less than it looks like.** Nine register entries are
unreachable offline, three module harnesses skip their live half without
credentials, and replication is not exercised at all. That difference is
exactly [MANUAL_TESTS.md](MANUAL_TESTS.md).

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

`127.0.0.1` is correct **only** because both clusters are native to the host. In
containers it is not: `CREATE SUBSCRIPTION` is resolved by the *other* server,
from inside its own container, where `127.0.0.1` is that container. Use
[MANUAL_TESTS.md §6](MANUAL_TESTS.md) verbatim for the Docker setup —
[KB-44](KNOWN_BUGS.md#kb-44) cost a run to that exact line.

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
. scripts/manual/credentials.sh   # the one place these are typed; it prints what it set
./autotest.sh
```

`credentials.sh` reads `deploy/credentials.env` and exports
`NEXUSCORE_DISCORD_BOT_TOKEN` (and, to also send one real message and confirm
the module stays connected, `NEXUSCORE_DISCORD_TEST_CHANNEL_ID`). Setting them
by hand works too; sourcing the script is how they stay out of your shell
history and out of this file. `MANUAL_TESTS.md` §4.1 is the long version.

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
. scripts/manual/credentials.sh   # the one place these are typed
./autotest.sh
```

The three it exports are `NEXUSCORE_AI_TEST_BASE_URL`, `NEXUSCORE_AI_TEST_MODEL`
and `NEXUSCORE_AI_TEST_API_KEY` — a local Ollama at
`http://localhost:11434/v1` is the cheapest way to satisfy them.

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
both migrated and both `wal_level = logical`. **Set but unreachable is a `SKIP`,
not a `FAIL`** — a variable left pointing at a container MANUAL_TESTS §6 has
already deleted is a stale pointer, and reporting it as a replication defect
cost an hour and a bug number ([KB-60](KNOWN_BUGS.md#kb-60)) the first time. A
database that answers and then misbehaves still fails; the discrimination is a
dial failure (`*net.OpError`), not a substring of the message, because
connection-refused is worded differently on Windows and Linux. It starts **two real Core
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

---

## Where the manual walkthrough went

This file used to carry a second half — a hand-driven admin walkthrough with its
own "Prerequisites / Build / Configuration / Run / Exercise every route". It was
1,100 lines and it had three problems:

- **Its setup half duplicated [SETUP.md](SETUP.md)**, and the two had drifted.
- **Its route-exercising half is what `smoke-test.sh` does**, in 26 assertions
  that run in the suite instead of being followed by hand.
- **One section documented behaviour that no longer exists.** §11.10 said a
  failing module delays the HTTP listener because startup is serial. That was
  true until KB-14; the listener now opens *before* modules start, deliberately.
  A test guide that teaches the old behaviour is worse than no guide.

| What it covered | Where it is now |
| --- | --- |
| Prerequisites, build, configuration, run | [SETUP.md](SETUP.md) §1–§5 |
| Exercising every route, auth, secrets, webhooks | `smoke-test.sh` — step 18 |
| Failure injection (§11) | `core/internal/module/grpcmodule/failure_test.go` + `core/internal/config/modules_test.go`, both in step 4 |
| Invalid input the API must reject (§12) | `smoke-test.sh` — step 18 |
| Known limits (§13) | [KNOWN_BUGS.md](KNOWN_BUGS.md) |
| PostgreSQL, live Discord, the dashboard (§8–§10) | [MANUAL_TESTS.md](MANUAL_TESTS.md) §1, §4, §5 |
| Cluster by hand (§17), `defectcheck` (§17a), `workflowcheck` (§17b) | steps 14, 17 and 16 |
| **Rules, scheduler, tasks, workflows by hand (§14–§16, §18)** | **[MANUAL_TESTS.md](MANUAL_TESTS.md) §8** — the only part nothing else covered |
