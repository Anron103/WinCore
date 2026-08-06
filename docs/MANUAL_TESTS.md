# MANUAL_TESTS — the eight things `./autotest.sh` cannot reach

`./autotest.sh` is 20 steps and passes all 20. That is worth less than it looks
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
| [8](#8--driving-the-four-stored-components-by-hand) | rules, schedules, tasks, workflows over HTTP | walkthroughs, no script | PostgreSQL 15+ |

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
covered.** A change to any of the eight — `ConfigPanel.jsx`, `EmptyState.jsx`,
`EventStream.jsx`, `ModuleControls.jsx`, `ModuleRail.jsx`, `SecretsPanel.jsx`,
`StatusBar.jsx`, `TokenGate.jsx` — is unverified by anything automated.

**Required:** Node 18+, a browser, ports **8080** and **5173** free. No Core and
no database — `web/mock/server.js` stands in for both. The mock listens on 8080
and the dashboard reaches it through Vite's proxy, so everything is same-origin
and no CORS is involved.

**The admin token is `dev-token`** — but only if `NEXUSCORE_ADMIN_TOKEN` is
unset. `web/mock/server.js` reads
`process.env.NEXUSCORE_ADMIN_TOKEN || 'dev-token'`, so a session that still has
that variable from §4 or the smoke test hands the mock a *different* token
without saying so, and `dev-token` is then correctly rejected at the gate. That
reads as a broken token gate and is the opposite: the gate working.

There is no token to obtain, and `dev-token` is the literal string rather than a
stand-in for one. The mock invents its token; a real Core requires you to supply
`NEXUSCORE_ADMIN_TOKEN` yourself (see [SETUP.md](SETUP.md)) and refuses to boot
without it.

**Read it off the mock's first line rather than deducing it.** On a successful
start it prints both facts you need — that it bound the port, and which token it
took:

```
mock NexusCore Core listening on http://localhost:8080 (token: dev-token)
```

If that line is absent, the mock is not running and nothing you type at the gate
can work. Check which one is in play in **the mock's window**:

```powershell
if ($env:NEXUSCORE_ADMIN_TOKEN) { $env:NEXUSCORE_ADMIN_TOKEN } else { 'dev-token' }
```

To force the documented one for this section:

```powershell
Remove-Item env:NEXUSCORE_ADMIN_TOKEN -ErrorAction SilentlyContinue
```

**Run.** The mock belongs in its **own window**, not in the background: two of
the checks below require killing and restarting it, and you want its log
visible.

**Use `npm.cmd`, not `npm`.** In PowerShell the bare name resolves to
`npm.ps1`, and a default Windows execution policy refuses to load it:

```
npm : File C:\Program Files\nodejs\npm.ps1 cannot be loaded because running
scripts is disabled on this system.
```

`npm.cmd` is the same npm through the batch shim, which no policy governs. It
is the fix that needs no privilege and changes nothing outside this command.
The alternative, if you would rather type `npm`, is
`Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass` — but note that
this lasts only for the current window and is **not** inherited by the mock's
window, which is why the block below passes `-ExecutionPolicy Bypass` to it
explicitly.

```powershell
cd C:\Projects\Claude\WinCore\web
npm.cmd ci

# The Core stand-in, in a window of its own.
Start-Process powershell -ArgumentList '-NoExit','-ExecutionPolicy','Bypass','-Command',
  'cd C:\Projects\Claude\WinCore\web; npm.cmd run mock'

# The dashboard, here. Ctrl+C stops it.
  npm.cmd run dev
```

Then open <http://localhost:5173>.

`npm ci` reports two vulnerabilities. They are four dev-server advisories in
`vite` and `esbuild`, two of them Windows-only, with no fix on the 5.x line this
project pins — [KB-41](KNOWN_BUGS.md#kb-41) records them and the mitigation.
**Do not run `npm audit fix --force`**: npm's fix is vite 8.x against `^5.4.11`,
which would rewrite the build `autotest.sh` step 19 verifies. For this section,
do not pass `--host`, do not browse untrusted sites while the dev server runs,
and stop it afterwards.

The `allow-scripts` warning about `esbuild@0.21.5` is harmless. That postinstall
only verifies the platform binary, and `node_modules/@esbuild/win32-x64/` is
already installed as an optional dependency. If Vite ever does complain about a
missing esbuild binary, `npm.cmd approve-scripts --allow-scripts-pending`.

Do not use the `cd web && npm ci` and `npm run mock &` from a bash shell here.
PowerShell 5.1 has neither `&&` nor a trailing `&`, and both are parse errors
rather than quiet no-ops.

**`EADDRINUSE: address already in use :::8080`** means something already holds
the port — most often a `nexuscore.exe` left over from `smoke-test.sh` or an
earlier mock whose window was closed without stopping it. Node reports the
address as `:::8080` because it binds dual-stack IPv6; an IPv4-only listener on
8080 collides just the same. Find the owner by name, not just by pid:

```powershell
Get-NetTCPConnection -LocalPort 8080,5173 -State Listen -ErrorAction SilentlyContinue |
  Select-Object LocalPort, OwningProcess,
    @{n='Process'; e={ (Get-Process -Id $_.OwningProcess -ErrorAction SilentlyContinue).ProcessName }}
```

Then either stop it — `Stop-Process -Id <pid>` — or leave it alone and move the
mock, which is the better choice when the thing on 8080 is a Core you meant to
keep:

```powershell
# the mock's window
$env:PORT = '8090'; npm.cmd run mock

# the dashboard's window — Vite proxies to wherever you point it
$env:NEXUSCORE_CORE_URL = 'http://localhost:8090'; npm.cmd run dev
```

Both variables must be set in their own window: they are read by two different
processes, and `NEXUSCORE_CORE_URL` is what `vite.config.js` proxies `/api` and
`/healthz` to. Setting one without the other gives a dashboard that loads and
then fails every request, which looks like a broken build.

**A dead mock presents as a token failure, not as a dead mock.** This is the
trap worth knowing before it costs you an hour. If the mock exits on
`EADDRINUSE` and you carry on to the dashboard, Vite still proxies `/api` to
8080 — so the login form reaches whatever *else* holds that port, which has its
own admin token and refuses yours. `TokenGate.jsx` reports **"The Core rejected
that token"**, which is accurate and completely misleading: a Core did reject
it, just not the one you meant to run. Every token you try will fail, including
the right one.

Confirm the mock owns the port before touching the browser. It exits
immediately on a conflict, so a `npm.cmd run mock` that stays up and prints its
`listening on ... (token: ...)` line *is* the confirmation. Starting it in a
second window does not help: both instances fail against the same occupied
port.

To ask 8080 directly what it is, without the browser or the proxy in the way:

```powershell
Invoke-RestMethod http://localhost:8080/api/v1/modules -Headers @{ Authorization = 'Bearer dev-token' }
```

`echo`, `discord` and `obsidian` come back only from the mock. A `401` means
something else holds the port and wants a different token. Note that `/healthz`
answers `{status, uptime_sec}` from both the mock and a real Core — by design,
since the mock mirrors the Core — so it cannot tell them apart. `/api/v1/modules`
can.

If that call succeeds but the gate still refuses `dev-token`, the problem is not
a cached credential — the dashboard stores nothing, so a reload already clears
everything there is to clear. Look again at which process owns 8080.

Nothing in this repository listens on 8080 by default except a plain
`nexuscore.exe` (`NEXUSCORE_LISTEN_ADDR` defaults to `:8080`). `smoke-test.sh`
uses `:8099`, `windows_test.ps1` uses 8241/8242, `pg_test.sh` uses `:8231`, and
`docker-compose.dev.yml` exposes only 5432 — so a collision here is a Core
started by hand, or an application that has nothing to do with NexusCore.

On Linux or macOS the original still applies:

```bash
cd web && npm ci
npm run mock &
npm run dev
```

**What the mock gives you.** Three modules — `echo` running, `discord` stopped,
`obsidian` failed with `secrets backend unavailable` — one seeded secret whose
value must never be rendered, two seeded events, and a heartbeat event every
five seconds so the stream visibly moves.

**Checklist** — all fourteen, after any component change. The first nine run
against the mock as started above; the last five each need the mock restarted
with a switch, and are called out below.

```
[ ] Token gate: a wrong token is refused with a visible message, not a blank page
[ ] Token gate: the right token gets in, and a reload returns to the gate —
    the token is held in memory only and never written to browser storage
[ ] Module rail: every configured module is listed with its real status
[ ] Start/stop: the button acts, and the status changes without a manual reload
[ ] Event stream: events appear live, newest first, and do not duplicate
[ ] Event stream: kill the mock server — the UI says disconnected rather than
    silently freezing (KB-10 is the Core-side twin of this)
[ ] Event stream: restart it — the stream re-establishes, or the UI says it will not
[ ] Secrets: a value is never rendered, only its key (KB-26)
[ ] Empty states: with no modules and no events, the panels explain rather than
    showing an empty box                          [NEXUSCORE_MOCK_EMPTY=1]
[ ] Config panel: the running Core's settings are listed, and no secret value
    appears among them
[ ] Failure: a start that fails says so, and the rail does not show a status
    the Core never reported                       [NEXUSCORE_MOCK_FAIL=start]
[ ] Failure: the config panel explains a failed load rather than rendering a
    blank card                                    [NEXUSCORE_MOCK_FAIL=config]
[ ] Failure: "no secrets" and "could not load secrets" are visibly different
    states, not the same empty box                [NEXUSCORE_MOCK_FAIL=secrets]
[ ] Gate: with the mock stopped, the gate says it could not reach the Core —
    wording distinct from a rejected token        [mock not running]
```

**How to perform the awkward ones.**

- *Wrong token, then right token* — just reload. `AuthContext.jsx` keeps the
  token in React state and nowhere else ("Plan C constraint: no browser
  storage"), so every reload returns to the gate and you can retry as often as
  you like. **Do not go looking for site data to clear — there is none**, and an
  admin bearer token surviving a reload would be the defect, not the feature.
- *Start/stop* — `discord` starts stopped and `obsidian` is failed, so both
  buttons have something to act on. The rail must change without a reload.
- *Kill the mock* — Ctrl+C in its window, or close it. Watch the dashboard, do
  not reload it: the point is what an already-open page does.
- *Restart it* — `npm.cmd run mock` again in that window.
- *Secrets* — `discord.bot_token` is seeded with the value
  `seed-value-never-returned`. Search the rendered page and the network
  responses for that string; finding it anywhere is a KB-26 failure.
- *Empty states* — the mock seeds modules and events, so this check is
  unreachable by default. Start it with the seeds off:

  ```powershell
  $env:NEXUSCORE_MOCK_EMPTY = '1'; npm.cmd run mock
  ```

  Set it in the mock's own window — the variable has to reach `node`, and the
  dashboard's window is a different process.

  No modules, no secrets, no events, no heartbeat — a fresh Core, which is the
  state a developer otherwise never sees.

- *The four failure checks* — every route in the mock succeeds, so the last
  four are unreachable by default for the same reason empty states were.
  `NEXUSCORE_MOCK_FAIL` makes chosen routes answer 500:

  ```powershell
  $env:NEXUSCORE_MOCK_FAIL = 'start'; npm.cmd run mock
  ```

  Accepts a comma-separated list of `start`, `config`, `secrets`, `events`. A
  value it does not recognise makes the mock **exit 2 rather than start**: a
  typo that quietly failed nothing would let you tick a check you never
  performed, which is the failure this whole section keeps running into.

  Run them one at a time. `start` and `config` together tell you less than
  either alone, because a dashboard that renders one error well can hide
  another.

  The last check needs no switch — stop the mock entirely and try to log in.
  `TokenGate.jsx` distinguishes `UnauthorizedError` from everything else, so
  "Couldn't reach the Core" and "The Core rejected that token" are different
  messages. Only the second was ever exercised, and confusing the two is what
  cost a session to the port collision above.

The sixth is the one that matters most and is easiest to skip: a dashboard that
silently stops updating is worse than one that reports being down, because it
looks exactly like a quiet system.

### Run it once against a real Core

Everything above tests the dashboard against `web/mock/server.js`. **The mock is
a second, hand-maintained implementation of the Core's HTTP surface, and nothing
checks that the two agree.** If a route drifts, the dashboard passes all
fourteen checks and fails against the Core it ships with. The heartbeat defect
found on 2026-08-03 was that drift in miniature: harmless, and proof that
nobody was looking.

So the mock's convenience is also its limit — and the cure is to run the
checklist once against the real thing. A Core needs no database for this; the
default store is in-memory.

**Stop the mock first** — the Core wants the same port — and note the `cd`.
Every block above this one leaves you in `web\`, where `.\core\cmd\nexuscore`
does not exist and `.\bin\nexuscore.exe` resolves to `web\bin\`:

```powershell
cd C:\Projects\Claude\WinCore
go build -o bin\nexuscore.exe .\core\cmd\nexuscore

$env:NEXUSCORE_ADMIN_TOKEN    = 'manual-test-token'
$env:NEXUSCORE_WEBHOOK_SECRET = 'manual-test-secret'
$env:NEXUSCORE_MODULES        = 'echo'    # something to start and stop
$env:NEXUSCORE_RULES_ENABLED  = 'true'
.\bin\nexuscore.exe
```

`bin\` is gitignored and is the recommended output directory; `go build` creates
it. The Core listens on `:8080`, which is where `vite.config.js` already points,
so the dashboard needs no change — leave its window in `web\` running
`npm.cmd run dev`, and log in with `manual-test-token`.

Two windows in two directories is the whole trap here: the Core is run from the
repository root, Vite from `web\`.

**Which checks transfer, and which do not.** Checks 1–8 and 10 apply unchanged
and are the point of the exercise: they are the first evidence that the
dashboard works against Core rather than against a fixture. Checks 9 and 11–13
do not — `NEXUSCORE_MOCK_EMPTY` and `NEXUSCORE_MOCK_FAIL` are mock switches, and
a real Core has no equivalent. Check 14 does transfer: stop the Core and try to
log in.

Two differences to expect rather than report:

- **No heartbeat.** The mock ticks every five seconds; a real Core publishes
  only what actually happens. Start and stop `echo` to make events.
- **A real secret.** `PUT /api/v1/secrets/{key}` seeds one — the value must
  still never render, and now the encryption is real too.

**A production build is separately worth running:** `npm run build` (43 modules).
It catches import errors that `vite dev` tolerates. Note that `autotest.sh` step
19 already runs both `npm test` and `npm run build`, so a green suite has covered
that half — **the nine checks above are the entire value of this section**, and
none of them is reachable from a terminal.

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

---

## 8 — Driving the four stored components by hand

**Why this is here.** The rule engine, the scheduler, the task manager and the
workflow engine each have a harness that proves the component offline
(`rulescheck`, `schedulercheck`, `taskcheck`, `workflowcheck`, steps 11-16).
None of them shows you the thing an operator actually does: create the stored
row over HTTP against a real Core and watch it fire.

All four need `pgstore`, because all four store their configuration and
`memstore` starts empty at every boot — a `memstore` Core with the scheduler on
never fires anything. So §1 is the prerequisite for every one of them.

These moved here from `TESTING.md`, which had grown a second half that
duplicated `SETUP.md` and was superseded by `smoke-test.sh` and
`scenario-test.sh`. These four were the only part of it nothing else covered.

**Required:** §1 green, `NEXUSCORE_DATABASE_URL` set, and the matching
`NEXUSCORE_*_ENABLED` flag for whichever one you are exercising.

### 8.1 Rule engine, by hand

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

### 8.2 Scheduler, by hand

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

### 8.3 Task manager, by hand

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

### 8.4 Workflows, by hand

## Results on record

| § | Run | Host | Outcome |
| --- | --- | --- | --- |
| 4 | 2026-08-03 | Windows, `autotest.sh` under Git Bash | **PASS, live.** All three live halves contacted the real service. Discord: Gateway open with the Message Content intent enabled in the portal, message delivered to the channel. Telegram: polling healthy, message delivered to the chat. AI: local Ollama `llama3.2:latest` at `http://localhost:11434/v1` answered. Both messages were confirmed by eye in the client, which is the half `live send:` cannot report. |
| 5 | 2026-08-03 | Windows, Chrome, `web/mock/server.js` | **PASS, 9 of 9.** Including the two that matter most: killing the mock produced "unreachable" rather than a silent freeze, and restarting it re-established the stream. Empty states pass under `NEXUSCORE_MOCK_EMPTY=1` — the panels explain themselves rather than showing empty boxes. Check 2 was recorded as a failure and was not one; the checklist was wrong, see [KB-42](KNOWN_BUGS.md#kb-42). No component defect was found. |

**Five of the seven are now on record.** §1, §2 and §3 were run on 2026-07-31
and 2026-08-02 (see the *Verified by* column in
[KNOWN_BUGS.md](KNOWN_BUGS.md) for KB-16, KB-32 and KB-7). §6 and §7 remain,
and both need PostgreSQL — §2's compose file is the cheapest way to get it.

**§5 note — the mock's heartbeat ignores module status.** Stopping `echo` in the
rail does not stop `module.echo.tick` arriving every five seconds, because
`web/mock/server.js` publishes it from an unconditional `setInterval` that never
consults the module map. The rail and the stream are both behaving correctly;
the mock is the thing being inconsistent. Do not read it as a start/stop
failure.

**What §4 still does not cover, after that run.**

- **The inbound half of Discord and Telegram.** Both harnesses open a
  connection, report health, and send. Neither waits for a message to arrive,
  so `onMessage` and the Telegram polling handler have never been observed
  turning a real inbound message into a bus event. That is a gap in the
  harness, not in the credentials — see `ROADMAP.md`.
- **`NEXUSCORE_DISCORD_INBOUND=false`.** The send-only path is covered by unit
  tests in `modules/discord`, not by a live run. The run on record used the
  default, with the privileged intent enabled.
- **A paid AI provider.** Ollama is free and local, so nothing about billing,
  rate limits, or a provider's error shapes was exercised. KB-28 stays open on
  reasoning alone.

## When you have run these

Update the *Verified by* column in `KNOWN_BUGS.md` for anything they cover, and
say which host it was verified on — "Windows 11, 2026-07-31" ages honestly in a
way that "verified" does not.

Anything still unverified after all seven stays unverified in writing. That is
the whole discipline: [FIXING.md §4](FIXING.md) exists so that a blocked session
produces *the fix, the test file, the instructions, and an explicit statement
that it is unverified* — never a claim that something was checked when it was
reasoned about instead.
