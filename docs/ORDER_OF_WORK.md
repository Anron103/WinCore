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
| [B4](#block-b4--the-injection-surface-http--web) | Scenarios over HTTP, and a panel to see them | Anyone | **next** |
| [B5](#block-b5--the-capture-written-back-into-the-note) | The `{ … }` the plan draws | Anyone | after B3 |
| [B6](#block-b6--run-it-for-real) | Live bots, real folders, one machine | **You.** Needs 0 + 2 | after B3 |
| [B7](#block-b7--the-second-node) | PC + server split | **You.** Needs B6 | last |
| [A4](#track-a-phase-4--the-defect-register) | 28 open defects (KB-20 closed) | Anyone | parallel |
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
cd <repo root>                       # always; defectcheck refuses elsewhere
./autotest.sh                        # 20 steps, ending in scenario-test.sh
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

[MANUAL_TESTS.md](MANUAL_TESTS.md) has eight procedures. **This order**, because
of dependencies:

```
2 → 1 → 7 → 6      then    3 → 4 → 5 → 8      (last four in any order)
```

- **§2 Docker** first, because it is the easiest way to satisfy §1. Destructive:
  needs `ALLOW_DESTROY=1`.
- **§1 PostgreSQL** is the prerequisite for §6, §7 and §8.
- **§7 restart recovery** — read check 4 carefully. An interrupted workflow run
  must come back `failed`; `running` is a row that will never change again.
- **§6 two-node replication** needs two databases on `wal_level = logical`.
- **§3 Windows** is the only way KB-7 moves off PARTLY FIXED.
- **§4 live APIs** spends money on the AI half.
- **§5 dashboard** — the sixth item matters most: kill the mock and confirm the
  UI says *disconnected* rather than freezing quietly.
- **§8** drives rules, schedules, tasks and workflows by hand over HTTP.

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

## Block B4 — the injection surface: HTTP + web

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
note, and the panel shows both.

## Block B5 — the capture written back into the note

**What.** After `require "tag"` / `store "quotes"` fires, the note gains a line:

```
require "tag"
store "quotes"
  { they tagged as pawns }
```

**Why deferred.** The data is already in the database — this is the *display*.
And it is the one part of the plan that writes into a folder the system is
watching, which is KB-9's loop. Shipping it before that loop is understood is
how you get a file that grows without bound.

**How.** The engine has the note's content (from `read_result`), so the append is
a `write_request` back to the source module. The folder module's `writeGuard`
already suppresses the `file_changed` for its own write, which is what breaks the
loop — **verify that claim with a check before trusting it**, because the guard
was written for a different caller and its 5-second TTL is an assumption, not a
proof.

**Done when** a capture appears in the note *and* the file stops growing: save
once, capture twice, assert exactly two `{ … }` lines and no further
`file_changed`.

## Block B6 — run it for real

**What.** One Core on Windows, PostgreSQL, real Notepad++ and Obsidian folders,
a real Discord bot and a real Telegram bot, and the note from SCENARIO_SPEC §3.

**Why here.** Everything before this is verified against `memstore` and a
simulated message. Every remaining unknown is in the half a script cannot reach.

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

**Done when** you type `foo` in a Discord channel and the bot says `bar`,
because of a note you saved in Notepad++.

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

The 29 open entries are [KNOWN_BUGS.md](KNOWN_BUGS.md). That register is
**executable** — `defectcheck` provokes each one — so it cannot rot, and it wins
over anything ROADMAP says.

Dependency order, unchanged and still right for the platform:

1. ~~**KB-20** — extract the shared module package.~~ **Done.**
   `proto/modulekit` holds the spawn env-var names, the "who am I" resolution
   and `Serve`; all six modules use it and no copy remains. It also fixed a
   defect nobody had registered: **KB-45 made a module's identity configuration
   and left its settings compiled in**, so two instances of one template read
   one variable and watched the same folder. Held by `scenario-test.sh` step 11.
   *Still open, KB-20's second half:* the folder-watching helper the two folder
   modules duplicate — now four copies deep, since `read_request`/`read_result`
   and `walkExisting` were each written twice.
2. **KB-10, KB-11** — resubscribe and the readiness signal. `proto/modulekit` is
   now the place they go, which was the whole reason KB-20 came first.
3. **KB-15** — supervised restart. Prerequisites (KB-3, KB-4) are done.
4. **KB-28 → KB-33** in that order. A budget denominated in money is impossible
   while AI token usage is discarded.
5. **KB-16** — `pgstore` running its own migrations. Needs phase 3 §1, so
   **write the manual check before the fix**.
6. **KB-46** — the orphan handshake, then the deferred cross-machine half.
7. **KB-9, KB-22** — folder ownership and rename correlation. **B5 needs KB-9**,
   so if you are doing B5, this moves to the front.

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
- **`npm run build` fails on Linux against a `web/node_modules` installed on
  Windows** — rollup ships a per-platform native binary. Not a code defect; it is
  the tree carrying an installed dependency directory.
- **Repo hygiene, still open.** Five `*.go.<digits>` files (Go's failed-atomic-
  write leftovers — full stale copies of live sources that answer every grep),
  four `bin/*.exe`, two built binaries in `modules/discord/`, and
  `tmp-watch/mail.txt` are **committed**. Delete them; add `*.go.[0-9]*`,
  `/bin/`, `/tmp-watch/` to `.gitignore`.
- **`core/internal/module` (the `Manager`) has no tests at all.** It is the
  process supervisor for every module in the scenario.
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
- **Track B is B3 next** — scenarios that survive a restart. B1 and B2 shipped;
  everything after B3 is either a second door onto what already works (B4, B5) or
  a deployment (B6, B7).
- **Track A phase 4 before phase 5**, and KB-20 first within it.
- **Phase 3 is still the only place the remaining truth lives.** A green suite
  skips nine register entries, both live API halves, all of replication, and
  every real editor.
