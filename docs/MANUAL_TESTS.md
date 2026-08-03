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

Each variable is independent and separately gated. A bot token alone opens the
live connection; the chat or channel id is what additionally sends one real
message.

| Module | Variable | Where |
| --- | --- | --- |
| Discord | `NEXUSCORE_DISCORD_BOT_TOKEN` | Developer Portal → New Application → Bot → Reset Token. Invite it to a **throwaway** server with Send Messages. Also enable the Message Content intent — see below, the module cannot connect without it. |
| Discord | `NEXUSCORE_DISCORD_TEST_CHANNEL_ID` | Settings → Advanced → Developer Mode on, then right-click the channel → Copy Channel ID. All digits. |
| Telegram | `NEXUSCORE_TELEGRAM_BOT_TOKEN` | `@BotFather` → `/newbot`. Shaped `<digits>:<letters>` — the colon is why it must be quoted (below). |
| Telegram | `NEXUSCORE_TELEGRAM_TEST_CHAT_ID` | See *Getting a Telegram chat id*. Negative for groups. |
| AI | `NEXUSCORE_AI_TEST_BASE_URL` | Any OpenAI-compatible endpoint, **including the `/v1`** — `http://localhost:11434/v1` for Ollama. The module appends `/chat/completions` itself. |
| AI | `NEXUSCORE_AI_TEST_MODEL` | A model the endpoint actually serves. Setting the base URL without this is a hard failure, not a skip. |
| AI | `NEXUSCORE_AI_TEST_API_KEY` | Required **even when the endpoint ignores it** — `aicheck` skips the live half on an empty key. Any non-empty placeholder works for a local server. |

### Setting the variables

**PowerShell.** Quote every value. A Telegram token contains `:`, which the
parser reads as a scope separator when unquoted, and quote characters pasted
from a rendered document are typographic (`'`), not quotes — both produce
`Unexpected token ' in expression or statement`. `Read-Host` sidesteps the
parser entirely:

```powershell
$env:NEXUSCORE_DISCORD_BOT_TOKEN       = Read-Host 'discord bot token'
$env:NEXUSCORE_DISCORD_TEST_CHANNEL_ID = Read-Host 'discord channel id'
$env:NEXUSCORE_TELEGRAM_BOT_TOKEN      = Read-Host 'telegram bot token'
$env:NEXUSCORE_TELEGRAM_TEST_CHAT_ID   = Read-Host 'telegram chat id'
$env:NEXUSCORE_AI_TEST_BASE_URL        = 'http://localhost:11434/v1'
$env:NEXUSCORE_AI_TEST_MODEL           = 'llama3.2:latest'
$env:NEXUSCORE_AI_TEST_API_KEY         = 'not-used-by-ollama'
```

They last for the session only. Confirm they exist before blaming a harness:

```powershell
Get-ChildItem env:NEXUSCORE_*
```

**bash:**

```bash
export NEXUSCORE_TELEGRAM_BOT_TOKEN='123456789:AA...'
export NEXUSCORE_TELEGRAM_TEST_CHAT_ID='987654321'
```

### Run

`./autotest.sh` is bash. On Windows it needs Git Bash or WSL, and **variables
set with `$env:` reach it only if bash is launched from that same PowerShell
session** — a separately opened Git Bash window has its own environment and
every live half will skip:

```powershell
& 'C:\Program Files\Git\bin\bash.exe' ./autotest.sh   # steps 6-8 run live
```

One harness at a time avoids that trap entirely, because the process that holds
the variables is the one that spawns the check. `.exe` on every output name is
not optional on Windows — Go's spawner needs the real extension — and `/tmp`
does not exist there:

```powershell
$bin = "$env:TEMP\nexuscore-manual"
New-Item -ItemType Directory -Force -Path $bin | Out-Null

go build -o "$bin\discord.exe"       nexuscore/modules/discord
go build -o "$bin\discordcheck.exe"  nexuscore/core/cmd/discordcheck
& "$bin\discordcheck.exe"  -discord  "$bin\discord.exe"

go build -o "$bin\telegram.exe"      nexuscore/modules/telegram
go build -o "$bin\telegramcheck.exe" nexuscore/core/cmd/telegramcheck
& "$bin\telegramcheck.exe" -telegram "$bin\telegram.exe"

go build -o "$bin\ai.exe"            nexuscore/modules/ai
go build -o "$bin\aicheck.exe"       nexuscore/core/cmd/aicheck
& "$bin\aicheck.exe"       -ai       "$bin\ai.exe"
```

The same on Linux or macOS:

```bash
go build -o /tmp/telegram nexuscore/modules/telegram
go build -o /tmp/telegramcheck nexuscore/core/cmd/telegramcheck
/tmp/telegramcheck -telegram /tmp/telegram
```

**Expect** — the two `SKIP` lines replaced. For `telegramcheck`:

```
no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op
no-token:    Start failed cleanly, module status=...
bogus-token: read telegram.bot_token from Core, then failed at Telegram without leaking it
live:        polling, HealthCheck healthy
live send:   published module.telegram.send_request for chat 987654321; check the chat for the message
PASS: telegram module honours the contract ...
```

`discordcheck` prints `live: Gateway open, HealthCheck healthy`, `aicheck`
prints `live: <base url> answered with model <model>: "..."`. **A remaining
`SKIP` is not a pass** — it means the variable never reached the harness, which
is the common failure here. `live send:` skips independently of `live:`, so
seeing one and not the other means the id is missing, not the token.

**And check the chat.** `live send:` reports that the event was *published*, not
that Telegram delivered anything. The message arriving is the part of this test
that no exit code covers.

### Getting Discord to accept the connection

The module identifies with `GUILD_MESSAGES | DIRECT_MESSAGES | MESSAGE_CONTENT`
(`modules/discord/module.go`). **`MESSAGE_CONTENT` is a privileged intent.**
Discord's Gateway documentation is explicit about what happens if you pass one
that is not enabled: the connection is closed with close code `4014`. A bot that
looks perfectly healthy in the portal therefore fails at `Start`, and `4013` is
the neighbouring case for an intent value that is invalid outright.

Enable it at Developer Portal → your app → **Bot** → *Privileged Gateway
Intents* → **Message Content Intent**. Apps under 10,000 users need only the
toggle; past that threshold Discord requires a review before the toggle works.

Without the intent the module would still connect but receive empty `content` on
every message it did not send, which is a silently useless inbound half — which
is why it asks for the intent rather than degrading.

**If you only need to send,** set `NEXUSCORE_DISCORD_INBOUND=false` and the
module identifies with no intents, needs no portal toggle, and publishes
nothing inbound. `discordcheck`'s live half still passes: it opens the Gateway
and sends a message, neither of which reads content. Use this if the toggle is
unavailable — past 10,000 users Discord gates it behind a review.

**Diagnosing a `Start` failure.** Check the token against the REST API first,
which needs no intents and no gateway:

```powershell
$h = @{ Authorization = "Bot $env:NEXUSCORE_DISCORD_BOT_TOKEN" }
Invoke-RestMethod -Uri 'https://discord.com/api/v10/users/@me' -Headers $h
Invoke-RestMethod -Uri 'https://discord.com/api/v10/gateway/bot' -Headers $h
```

- `401 Unauthorized` — the token is wrong or was reset. Note that Discord resets
  the token automatically if an app exceeds 1000 IDENTIFY calls in 24 hours, and
  emails the owner; a token that worked yesterday can be dead today.
- Both succeed but `Start` still fails — that is the intent, not the token.
  `/gateway/bot` authenticates without identifying, so it cannot see intents.
- `session_start_limit.remaining` near zero — you have burned the daily session
  budget on failed connections. It resets after `reset_after` milliseconds.

Discord: [Gateway intents](https://discord.com/developers/docs/events/gateway#gateway-intents),
[close event codes](https://discord.com/developers/docs/topics/opcodes-and-status-codes#gateway-gateway-close-event-codes).

### Getting a Telegram chat id

Message the bot first — `/start` in the private chat with it. `getUpdates`
returns only what arrived after the bot existed, and Telegram refuses
`sendMessage` to a user who has never written to the bot (`403: bot can't
initiate conversation with a user`).

```powershell
$t = $env:NEXUSCORE_TELEGRAM_BOT_TOKEN
(Invoke-RestMethod "https://api.telegram.org/bot$t/getUpdates").result |
  ForEach-Object { $_.message.chat | Select-Object id, type, username, title }
```

Empty `result` has three causes: you have not messaged the bot yet; a webhook is
set, which makes `getUpdates` return 409 — clear it with
`Invoke-RestMethod "https://api.telegram.org/bot$t/deleteWebhook"`; or a previous
poll already consumed the update, so send another message.

For a group, add the bot, send a message, and expect a negative id (`-100…` for
supergroups). Privacy mode hides ordinary text from bots, so send
`/start@YourBotName` to make it visible. `@userinfobot` gives your own user id,
which equals your private chat id — but it does not replace messaging your bot.

### Getting a local AI endpoint

`ollama : The term 'ollama' is not recognized` means it is not installed, or was
installed in this session and PATH is stale. Install from
<https://ollama.com/download/windows>, then **open a new PowerShell window** —
an existing one keeps the PATH it started with.

```powershell
ollama --version
ollama pull llama3.2
```

Do not run `ollama serve` on Windows. The installer registers a background
service already listening on 11434, so `serve` fails with `bind: address already
in use` or `Only one usage of each socket address`. Confirm what is running
instead:

```powershell
Invoke-RestMethod http://localhost:11434/api/tags | Select-Object -Expand models | Select-Object name
```

That is also the list `NEXUSCORE_AI_TEST_MODEL` must name, **exactly as printed,
`:latest` included** — a model that is not pulled produces a live failure, not a
skip. `llama.cpp`'s `llama-server` works equally well; point the base URL at its
`/v1` and any non-empty key.

Prove the endpoint answers before involving NexusCore, so a failure has only one
possible owner. `-Depth` is required: without it `ConvertTo-Json` flattens the
nested message to `System.Collections.Hashtable` and Ollama rejects the body.

```powershell
$body = @{
  model    = $env:NEXUSCORE_AI_TEST_MODEL
  messages = @(@{ role = 'user'; content = 'Reply with exactly: OK' })
} | ConvertTo-Json -Depth 5

(Invoke-RestMethod -Method Post -Body $body -ContentType 'application/json' `
  -Uri "$env:NEXUSCORE_AI_TEST_BASE_URL/chat/completions").choices[0].message.content
```

If that prints a reply, the three variables are correct and `aicheck` will use
them unchanged. The first call after a reboot loads the model into memory and
can take a minute; the harness allows three.

**Use a throwaway server, a throwaway bot and a spending limit.** These
harnesses send real messages and spend real tokens. KB-28 is open: AI token
usage is discarded, so no cap inside NexusCore is denominated in money. The cap
has to be at the provider. A local Ollama model is the version of this test that
cannot cost anything.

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
