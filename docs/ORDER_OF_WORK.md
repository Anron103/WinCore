# ORDER_OF_WORK — what to do, in what order, and who has to be present

Every step below exists in detail somewhere else. This file is only the
**sequence** and the **division of labour**: which steps are `go build` and
which need a human, an account, a second machine or a credit card.

Read it once before starting. The expensive mistake is doing phase 3 work
before phase 0 exists.

| Phase | What | Who |
| --- | --- | --- |
| [0](#phase-0--what-no-amount-of-go-code-can-provide) | Accounts, servers, installed apps, a Windows box | **You, once.** Cannot be automated |
| [1](#phase-1--compile-and-run-nothing-external-needed) | Build, suite, a working Core | Anyone, any machine, offline |
| [2](#phase-2--setup-preparation-needs-phase-0) | Tokens, secrets, database, migrations | You, following SETUP.md |
| [3](#phase-3--manual-verification-only-a-human-can-do-these) | The eight procedures a script cannot reach | **You.** Needs phase 0 + 2 |
| [4](#phase-4--the-live-worklist-code-work-ordered-by-what-unblocks-what) | 29 open defects, ordered by unblocking | Anyone with the repo |
| [5](#phase-5--roadmap-design-work-after-the-register-is-quiet) | 80 design items across 8 plans | After phase 4 |

---

## Phase 0 — what no amount of Go code can provide

**None of this is a programming task.** It is the part that is outside
"compile NexusCore into an executable and run it", and no phase after it can
start without the pieces it needs.

| You need | To get it | Blocks | Costs |
| --- | --- | --- | --- |
| **Discord bot token + a throwaway server** | Discord Developer Portal → New Application → Bot → Reset Token. Invite to a server you own with Send Messages. Channel id needs Developer Mode on. | live Discord, MANUAL_TESTS §4 | free |
| **Telegram bot token + chat id** | `@BotFather` → `/newbot`. For group messages also `/setprivacy` → Disable, or make it an admin. Chat id from `getUpdates` after messaging it. | live Telegram, §4 | free |
| **An OpenAI-compatible endpoint + key** | Any provider, **or a local llama.cpp / Ollama** — same API, no account, no bill. | live AI, §4 | **money, unless local** |
| **PostgreSQL 15+** | `deploy/docker-compose.dev.yml`, or a native install | rules, schedules, workflows, tasks surviving restart; §1, §6, §7, §8 | free |
| **Docker + compose** | Docker Desktop or engine | §2 only | free |
| **A second PostgreSQL database** | Two containers on different ports | §6 replication | free |
| **A Windows host (not WSL)** | A real Windows 10+ machine or VM | §3 — the job-object half of KB-7 | free |
| **A browser** | Any | §5 dashboard | free |
| **Obsidian / Notepad++ installed** | The real editors, pointed at a real folder | the two folder modules against their actual editor | free |

**Set a spending cap at the AI provider before phase 3.** KB-28 is open: token
usage is discarded, so no cap inside NexusCore is denominated in money. The only
real ceiling is the provider's.

**Use throwaway bots and a throwaway server.** Phase 3 sends real messages.

---

## Phase 1 — compile and run, nothing external needed

Everything here works on a fresh clone with no accounts, no database and no
network. If any of it fails, stop — the problem is not your configuration.

```bash
cd <repo root>                       # always; defectcheck refuses elsewhere
./autotest.sh                        # 20 steps
```

What that proves, and what it does not, is [TESTING.md](TESTING.md).

```bash
mkdir -p bin
go build -o bin/nexuscore ./core/cmd/nexuscore
go build -o bin/telegram  ./modules/telegram      # …and the rest, one -o each

NEXUSCORE_ADMIN_TOKEN=dev NEXUSCORE_WEBHOOK_SECRET=dev NEXUSCORE_MODULES=none ./bin/nexuscore
```

Two variables are required and Core refuses to start without them. Everything
else has a default. The store is in-memory, so **nothing survives a restart** —
that is the phase-1 bargain, not a bug.

At the end of phase 1 you have: a Core that boots, an HTTP API, modules that
start and publish, events in a store, and a dashboard that shows them live.
No credentials involved.

---

## Phase 2 — setup preparation, needs phase 0

Follow [SETUP.md](SETUP.md) §1–§12 in order. The order matters twice:

1. **Secrets backend before any module** (§4). A module that needs a credential
   fails to start without one, and the error looks like a module bug.
2. **Store each token under `<module id>.`** — `telegram.bot_token`, or
   `tg-alerts.bot_token` if you named the instance that. Never in the
   environment.

Running **two bots from one module template** is [SETUP.md §13](SETUP.md). Two
things there are not optional reading: only Telegram, Discord and AI are
multi-instance today, and starting Core twice is not how you do it.

For anything that must survive a restart — rules, schedules, workflows —
you need PostgreSQL and `deploy/migrations/*.sql` applied. `memstore` starts
empty every boot, so **a `memstore` Core with the scheduler on never fires
anything.**

---

## Phase 3 — manual verification, only a human can do these

[MANUAL_TESTS.md](MANUAL_TESTS.md) has eight procedures. **This order**, because
of dependencies, not preference:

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
- **§5 dashboard** — the sixth checklist item is the one that matters: kill the
  mock and confirm the UI says *disconnected* rather than freezing quietly.
- **§8** drives rules, schedules, tasks and workflows by hand over HTTP.

Three of the eight scripts take `ALLOW_DESTROY`, `NEXUSCORE_DATABASE_URL` or
live tokens and **refuse with exit 2** and an actionable message if they are
missing. A refusal is not a failure.

Record what you ran and on which host. "Windows 11, 2026-08-05" ages honestly;
"verified" does not.

---

## Phase 4 — the live worklist, code work, ordered by what unblocks what

The 29 open entries are [KNOWN_BUGS.md](KNOWN_BUGS.md). That register is
**executable** — `defectcheck` provokes each one — so it cannot rot, and it wins
over anything ROADMAP says.

Do them in this order. It is not severity order; it is dependency order:

1. **KB-20** — extract the shared module package. Not tidiness: **KB-10 and
   KB-11's module half both want to live in it**, and writing them six times is
   how they drift.
2. **KB-10, KB-11** — resubscribe and the readiness signal, now that there is
   one place to put them.
3. **KB-15** — supervised restart. Its two prerequisites (KB-3, KB-4) are done.
4. **KB-28 → KB-33** in that order. A budget denominated in money is impossible
   while AI token usage is discarded, so KB-28 is a prerequisite, not an
   alternative.
5. **KB-16** — `pgstore` running its own migrations. Needs phase 3 §1 to verify,
   so **write the manual check before the fix**.
6. **KB-46** — the orphan handshake: Core asks the process on a configured
   `_ADDR` for its module id and refuses a mismatch. Small. Then the deferred
   cross-machine half, which needs §1.
7. **KB-9, KB-22** — folder ownership and rename correlation.

Do not "fix" **KB-34** by making `result_topic` required — that removes four of
five modules from every workflow. Its *Refuse* section says why.

The procedure for doing any of these without leaving it half-done is
[FIXING.md](FIXING.md). Its §4 is the rule for anything you cannot verify
yourself: ship the fix, the test file and the instructions, and **say plainly
that it is unverified** — never claim a check that does not exist.

---

## Phase 5 — roadmap, design work, after the register is quiet

[ROADMAP.md](ROADMAP.md) holds 80 items across 8 plans: forward-looking design
decisions with no register entry. Read its *"Items below that are already done"*
table first — four items are closed and two have moved.

This is last on purpose. An open defect is a thing that is wrong now; a roadmap
item is a thing that is absent. Fix wrong before adding absent.

---

## The short version

- **Phase 0 is the only part that cannot be automated, and it gates phases 2
  and 3.** Get the tokens and the database first.
- **Phase 1 needs nothing external** and already works — that is most of the
  system.
- **Phase 3 is the only place the remaining truth lives.** A green suite skips
  nine register entries, three live API halves and all of replication.
- **Phase 4 before phase 5.**
