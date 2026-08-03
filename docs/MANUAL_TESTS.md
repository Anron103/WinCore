# MANUAL_TESTS — the seven things `./autotest.sh` cannot reach

`./autotest.sh` is 19 steps and passes all 19. That is worth less than it looks
like, and this file is the exact size of the difference.

Nine of `defectcheck`'s register entries are declared unreachable and skipped.
Three module harnesses skip their live half without credentials. The sync
harness skips replication entirely. **None of that is a gap in the suite** — it
is a gap in what any automated run on one Linux box with no database, no
container runtime and no API keys can possibly observe.

Each section below closes one of those gaps with a file you run, prerequisites
stated in full, and expected output written out so "did it pass" is not a
judgement call.

| § | Covers | File | Needs |
| --- | --- | --- | --- |
| [1](#1--postgresql) | `pgstore`, migrations, JSONB, ordering, KB-16 | `scripts/manual/pg_test.sh` | PostgreSQL 15+ |
| [2](#2--docker-compose) | compose, the init-script mount, KB-32 | `scripts/manual/docker_test.sh` | Docker + compose |
| [3](#3--windows-process-reaping) | job objects, orphaned modules, KB-7 | `scripts/manual/windows_test.ps1` | a Windows host |
| [4](#4--live-discord-telegram-and-ai) | the real APIs behind three modules | existing harnesses + env vars | credentials |
| [5](#5--the-dashboard-in-a-browser) | React components, SSE reconnect, token gate | `npm run mock` + checklist | a browser |
| [6](#6--two-node-replication) | logical replication between two Cores | `synccheck` live half | two PG databases |
| [7](#7--restart-and-crash-recovery) | reload at boot, abandoned workflow runs | `scripts/manual/restart_test.sh` | PostgreSQL 15+ |

**Order matters.** §1 is a prerequisite for §6 and §7, and §2 is the easiest way
to satisfy §1. If you are doing all of them: 2 → 1 → 7 → 6, then 3, 4, 5 in any
order.

**Recording a result.** When one of these verifies a `KNOWN_BUGS.md` entry, its
*Verified by* column reads `manual: <file>`, never `defectcheck`. An entry that
claims a check which does not exist is worse than one honestly marked
unverified — see [FIXING.md §4](FIXING.md).

---

## 1 — PostgreSQL

**Why the suite cannot.** No server and no `psql` client on the machine that
runs it. Everything store-related is verified against `memstore`, and the two
implementations diverge in exactly the places that matter: row ordering,
`?limit=` handling (KB-31), JSONB round-tripping, and whether a migration has
been applied at all (KB-16).

**Required**

- PostgreSQL 15 or newer. `docker-compose.dev.yml` starts 16.
- `psql` on `PATH`.
- Go 1.22.x.
- `NEXUSCORE_DATABASE_URL` pointing at a database you can write to. The script
  inserts and deletes its own rows; it drops nothing.
- Nothing else in the environment. Check 7 boots Core, and Core refuses to start
  without `NEXUSCORE_WEBHOOK_SECRET` and `NEXUSCORE_ADMIN_TOKEN`; the script
  supplies both itself, so an otherwise-empty shell is enough. If you export
  `NEXUSCORE_*` variables of your own, Core inherits them — clear them first
  rather than debugging the result.

**How to get one**

```bash
cd deploy && docker compose -f docker-compose.dev.yml up -d
export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
```

**Run** — from the repository root:

```bash
./scripts/manual/pg_test.sh
```

**Expect** — twelve `PASS` lines and `== pg_test: 12 passed, 0 failed ==`.
Exit status is the failure count.

**Reading a failure**

| Failure | Means |
| --- | --- |
| `table X is MISSING` | KB-32 — a migration was added after the volume was created. Apply `deploy/migrations/*.sql` by hand; every file is idempotent. |
| `wal_level=replica` | `NEXUSCORE_SYNC_ENABLED` will be refused at boot. Needs a **PostgreSQL** restart, not a Core restart. |
| `re-applying NNNN.sql` | A migration is not idempotent. The documented recovery for KB-32 is then unsafe, which is a bigger problem than the migration. |

**Not covered:** concurrency. Every check is single-connection. Two Cores
against one database is §6.

---

## 2 — Docker compose

**Why the suite cannot.** No Docker daemon.

**Why it is worth a script anyway.** KB-32 was fixed *in documentation and the
compose file*, not in code — and a fix that lives in a comment rots silently.
This is the only way that fix stays honest.

**Required**

- `docker compose version` must work.
- ~400 MB for `postgres:16` on first pull, `psql` on `PATH`.
- **Port 5432 must belong to the container and nothing else.** Every check
  queries `127.0.0.1:5432` from the host; a native PostgreSQL bound there answers
  in the container's place, and the failures then read as compose defects (*"the
  compose `command:` line was lost"*) rather than as a port collision. This is
  the normal layout on Windows, where §1 is usually satisfied by an installed
  service — stop it for the duration. Check 2 asserts the cluster identity seen
  over the published port matches the one seen inside the container, so a
  collision now fails by name instead of by accusation.

**Destructive.** Step 3 runs `docker compose down -v`, dropping the
`nexuscore-postgres-data` volume. Set `ALLOW_DESTROY=1` to confirm.

**Run**

```bash
ALLOW_DESTROY=1 ./scripts/manual/docker_test.sh
```

**Expect** — eight `PASS` lines and `== docker_test: 8 passed, 0 failed ==`.

Check 5 is the interesting one: it **expects the new migration to be missing**.
That is KB-32 reproducing on purpose. Check 6 then asserts the documented
recovery actually recovers it. If check 5 *fails* — the table appears without
the recovery — the postgres image has changed behaviour and KB-32 needs
re-reading before anyone trusts it.

---

## 3 — Windows process reaping

**Why the suite cannot.** It runs on Linux, where `reap_unix.go`'s process-group
path is exercised by all six module harnesses on every run. `reap_windows.go` —
a job object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` — has never been verified
by anything. KB-7 is **PARTLY FIXED** for exactly that reason.

Windows is the case that makes reaping necessary rather than tidy: there is no
`SIGTERM`, so Core only unwinds on a console Ctrl+C. Closing the window, ending
the task, and `taskkill /F` are each the `kill -9` case, and each one used to
leave every module running and holding its port.

**Required**

- Windows 10 / Server 2019 or newer. **Not WSL** — WSL is Linux and runs the
  path that is already covered.
- Go 1.22.x for `windows/amd64`; `go env GOOS` must print `windows`.
- A native checkout, not a `\\wsl$` share. Ports 8241 and 8242 free.
- PowerShell 5.1 or 7.x, ordinary user, no elevation.

**Run** — from the repository root:

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\manual\windows_test.ps1
```

**Expect**

```
PASS  build: nexuscore and ping built for windows/amd64
PASS  start: ping module is running as a child process
PASS  graceful: Stop left no ping process behind
PASS  ungraceful: taskkill /F on Core killed the module too (job object held)
PASS  port: the module port was released
== windows_test: 5 passed, 0 failed ==
```

**Check 4 is the whole point.** If it fails, the job object was not created or
not assigned. `attachToJob` runs after `cmd.Start` and treats its own failure as
non-fatal by design — so a broken job object produces a Core that looks
completely healthy. Look for the warning it logs at start, then read
`core/internal/module/grpcmodule/reap_windows.go`.

**If it passes,** KB-7 can move from PARTLY FIXED to FIXED, with *Verified by*
reading `manual: scripts/manual/windows_test.ps1`.

**Not covered:** closing the console window and ending the task from Task
Manager. Both route through the same job object, so the mechanism is covered
even though those two doors are not. Five minutes by hand closes it.

---

## 4 — Live Discord, Telegram and AI

**Why the suite cannot.** No credentials, and credentials must never be
fabricated. The harnesses already handle this correctly: they run their offline
half and print `SKIP` for the live one, saying which variable would enable it.

That means **steps 6, 7 and 8 report PASS while never contacting the service.**
What is verified offline is real and worth having — health before start, secret
scope, that a bad token fails cleanly without leaking, clean stop. What is not
verified is every line that talks to the actual API.

**Required and how to get it**

| Module | Variables | Where |
| --- | --- | --- |
| Discord | `NEXUSCORE_DISCORD_BOT_TOKEN`, `NEXUSCORE_DISCORD_TEST_CHANNEL_ID` | Discord Developer Portal → New Application → Bot → Reset Token. Invite it to a **throwaway** server with Send Messages. Channel id: enable Developer Mode, right-click → Copy ID. |
| Telegram | `NEXUSCORE_TELEGRAM_BOT_TOKEN`, `NEXUSCORE_TELEGRAM_TEST_CHAT_ID` | Message `@BotFather` → `/newbot`. Chat id: message the bot, then `GET https://api.telegram.org/bot<TOKEN>/getUpdates`. |
| AI | `NEXUSCORE_AI_TEST_BASE_URL`, `NEXUSCORE_AI_TEST_MODEL`, `NEXUSCORE_AI_TEST_API_KEY` | Any OpenAI-compatible endpoint. A local llama.cpp or Ollama server works and costs nothing. |

**Run**

```bash
export NEXUSCORE_DISCORD_BOT_TOKEN=... NEXUSCORE_DISCORD_TEST_CHANNEL_ID=...
./autotest.sh                      # steps 6-8 now run their live halves
```

Or one at a time:

```bash
go build -o /tmp/mod-discord nexuscore/modules/discord
go build -o /tmp/discordcheck nexuscore/core/cmd/discordcheck
/tmp/discordcheck -discord /tmp/mod-discord
```

**Expect** — the `live: SKIP (set …)` line replaced by a `live:` line
describing what was sent and received. **If it still says SKIP, the variable did
not reach the harness** — that is the common failure, not a passing test.

**Use a throwaway server, a throwaway bot and a spending limit.** These
harnesses send real messages and spend real tokens. KB-28 is open: AI token
usage is discarded, so no cap inside NexusCore is denominated in money. The cap
has to be at the provider.

---

## 5 — The dashboard in a browser

**Why the suite cannot.** No browser. `npm run test` covers `format.js` and SSE
frame parsing — the two pieces with logic, 14 tests. **No component is
covered.** A change to `ConfigPanel.jsx`, `EventStream.jsx`, `ModuleRail.jsx`,
`SecretsPanel.jsx`, `StatusBar.jsx` or `TokenGate.jsx` is unverified by
anything automated.

**Required:** Node 18+, a browser. No Core and no database — `web/mock/server.js`
stands in for both.

**Run**

```bash
cd web && npm ci
npm run mock &      # Core stand-in
npm run dev         # http://localhost:5173
```

**Checklist** — all nine, after any component change:

```
[ ] Token gate: a wrong token is refused with a visible message, not a blank page
[ ] Token gate: the right token gets in, and a reload does not ask again
[ ] Module rail: every configured module is listed with its real status
[ ] Start/stop: the button acts, and the status changes without a manual reload
[ ] Event stream: events appear live, newest first, and do not duplicate
[ ] Event stream: kill the mock server — the UI says disconnected rather than
    silently freezing (KB-10 is the Core-side twin of this)
[ ] Event stream: restart it — the stream re-establishes, or the UI says it will not
[ ] Secrets: a value is never rendered, only its key (KB-26)
[ ] Empty states: with no modules and no events, the panels explain rather than
    showing an empty box
```

The sixth is the one that matters most and is easiest to skip: a dashboard that
silently stops updating is worse than one that reports being down, because it
looks exactly like a quiet system.

**A production build is separately worth running:** `npm run build` (43 modules).
It catches import errors that `vite dev` tolerates.

---

## 6 — Two-node replication

**Why the suite cannot.** Needs two PostgreSQL databases with
`wal_level = logical`. `synccheck` runs its offline half — it asserts that every
configuration it cannot honour is refused at boot, which is real coverage — and
prints `SKIP` for replication itself, stating plainly: *"Nothing about
replication itself was checked."*

**Required**

- Two separate PostgreSQL 15+ databases, both with every migration applied
  (§1 green against each) and both on `wal_level = logical`.
- `NEXUSCORE_SYNC_TEST_DB_A` and `NEXUSCORE_SYNC_TEST_DB_B`.

**Two databases, quickly**

Pick ports nothing else holds. 5433 is what the PostgreSQL installer falls back
to when 5432 is taken, so on a machine that satisfied §1 with a native install,
`pg-a` below will collide with it and the harness will read the wrong server —
use 5443/5444 there instead, and change the two `export` lines to match.

```bash
docker run -d --name pg-a -e POSTGRES_PASSWORD=x -p 5433:5432 postgres:16 -c wal_level=logical
docker run -d --name pg-b -e POSTGRES_PASSWORD=x -p 5434:5432 postgres:16 -c wal_level=logical
for p in 5433 5434; do
  for f in deploy/migrations/*.sql; do
    psql "postgres://postgres:x@127.0.0.1:$p/postgres?sslmode=disable" -f "$f"
  done
done
export NEXUSCORE_SYNC_TEST_DB_A='postgres://postgres:x@127.0.0.1:5433/postgres?sslmode=disable'
export NEXUSCORE_SYNC_TEST_DB_B='postgres://postgres:x@127.0.0.1:5434/postgres?sslmode=disable'
```

**Run**

```bash
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go build -o /tmp/synccheck nexuscore/core/cmd/synccheck
/tmp/synccheck -core /tmp/nexuscore
```

`-core` is required; without it `synccheck` exits 2. So does `clustercheck`.

**Expect** — the `SKIP` block replaced by lines reporting which rows crossed and
which did not: `replicates`, `filtered`, `local-only`, `idempotent`,
`aggregate`. **`filtered` and `local-only` matter more than `replicates`** — a
sync that copies everything is easy and wrong.

**The silent failure to watch for:** `CREATE PUBLICATION` succeeds on
`wal_level = replica`. The catalog row appears, nothing errors, and the
publication streams nothing to anybody forever. Core checks the setting at
startup and refuses rather than allow it — if you have bypassed that check, you
have bypassed the only thing standing between you and a replica that is quietly
empty.

---

## 7 — Restart and crash recovery

**Why the suite cannot.** Checking what survives a restart requires the process
to actually end. `workflowcheck` covers the in-process restart; it does not
cover a process killed and started again against the same database, which is
the only version an operator ever sees.

Three claims depend on it:

- The **scheduler** reloads stored cron expressions at boot. On `memstore` the
  schedule set is empty at every boot, so this is only true on Postgres — which
  is why the scheduler in practice needs one.
- The **rule engine** reloads stored rules at boot, same caveat.
- The **workflow engine abandons** an interrupted run as *failed* rather than
  resuming it, preserving the step it reached. A deliberate decision — and a
  decision nobody verified is indistinguishable from an accident.

**Required:** §1 green, `NEXUSCORE_DATABASE_URL` set, Go 1.22.x, `curl`, port
8251 free. As in §1, the script supplies Core's own required configuration; any
`NEXUSCORE_*` you export yourself is inherited by the Core it starts.

**Run**

```bash
./scripts/manual/restart_test.sh
```

**Expect** — five `PASS` lines and `== restart_test: 5 passed, 0 failed ==`.

**Check 4 is the one to read carefully.** An interrupted run must come back as
`failed`:

| Status after restart | Verdict |
| --- | --- |
| `failed` | Correct. Abandoned deliberately, step preserved. |
| `running` | **The bad outcome.** Nothing will ever advance that row and nothing will ever tell you. A permanent lie in the runs table. |
| `done` | **Worse.** It did not finish, and something recorded that it did. |

**Not covered:** killing Core mid-write. This stops Core *between* operations —
the common case, not the cruel one. Torn writes are the database's problem and
its answer is a transaction; to test that, `kill -9` during a burst rather than
between two.

---

## When you have run these

Update the *Verified by* column in `KNOWN_BUGS.md` for anything they cover, and
say which host it was verified on — "Windows 11, 2026-07-31" ages honestly in a
way that "verified" does not.

Anything still unverified after all seven stays unverified in writing. That is
the whole discipline: [FIXING.md §4](FIXING.md) exists so that a blocked session
produces *the fix, the test file, the instructions, and an explicit statement
that it is unverified* — never a claim that something was checked when it was
reasoned about instead.
