# ORDER_OF_WORK — what to do, in what order, and who has to be present

There are **two tracks** in this repository and they are not the same work:

- **Track A — make NexusCore run.** Accounts, build, credentials, database, the
  eight manual procedures, the open defect register. This is the platform.
- **Track B — make it do the scenario.** Notepad++ → Obsidian → Discord /
  Telegram, driven by directives written in a note.
  [SCENARIO_SPEC.md](SCENARIO_SPEC.md) is the contract;
  [SCENARIO_AUDIT.md](SCENARIO_AUDIT.md) is why it is shaped that way.

Track A phases 0–3 are prerequisites for **both**. After that the two diverge,
and the old advice — "fix every open defect before adding anything" — is wrong
for track B: the scenario's critical path barely intersects the register.

Every step below exists in detail somewhere else. This file is only the
**sequence**, the **division of labour**, and — for track B — what each block is
for and how you know it is done.

| Phase / Block | What | Who | State |
| --- | --- | --- | --- |
| [0](#phase-0--what-no-amount-of-go-code-can-provide) | Accounts, servers, installed apps, a Windows box | **You, once.** Cannot be automated | — |
| [1](#phase-1--compile-and-run-nothing-external-needed) | Build, suite, a working Core | Anyone, offline | works today |
| [2](#phase-2--setup-preparation-needs-phase-0) | Tokens, secrets, database, migrations | You, following SETUP.md | — |
| [3](#phase-3--manual-verification-only-a-human-can-do-these) | The eight procedures a script cannot reach | **You.** Needs 0 + 2 | — |
| [B1](#block-b1--content-on-the-bus--done) | Content transport between folder modules | Anyone | **done** |
| [B2](#block-b2--the-scenario-engine--done) | The note becomes behaviour | Anyone | **done** |
| [B3](#block-b3--scenarios-survive-a-restart--done) | A restarted Core still knows its notes | Anyone | **done** |
| [B4](#block-b4--the-injection-surface-http--web--api-done) | Scenarios over HTTP; the panel deferred, deliberately | Anyone | **API done**, panel deferred |
| [B5](#block-b5--the-capture-written-back-into-the-note--done) | The `{ … }` the plan draws | Anyone | **done** |
| [B6](#block-b6--run-it-for-real) | Live bots, real folders, one machine | **You.** Needs 0 + 2 | **next** |
| [B8](#block-b8--one-bot-many-conversations-separate-memory) | Per-conversation capture memory | **You.** Needs B6 | after B6 |
| [B7](#block-b7--the-second-node) | PC + server split | **You.** Needs B6 | last |
| [A4](#track-a-phase-4--the-defect-register) | 30 live entries (KB-9 closed; KB-8 and KB-20 part-closed; KB-53 new) | Anyone | parallel |
| [A5](#track-a-phase-5--roadmap-design-work) | 80 design items | After A4 | parallel |

---

# Track A — the platform

## Phase 0 — what no amount of Go code can provide

**None of this is a programming task.** No phase after it can start without the
pieces it needs.

| You need | To get it | Blocks | Costs |
| --- | --- | --- | --- |
| **Discord bot token + a throwaway server** | Discord Developer Portal → New Application → Bot → Reset Token. Invite to a server you own with Send Messages. Channel id needs Developer Mode on. | live Discord, MANUAL_TESTS §4, **B6** | free |
| **Telegram bot token + chat id** | `@BotFather` → `/newbot`. For group messages also `/setprivacy` → Disable, or make it an admin. Chat id from `getUpdates` after messaging it. | live Telegram, §4, **B6** | free |
| **An OpenAI-compatible endpoint + key** | Any provider, **or a local llama.cpp / Ollama** — same API, no account, no bill. | live AI, §4 | **money, unless local** |
| **PostgreSQL 15+** | `deploy/docker-compose.dev.yml`, or a native install | rules, schedules, workflows, tasks **and every scenario capture** surviving restart; §1, §6, §7, §8; **B3, B6** | free |
| **Docker + compose** | Docker Desktop or engine | §2 only | free |
| **A second PostgreSQL database** | Two containers on different ports | §6 replication, **B7** | free |
| **A Windows host (not WSL)** | A real Windows 10+ machine or VM | §3 — the job-object half of KB-7; **B6** | free |
| **A browser** | Any | §5 dashboard, **B4** | free |
| **Obsidian / Notepad++ installed** | The real editors, pointed at a real folder | the two folder modules against their actual editor; **B6** | free |

**Set a spending cap at the AI provider before phase 3.** KB-28 is open: token
usage is discarded, so no cap inside NexusCore is denominated in money.

**Use throwaway bots and a throwaway server.** Phase 3 and B6 send real messages.

## Phase 1 — compile and run, nothing external needed

Everything here works on a fresh clone with no accounts, no database and no
network. If any of it fails, stop — the problem is not your configuration.

```bash
cd "$(git rev-parse --show-toplevel)"   # always; defectcheck refuses elsewhere
./autotest.sh                           # 20 steps, ending in scenario-test.sh
```

What that proves, and what it does not, is [TESTING.md](TESTING.md).

```bash
mkdir -p bin
go build -o bin/nexuscore ./core/cmd/nexuscore
go build -o bin/telegram  ./modules/telegram      # …and the rest, one -o each

NEXUSCORE_ADMIN_TOKEN=dev NEXUSCORE_WEBHOOK_SECRET=dev NEXUSCORE_MODULES=none ./bin/nexuscore
```

Two variables are required and Core refuses to start without them. The store is
in-memory, so **nothing survives a restart** — that is the phase-1 bargain.

At the end of phase 1 you have a Core that boots, an HTTP API, modules that
start and publish, events in a store, a dashboard, and — new — a scenario engine
that will compile a note the moment one is read. No credentials involved.

## Phase 2 — setup preparation, needs phase 0

Follow [SETUP.md](SETUP.md) §1–§12 in order. The order matters twice:

1. **Secrets backend before any module** (§4). A module that needs a credential
   fails to start without one, and the error looks like a module bug.
2. **Store each token under `<module id>.`** — `telegram.bot_token`, or
   `tg-alerts.bot_token` if you named the instance that. Never in the
   environment.

Running **two bots from one module template** is [SETUP.md §13](SETUP.md). Only
Telegram, Discord and AI are multi-instance today, and starting Core twice is
not how you do it.

**PostgreSQL is not optional once you are on track B.** Rules, schedules,
workflows and every scenario capture live in it; `memstore` starts empty every
boot, so a `memstore` Core answers `give` with nothing after each restart.

## Phase 3 — manual verification, only a human can do these

[MANUAL_TESTS.md](MANUAL_TESTS.md) has nine procedures, and its §0 states the
terminal each one runs in and what to kill between them. **This order**, because
of dependencies:

```
2 → 1 → 7 → 6 → 8      then    3 → 4 → 5      then 9
```

- **§2 Docker** first, because it is the easiest way to satisfy §1. Destructive:
  needs `ALLOW_DESTROY=1`.
- **§1 PostgreSQL** is the prerequisite for §6, §7 and §8.
- **§7 restart recovery** — read check 4 carefully. An interrupted workflow run
  must come back `failed`; `running` is a row that will never change again.
- **§6 two-node replication** needs two databases on `wal_level = logical`.
- **§3 Windows** is the only thing that ever verifies KB-7's job-object half, and
  it is what moved that entry to FIXED. Re-run it after any change to
  `reap_windows.go`; nothing automated can.
- **§4 live APIs** spends money on the AI half.
- **§5 dashboard** — the sixth item matters most: kill the mock and confirm the
  UI says *disconnected* rather than freezing quietly.
- **§8** drives rules, schedules, tasks and workflows by hand — rules and
  workflows over HTTP, schedules and tasks with SQL because those two have no
  API.
- **§9 is B6**, and runs last: it needs §1 and §4 to have passed.

Three of the eight take `ALLOW_DESTROY`, `NEXUSCORE_DATABASE_URL` or live tokens
and **refuse with exit 2** if they are missing. A refusal is not a failure.

Record what you ran and on which host. "Windows 11, 2026-08-05" ages honestly;
"verified" does not.

---

# Track B — the scenario

Each block says **what**, **why it is in this position**, **how**, and **done
when**. They are ordered by what unblocks what, not by size.

## Block B1 — content on the bus — DONE

**What.** `read_request` / `read_result` on `modules/notepadpp` and
`modules/obsidian`, plus a refusal in both `write_request` parsers when the
payload carries no `content` field at all.

**Why first.** `file_changed` carries `{path, op, size, hash}` and
`write_request` needs `{path, content}`, so the obvious wiring of step one of
the scenario used to write an **empty note** — no error, no log. Nothing
downstream could work and nothing said so. SCENARIO_AUDIT §2.1.

**How it avoided the trap.** `read_result` names its fields the way
`write_request` reads them, so the copy hop is **two pass-through rules with no
payload building**:

```
module.notepadpp.file_changed (op == created)  →  module.notepadpp.read_request
module.notepadpp.read_result                   →  module.obsidian.write_request
```

Events, not RPCs: no proto change, no regenerated stubs, no migration.

**Done when** — and it is: `scenario-test.sh` step 9 writes a file into one
folder and asserts the bytes arrive in the other. It was watched failing first.

## Block B2 — the scenario engine — DONE

**What.** `core/internal/scenario`: the five directives, compiled from a note,
matched against inbound messages, answered on the module the message came from,
with captures written to `module_records` and `give` reading them back. Wired in
`main.go` behind `NEXUSCORE_SCENARIO_ENABLED` (default off).

**Why here.** It is the only component in the system that builds a payload. The
bus routes, the rule engine republishes unchanged, workflows sequence unchanged,
the scheduler carries nothing — so "reply `bar`" was inexpressible. Making the
rule engine capable of it would have turned every rule into a program; a fourth
component with a **fixed five-directive grammar** does not.

**How the awkward parts resolved.**

| Crude plan | What it became | Why |
| --- | --- | --- |
| a table per `store"…"` | a `module_records` row, `record_type = scenario.<dataset>` | user-controlled DDL from a text file; and an ad-hoc table is in no publication, so it would never replicate to the second node |
| `give` reads "tables users created" | reader hard-wired to `module_id = "scenario"` and the `scenario.` prefix | secrets, tasks, events and other modules' records become **unnameable** rather than denied — there is no string to escape |
| bots need per-module reply fields | reply = **the inbound payload with `content`/`text` replaced** | Discord routes on `channel_id`, Telegram on `chat_id`, both already in the message being answered. Core learns neither name |

**Done when** — and it is: `scenario-test.sh` step 10 saves a note in the
watched folder and asserts a bot answers `bar`, addressed back where the message
came from, plus a `require`/`store` capture accepted. Eleven unit checks, three
verified by reintroducing the bug: the int64 chat-id trap, the bot-message
guard, and `give` reaching another module's records.

**Known limits, stated rather than discovered:** one directive per line; `give`
resolves inside `output` only; first matching reply wins; the reply is a new
message, not a threaded reply.

## Block B3 — scenarios survive a restart — DONE

**What.** After a restart the engine knows no scenarios until each note is saved
again. Nothing re-reads the folder at boot.

**Why now.** It is the difference between a demo and something you leave
running. Everything else in track B is additive; this is a hole in what already
ships, and every block after it inherits the hole.

**How — two candidates, pick when you get there.**

1. **The module announces what is already there.** A folder module publishes
   `file_changed` (or a new `list_result`) for existing files at Start, and the
   B1 rules do the rest. Nothing new in Core; needs one flag so a restart does
   not replay a thousand files as if they were new.
2. **The engine persists what it compiled.** A scenario becomes a
   `module_records` row under `scenario.compiled`, reloaded at boot. Reuses the
   store that is already there; the risk is a stored scenario drifting from the
   note that produced it.

(1) keeps the note as the single source of truth, which is the design's whole
premise. Prefer it unless something makes it impossible.

**Done when** a Core restarted with `NEXUSCORE_SCENARIO_ENABLED=1` answers a
message from a note saved *before* the restart, with nobody touching the file.
Add it as `scenario-test.sh` step 11 — the harness already starts and stops
Cores, so this is a restart and one assertion.

## Block B4 — the injection surface: HTTP + web — API DONE

**What.** `GET/POST/DELETE /api/v1/scenarios`, and a panel in the dashboard that
lists what is loaded, from where, and what each one does.

**Why after B3.** The folder is already a working injection path; this is the
*second* door. Doing it earlier means building an admin surface for something
that forgets everything on restart.

**How.** `core/internal/api/rules.go` is the shape to copy — same
503-with-instructions pattern when the engine is off, same `Server` and `Config`
fields. `Engine.Load` and `Engine.Scenarios` already exist for exactly this. The
web panel joins five components that have no rules or workflows panel either; if
you are building one, consider whether the same plan closes all three.

**Done when** a scenario posted as JSON behaves identically to one saved as a
note, and the panel shows both. **The API half is done** — `scenario-test.sh`
step 13: a scenario posted as JSON compiles, says which door it came in by, is
listed beside a note-compiled one, answers a message, and DELETE says how many
it removed.

**The panel is deferred on purpose, not unreached.** `npm run build` cannot pass
from a Linux sandbox against this tree (see the observations at the end of this
file), and `npm test` is plain `node --test` with no DOM, so nothing here can
render a panel or assert that it rendered. Writing UI that cannot be run is the
confident-wrong-fix case. It is also the wrong unit of work: rules, workflows
and scenarios each have a full API and no panel, and one plan covering all three
is a smaller job than three panels. Whoever picks it up should do it on Windows,
where step 19 goes green and the mock server in `web/mock/` can drive it.

## Block B5 — the capture written back into the note — DONE

**What.** After `require "tag"` / `store "quotes"` fires, the note gains a line:

```
require "tag"
store "quotes"
  { they tagged as pawns }
```

**Why it was deferred, and why it no longer is.** The data is already in the
database — this is the *display*. And it is the one part of the plan that writes
into a folder the system is watching, which is KB-9's loop: shipping it before
that loop was understood is how you get a file that grows without bound. KB-9 is
now fixed, so the loop is understood and one watcher per folder is enforced.
**This is the next block.**

**How it was done, and where the plan was wrong.** The plan said "the engine has
the note's content (from `read_result`), so the append is a `write_request` back
to the source module". Half right. The engine sees the content at
`onReadResult` and does **not** keep it — and it should not: a copy held in Core
goes stale the moment somebody types in the editor sitting open on that file, and
replaying it would erase their edit. It would also put whole documents into
`GET /api/v1/scenarios`.

So `write_request` gained `"append": true`, and the module that owns the folder
does the read-modify-write one instant before it writes. The engine sends only
the line it wants added. `folderkit.ContentFor` is that read-modify-write, in one
place because both folder modules need it and because its result is what feeds
the self-write guard.

**The `writeGuard` claim, checked rather than trusted.** It holds, and the
worry in the original plan pointed at the wrong thing. The guard is not a
5-second window — it is a *content fingerprint* plus a window, so a change whose
bytes are not what we wrote is never suppressed however soon it arrives. The
subtlety that does exist: the guard holds one entry per path, so a second append
overwrites the first entry. It still works, because `IsOwnWrite` fingerprints
the file *as it is when the event is handled*, which after two appends is what
the second `Record` wrote. Both events are recognised. `folderkit` asserts this
directly.

What the plan feared — a file growing without bound — turns out not to be
reachable from here at all, and it is worth knowing why: **a capture fires on an
inbound message, never on a file change.** Even a guard that missed entirely
would cause one extra recompile per capture, not a loop. The guard is what stops
the recompile; nothing was ever going to stop after it because nothing was
recursing. The appended line is prose to the parser — it starts with `{`, which
no directive can — so a recompile changes nothing either.

**The one thing that did need guarding is injection.** The captured text is a
message a stranger typed into a chat channel. A newline in it would append a
*second* line, and `output "…"` on that line would compile next time: a chat
message adding directives to somebody else's scenario. `captureLine` collapses
every run of whitespace to a single space, so the text always sits behind the
leading `{` and there is nothing to escape.

**Done when** a capture appears in the note *and* the file stops growing: save
once, capture twice, assert exactly two `{ … }` lines and no further
`file_changed`. **It is** — `scenario-test.sh` step 15, five assertions, plus
four unit checks in `core/internal/scenario` and two in `folderkit`. Verified by
mutation: removing the append, keeping the newlines, dropping the write-back, and
fingerprinting the guard on the request instead of on what is written. That last
one is caught **only** by step 15 — every unit test passes with it present, which
is the argument for the end-to-end check existing.

## Block B6 — run it for real

**What.** One Core on Windows, PostgreSQL, real Notepad++ and Obsidian folders,
a real Discord bot and a real Telegram bot, and the note from SCENARIO_SPEC §3.

**Why here.** Everything before this is verified against `memstore` and a
simulated message. Every remaining unknown is in the half a script cannot reach.

**Check before you run.** Three of the four traps below are silent when you meet
them live — the module starts, the bot connects, nothing arrives. All three are
answerable in advance, and the answers cost seconds:

```bash
. scripts/manual/credentials.sh
./scripts/manual/b6_preflight.sh        # changes nothing; refuses with exit 2
```

It checks the migrations (KB-16), Discord's Message Content intent, Telegram's
privacy mode, and the two folders being distinct and writable (KB-9), then
prints the exact command below with your values in it.
[MANUAL_TESTS.md §9](MANUAL_TESTS.md) has the detail, including the fact that
the script is **unverified against real services** — its logic was exercised
against stubbed responses only.

**How.** Phase 2 for the credentials, then:

```
NEXUSCORE_DATABASE_URL=…              # captures must outlive a restart
NEXUSCORE_RULES_ENABLED=1             # the two B1 transfer rules
NEXUSCORE_SCENARIO_ENABLED=1
NEXUSCORE_MODULES=notepadpp,obsidian,discord,telegram
```

Apply `deploy/migrations/*.sql` first — `pgstore.Open` does not run them (KB-16).

**Watch for, in this order:** the folder modules against the real editors (a save
in Notepad++ is a delete-and-rewrite on some settings — `mergeOp` handles it, but
only synthetically so far); the Discord Gateway needing the message content
intent; Telegram privacy mode swallowing group messages unless disabled; and the
reply rate against each platform's limits.

And expect the note to gain lines: B5 appends every capture back into it, so a
note with `require`/`store` in it grows by one `{ … }` line per matched message.
That is the feature. If the note is *deleted* while Core runs the scenario keeps
matching (KB-53) and the appends are refused with a log line — the file is not
recreated.

**Done when** you type `foo` in a Discord channel and the bot says `bar`,
because of a note you saved in Notepad++.

**This block cannot be finished from a Claude session and has not been.**
Everything it needs — a Windows host, two bot tokens, a database, the real
editors — is phase 0, which is yours. What has been done for it is the
preflight above and the runbook it prints.

## Block B8 — one bot, many conversations, separate memory

**What is already true, and was not obvious.** Nothing configures a channel or
a chat at runtime. `NEXUSCORE_DISCORD_TEST_CHANNEL_ID` and
`NEXUSCORE_TELEGRAM_TEST_CHAT_ID` are read by `discordcheck` and
`telegramcheck` and by nothing else — grep the two modules and there is no
runtime equivalent. The engine answers by taking the **inbound payload and
replacing its content**, so the routing field the platform cares about is
already in the message being answered.

That means **one bot already serves any number of users, channels and groups,
with no configuration and nothing to rewire.** Add the bot to a second server
and it answers there too. There is no initial chat to fetch.

**What is missing is memory, and only memory.** A capture files a
`capturedRecord{key, value, source, author, at}` under
`record_type = scenario.<dataset>`, and `give` reads the dataset. Neither
carries a conversation. So two channels share one `quotes`, and a `give` in one
channel can read what somebody said in another. That is a disclosure across
conversations, and it is currently **an unstated property rather than a
decision** — SCENARIO_SPEC §2.2 now states it.

**Why it is not a one-line fix, and what the collision is.** Keying memory by
conversation means identifying the conversation, and Core is deliberately
forbidden from knowing that Discord routes on `channel_id` and Telegram on
`chat_id` — that ignorance is the reason the reply mechanism is shaped the way
it is (SCENARIO_AUDIT §3.5). Teaching the engine those two field names to get
per-chat memory would undo the one decision that keeps it platform-agnostic.

**The third option: the module supplies the key.** Each chat module already
knows its own routing field. Have `message_received` carry an additional
`conversation_id` — a string, opaque to Core, whose *meaning* is the module's
and whose *name* is shared. Core learns one agreed key and still never learns
which platform field produced it. It is `modulekit`'s shape again: one
vocabulary, module-specific meaning, and the knowledge stays where it already
lives.

Then:

- `capturedRecord` gains `conversation`, filled from that field when present.
- `give` filters to the current conversation **by default**, because the
  surprising direction is the one that leaks.
- A note that wants the shared view asks for it — one new selector, not a new
  directive. `give"quotes: tag @all"` or similar; the grammar stays five
  directives wide.
- A record written before this exists has no conversation and must remain
  readable, or the upgrade silently empties everybody's datasets.

**Why here.** It needs B6 first. Every part of it is about behaviour across two
real conversations, and until a real bot is in two real channels there is
nothing to observe — the harness simulates one webhook and would happily pass a
wrong answer.

**Done when** two Discord channels capture into the same dataset name and a
`give` in one returns only its own, with the shared view still reachable and
pre-existing records still readable.

## Block B7 — the second node

**What.** The PC + Linux server split: folder modules on Windows, bots on the
server.

**Why last.** From the code, not from preference: `cluster.Role` still changes no
behaviour (ARCHITECTURE §6 — "no route, no store and no module behaves
differently for it"); sync needs PG15+, `wal_level = logical`, two databases and
publication row filters, verified only by MANUAL_TESTS §6, which has not been
run; and `store`/`give` sit inside a reply path, so a split puts replication lag
between a message and its answer.

**And WSL is the worst of the three options** for the folder modules: `fsnotify`
watches inotify, and Windows files seen through `/mnt/c` do not reliably deliver
inotify events. If you try it, verify that a save is noticed at all before
building anything on top of it.

**Done when** MANUAL_TESTS §6 passes and a capture written on the PC is readable
by `give` on the server. Not before.

---

# Track A, continued

## Track A phase 4 — the defect register

The 30 live entries are [KNOWN_BUGS.md](KNOWN_BUGS.md). That register is
**executable** — `defectcheck` provokes each one — so it cannot rot, and it wins
over anything ROADMAP says.

Dependency order, unchanged and still right for the platform:

1. **KB-20** — extract the shared module package. **Two thirds done, and the
   remaining third is what blocks item 2.**
   `proto/modulekit` holds the spawn env-var names, the "who am I" resolution
   and `Serve`; all six modules import it. It also fixed a defect nobody had
   registered: **KB-45 made a module's identity configuration and left its
   settings compiled in**, so two instances of one template read one variable
   and watched the same folder. Held by `scenario-test.sh` step 11.
   `proto/modulekit/folderkit` holds the payload shapes, the op vocabulary, the
   path rules, the atomic write, the read, the census and the self-write guard.
   Measured before and after, in code lines carried *twice*: `guard.go` 56 → 1,
   `payload.go` 92 → 21 (topic names only), `folder.go` 237 → 22 (the config
   read only). The shared package is 376 lines carried **once**, and it has the
   repo's densest test file — one bug in it now reaches every folder module at
   once.
   **What is left is the lifecycle.** `runState`, the teardown ordering and the
   refuse-then-drain shutdown are still five copies, in `ai`, `discord`,
   `notepadpp`, `obsidian` and `telegram`; `grep -c runState modules/*/*.go`
   answers 11 or 12 in each. That is the half KB-10 and KB-11 need, so calling
   this entry closed would have hidden their blocker rather than removing it.
   The cost of the copies is not theoretical: `folderkit` copied
   `core/internal/instance`'s liveness check from *before* KB-51, and a folder
   claim naming a recycled pid refused the folder forever until it was fixed.
2. **KB-10, KB-11** — resubscribe and the readiness signal. `proto/modulekit` is
   where they go, and they need KB-20's lifecycle third first — which is the
   whole reason KB-20 came first and the reason it is not finished.
3. **KB-15** — supervised restart. Prerequisites (KB-3, KB-4) are done.
4. **KB-28 → KB-33** in that order. A budget denominated in money is impossible
   while AI token usage is discarded.
5. **KB-16** — `pgstore` running its own migrations. Needs phase 3 §1, so
   **write the manual check before the fix**.
6. **KB-46** — the orphan handshake, then the deferred cross-machine half.
7. ~~**KB-9**~~ — **done.** A claim marker inside the folder, not a path
   comparison: every spelling of a folder finds the same marker, and a synced
   folder syncs it, so it reaches the two-Cores case the entry called
   unreachable. A holder counts as gone when its pid is gone *or recycled* —
   the same `(pid, start time)` pair KB-51 established one layer up, without
   which a marker surviving a reboot refused the folder forever. **B5 is
   unblocked.** **KB-22** (rename correlation) is still open.

Do not "fix" **KB-34** by making `result_topic` required — that removes four of
five modules from every workflow.

The procedure for doing any of these without leaving it half-done is
[FIXING.md](FIXING.md). Its §4 is the rule for anything you cannot verify
yourself: ship the fix, the test file and the instructions, and **say plainly
that it is unverified**.

## Track A phase 5 — roadmap, design work

[ROADMAP.md](ROADMAP.md) holds 80 items across 8 plans. Read its *"Items below
that are already done"* table first. An open defect is a thing that is wrong now;
a roadmap item is a thing that is absent. Fix wrong before adding absent.

---

## Open observations that are not yet defects

Kept here rather than in `KNOWN_BUGS.md`, because that register is executable and
an entry `defectcheck` cannot provoke would weaken it.

- **`notepadppcheck` failed once in a full `autotest.sh` run and has not
  reproduced** — 48 subsequent runs, including 16 concurrent under compile load,
  plus a clean re-run of the whole suite. The failing output was not captured. If
  it recurs, **keep the whole step-10 block**: `autotest.sh` prints the check's
  full output on failure, and that names the assertion.
- **`npm run build` cannot pass from a Linux sandbox against this working tree.**
  The first cause was a `web/node_modules` installed on Windows (rollup ships a
  per-platform native binary); `npm install` fixes that and adds the Linux
  binaries beside the Windows ones, which are left in place. The *second* cause
  cannot be fixed from there: vite empties `dist/` before writing, and the
  sandbox cannot delete files on the mounted folder. **It is expected to pass on
  Windows.** Step 19 of `autotest.sh` is the only red line in an otherwise green
  suite, and this is why.
- **Repo hygiene, still open — and smaller than this entry used to claim.**
  Counted with `git ls-files`, not from memory: **five** `*.go.<digits>` files
  (Go's failed-atomic-write leftovers — full stale copies of live sources that
  answer every grep), **two** built binaries in `modules/discord/`, and
  `tmp-watch/mail.txt`. Seven files. The `four bin/*.exe` this entry used to
  name are **already untracked**; `git ls-files bin/` is empty.
  `.gitignore` now covers all of them, which does **not** untrack them —
  `git rm --cached` does, and [MANUAL_TESTS.md](MANUAL_TESTS.md)'s blocked-work
  table carries the exact command.
- **`core/internal/module` (the `Manager`) has no tests at all.** It is the
  process supervisor for every module in the scenario.
- **A lock naming a recycled pid no longer refuses the boot forever.**
  `processAlive` asked only "does a process with this pid exist". After a crash
  the lock file survives; after a reboot pids restart low, so the pid a dead
  Core held very likely belongs to something ordinary — and Core refused to
  start, naming a pid that was not NexusCore, with deleting the lock file the
  only way out. That is the exact habit the guard's design notes say must not be
  taught. It now compares the holder's recorded time against the process's own
  start time, which is what PostgreSQL's `postmaster.pid` records and for this
  reason. **The same defect existed a second time**, in
  `proto/modulekit/folderkit`'s folder claim: it copied the liveness check from
  before that fix, so a claim marker surviving a reboot refused the folder
  forever. Both copies now compare start times, and KB-20 carries the
  duplication that let one fix miss the other. Held by two checks in
  `core/internal/instance`, verified by removing
  the comparison and watching them fail.
- **A module wedged in an uninterruptible wait no longer hangs shutdown.** The
  reap after SIGKILL used to be unbounded, so a folder watcher stuck on an
  unresponsive network share would hold `p.mu` forever and Core would never
  exit. It is now bounded at 5s, after which the process is abandoned with a log
  line naming its pid; the process group (Unix) or job object (Windows) still
  cleans it up when Core's own process ends. Not reproducible on demand, so
  there is no check — which is why it is here and not in the register.

## The short version

- **Phase 0 gates everything and cannot be automated.** Get the tokens and the
  database first.
- **Phases 1–3 are shared.** After that, pick a track and finish the block.
- **Track B is B6 next, and B6 is yours.** B1, B2, B3, B4's API and B5 have all
  shipped and are held by `scenario-test.sh`. B4's panel is deferred with a
  reason. Everything left needs real bots, real folders and a Windows box: B6 is
  the deployment, B8 (per-conversation memory) and B7 (the second node) both
  wait on it because neither can be observed against one simulated webhook.
- **Track A phase 4 before phase 5**, and KB-20 first within it.
- **Phase 3 is still the only place the remaining truth lives.** A green suite
  skips nine register entries, both live API halves, all of replication, and
  every real editor.
