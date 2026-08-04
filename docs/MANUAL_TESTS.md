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
covered.** A change to any of the eight — `ConfigPanel.jsx`, `EmptyState.jsx`,
`EventStream.jsx`, `ModuleControls.jsx`, `ModuleRail.jsx`, `SecretsPanel.jsx`,
`StatusBar.jsx`, `TokenGate.jsx` — is unverified by anything automated.

**Required:** Node 18+, a browser, ports 8080, 8090 and 5173 free. Part A needs
no Core and no database. Part B needs a built Core and still no database.

### Three windows, and what belongs in each

Every confusing result in this section comes from losing track of which server
answered. Fix the ports once and the ambiguity goes away — **the mock is always
8080, the Core is always 8090**, and both can run at the same time.

| | **M** — mock | **V** — dashboard | **C** — Core |
| --- | --- | --- | --- |
| Directory | `C:\Projects\Claude\WinCore\web` | `C:\Projects\Claude\WinCore\web` | `C:\Projects\Claude\WinCore` |
| Command | `npm.cmd run mock` | `npm.cmd run dev` | `.\bin\nexuscore.exe` |
| Port | 8080 | 5173 | 8090 |
| Token | `dev-token` | — | `manual-test-token` |
| Process | `node.exe` | `node.exe` | `nexuscore.exe` |
| `GET /api/v1/modules` | three: `echo`, `discord`, `obsidian` | — | one: `echo` |
| Event stream | a tick every 5s while `echo` runs | — | silent until something happens |

Window **V** points at one of them at a time: 8080 by default, 8090 when
`NEXUSCORE_CORE_URL` says so. It reads that at startup, so switching targets
means restarting **V**, not reloading the browser.

**The module count is the quickest tell and needs no token to interpret.**
Three modules is the mock, one is the Core. A `401` here almost always means the
right token aimed at the wrong port.

### Part A — against the mock

**1. Install, in window V.** Use `npm.cmd`, not `npm`: in PowerShell the bare
name resolves to `npm.ps1`, which a default execution policy refuses to load
(`running scripts is disabled on this system`). The `.cmd` shim is the same npm
and no policy governs it.

```powershell
cd C:\Projects\Claude\WinCore\web
npm.cmd ci
```

Two warnings are expected. `npm ci` reports two vulnerabilities — four
dev-server advisories in `vite` and `esbuild`, recorded with their mitigation in
[KB-41](KNOWN_BUGS.md#kb-41). **Do not run `npm audit fix --force`**; it would
take vite from 5.x to 8.x and rewrite the build `autotest.sh` step 19 verifies.
The `allow-scripts` warning about `esbuild@0.21.5` is harmless — that postinstall
only verifies a platform binary that is already installed.

**2. Clear a stale token, in window V.** The mock reads
`NEXUSCORE_ADMIN_TOKEN || 'dev-token'`, and §4 and the smoke test both leave that
variable set. Window M inherits it if you spawn M from V.

```powershell
Remove-Item env:NEXUSCORE_ADMIN_TOKEN -ErrorAction SilentlyContinue
```

**3. Start the mock in its own window M.** Not in the background: two checks
require killing and restarting it, and you want its log visible.

```powershell
Start-Process powershell -ArgumentList '-NoExit','-ExecutionPolicy','Bypass','-Command',
  'cd C:\Projects\Claude\WinCore\web; npm.cmd run mock'
```

**4. Read M's first line.** It prints both facts you need — that it bound the
port, and which token it took:

```
mock NexusCore Core listening on http://localhost:8080 (token: dev-token)
```

**If that line is absent the mock is not running**, and nothing you type at the
gate can work. Do not continue; see *Troubleshooting*.

**5. Start the dashboard in window V**, then open <http://localhost:5173> and
log in with the token from step 4.

```powershell
npm.cmd run dev
```

On Linux or macOS, steps 3 and 5 are `npm run mock &` and `npm run dev`.
PowerShell 5.1 has neither `&&` nor a trailing `&` — both are parse errors, not
quiet no-ops — which is why the Windows path uses `Start-Process`.

**What the mock gives you.** Three modules — `echo` running, `discord` stopped,
`obsidian` failed with `secrets backend unavailable` — one seeded secret whose
value must never be rendered, two seeded events, and a tick every five seconds
while `echo` is running.

### The checklist

All fourteen, after any component change. Checks 1–8 and 10 run against the mock
as started above. Checks 9 and 11–13 each need M restarted with a switch; 14
needs M stopped.

```
[ ] Token gate: a wrong token is refused with a visible message, not a blank page
[ ] Token gate: the right token gets in, and a reload returns to the gate —
    the token is held in memory only and never written to browser storage
[ ] Module rail: every configured module is listed with its real status
[ ] Start/stop: the button acts, and the status changes without a manual reload
[ ] Event stream: events appear live, newest first, and do not duplicate
[ ] Event stream: kill the mock — the UI says disconnected rather than silently
    freezing (KB-10 is the Core-side twin of this)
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

**Check 6 is the one that matters most and is easiest to skip.** A dashboard
that silently stops updating is worse than one that reports being down, because
it looks exactly like a quiet system.

### Performing the awkward checks

- **2 — wrong token, then right token.** Just reload. `AuthContext.jsx` keeps the
  token in React state and nowhere else ("Plan C constraint: no browser
  storage"), so every reload returns to the gate. **Do not go looking for site
  data to clear — there is none**, and an admin bearer token surviving a reload
  would be the defect, not the feature ([KB-42](KNOWN_BUGS.md#kb-42)).
- **4 — start/stop.** `discord` starts stopped and `obsidian` failed, so both
  buttons have something to act on. The rail must change without a reload.
- **6 — kill the mock.** Ctrl+C in window M. Watch the dashboard; do *not*
  reload it. The point is what an already-open page does.
- **7 — restart it.** `npm.cmd run mock` again in M.
- **8 — secrets.** `discord.bot_token` is seeded with the value
  `seed-value-never-returned`. Search the rendered page and the network
  responses for that string; finding it anywhere is a KB-26 failure.
- **9, 11, 12, 13 — the switches.** The mock seeds data and every route
  succeeds, so these five states are unreachable by default. Restart M with one
  switch at a time:

  ```powershell
  $env:NEXUSCORE_MOCK_EMPTY = '1'; npm.cmd run mock       # check 9
  $env:NEXUSCORE_MOCK_FAIL  = 'start'; npm.cmd run mock   # check 11
  $env:NEXUSCORE_MOCK_FAIL  = 'config'; npm.cmd run mock  # check 12
  $env:NEXUSCORE_MOCK_FAIL  = 'secrets'; npm.cmd run mock # check 13
  ```

  Set them in **window M** — the variable has to reach `node`, and V is a
  different process. `NEXUSCORE_MOCK_FAIL` accepts a comma-separated list of
  `start`, `config`, `secrets`, `events`, but run them one at a time: a
  dashboard that renders one error well can hide another. A value it does not
  recognise makes the mock **exit 2 rather than start**, because a typo that
  quietly failed nothing would let you tick a check you never performed.
- **14 — Core unreachable.** No switch. Stop M entirely and try to log in.
  `TokenGate.jsx` distinguishes `UnauthorizedError` from everything else, so
  "Couldn't reach the Core" and "The Core rejected that token" must read
  differently. Only the second was ever exercised before 2026-08-03, and
  confusing the two is exactly what a port collision produces.

### Part B — against a real Core

Part A tests the dashboard against `web/mock/server.js`. **The mock is a second,
hand-maintained implementation of the Core's HTTP surface, and nothing checks
that the two agree.** If a route drifts, the dashboard passes all fourteen
checks and fails against the Core it ships with. The heartbeat defect found on
2026-08-03 was that drift in miniature: harmless, and proof nobody was looking.

Leave M and V running. The Core gets its own port, so nothing has to be stopped.

**1. Build, in window C.** Note the directory: every block in Part A leaves you
in `web\`, where `.\core\cmd\nexuscore` does not exist and `.\bin\nexuscore.exe`
would resolve to `web\bin\`.

**Stop the Core before rebuilding it.** Windows locks a running executable, so
`go build -o bin\nexuscore.exe` fails with "the process cannot access the file
because it is being used by another process" while window A holds it. The build
error is easy to miss, and the symptom is a Core that keeps running the old
binary and does not do what you just changed.

```powershell
cd C:\Projects\Claude\WinCore
go build -o bin\nexuscore.exe .\core\cmd\nexuscore
go build -o bin\ping.exe      .\modules\ping
go build -o bin\notepadpp.exe .\modules\notepadpp
go build -o bin\discord.exe   .\modules\discord
mkdir C:\Projects\Claude\WinCore\tmp-watch -Force
```

`bin\` is gitignored and is the recommended output directory; `go build` creates
it. `.exe` is not optional — Go's spawner needs the real extension.

**2. Start the Core, in window A**, with enough modules that the rail has
something to show. `NEXUSCORE_MODULES=echo` gives a one-row rail, which cannot
test a rail:

```powershell
$env:NEXUSCORE_LISTEN_ADDR              = ':8090'
$env:NEXUSCORE_ADMIN_TOKEN              = 'manual-test-token'
$env:NEXUSCORE_WEBHOOK_SECRET           = 'manual-test-secret'
$env:NEXUSCORE_RULES_ENABLED            = 'true'
$env:NEXUSCORE_MODULES                  = 'echo,ping,notepadpp,discord'
$env:NEXUSCORE_MODULE_PING_COMMAND      = '.\bin\ping.exe'
$env:NEXUSCORE_MODULE_NOTEPADPP_COMMAND = '.\bin\notepadpp.exe'
$env:NEXUSCORE_MODULE_DISCORD_COMMAND   = '.\bin\discord.exe'
$env:NEXUSCORE_NOTEPADPP_FOLDER_PATH    = 'C:\Projects\Claude\WinCore\tmp-watch'
.\bin\nexuscore.exe
```

What each one is for, because "start and stop `echo`" is a poor test of anything:

| Module | In the rail | What it gives you |
| --- | --- | --- |
| `echo` | running | In-process. Republishes what it receives under `echo.<topic>`, so it turns one webhook into two events and shows the bus round-trip. Publishes nothing on its own. |
| `ping` | running | Out-of-process. Publishes `module.ping.started` once at startup — the only module that announces itself, and the reason `module.<id>.*` is the module's namespace ([KB-43](KNOWN_BUGS.md#kb-43)). |
| `notepadpp` | running | Out-of-process, watches `tmp-watch`. **Save a file into that folder and `module.notepadpp.file_changed` arrives in the dashboard live** — filesystem to module process to gRPC to the bus to SSE to React, end to end, in a browser. |
| `discord` | **failed** | Starts with no valid token and fails cleanly, giving the rail a failed module with a real error — the state the mock fakes with `obsidian`. |

Stopping and starting any of them publishes `core.module.started`/`.stopped`,
so the rail and the stream can be checked against each other.

**1b. Give the rail more than one row.** `echo` alone is a poor subject: it is
in-process, it publishes only what it receives, and it announces nothing about
itself, so a rail with one row cannot show much and start/stop produces only the
`core.module.*` event Core writes. Three more modules need no credentials at
all, and two of them turn an ordinary file save into a live event — which is the
only way to see the stream move without touching the browser or a terminal.

```powershell
go build -o bin\ping.exe       .\modules\ping
go build -o bin\notepadpp.exe  .\modules\notepadpp
go build -o bin\obsidian.exe   .\modules\obsidian

$watch = "$env:TEMP\nexuscore-manual"
New-Item -ItemType Directory -Force -Path "$watch\notes", "$watch\vault" | Out-Null

$env:NEXUSCORE_MODULES = 'echo,ping,notepadpp,obsidian'
$env:NEXUSCORE_MODULE_PING_COMMAND      = '.\bin\ping.exe'
$env:NEXUSCORE_MODULE_NOTEPADPP_COMMAND = '.\bin\notepadpp.exe'
$env:NEXUSCORE_MODULE_OBSIDIAN_COMMAND  = '.\bin\obsidian.exe'
$env:NEXUSCORE_NOTEPADPP_FOLDER_PATH    = "$watch\notes"
$env:NEXUSCORE_OBSIDIAN_VAULT_PATH      = "$watch\vault"
.\bin\nexuscore.exe
```

The per-module pattern is `NEXUSCORE_MODULE_<NAME>_COMMAND` for a binary Core
spawns, or `_ADDR` for one you run yourself. The watched paths are read by the
modules, but set on **Core** — `grpcmodule` spawns each module with
`os.Environ()`, so they inherit window C's environment. Both paths must exist
and be writable or those modules fail `Start`, which is their `no-config` check
working rather than a fault.

What each is good for here:

| Module | Why it is worth attaching |
| --- | --- |
| `ping` | Publishes `module.ping.started` **every time it starts**. The only module that makes the rail's start button produce a module-sourced event, so it distinguishes "Core recorded my action" (`core.module.started`) from "the module says it is up". |
| `notepadpp` | Watches a folder. Save a file in `$watch\notes` and `module.notepadpp.file_changed` appears in the stream within a second. |
| `obsidian` | Same, over `$watch\vault`, publishing `module.obsidian.note_changed`. |
| `echo` | Republishes anything it receives under `echo.<topic>`, so it doubles every event above and shows the bus round-trip. |

**Save a file in one of those folders with the dashboard open.** That is the
strongest form of check 5 available: an event created entirely outside the
browser, outside Core's own API, arriving live. Nothing in Part A can do that —
the mock's events all originate inside the mock.

**3. Read the startup log** for which store you got. With
`NEXUSCORE_DATABASE_URL` unset the Core uses `memstore` and needs no database.
If §1, §2, §6 or §7 ran in that window the variable is still set and the log
says `using pgstore (PostgreSQL)` instead. Either is fine — the dashboard cannot
tell — but read the line rather than assuming.

**4. Repoint the dashboard, in window V.** Ctrl+C first; Vite reads its proxy
target at startup.

```powershell
$env:NEXUSCORE_CORE_URL = 'http://localhost:8090'
npm.cmd run dev
```

**5. Reload <http://localhost:5173>** and log in with `manual-test-token`. The
rail should now show one module. That change is your evidence the dashboard is
reading a real Core.

**6. Seed a secret** so check 8 has something to hide — and this time the
encryption is real:

```powershell
$h = @{ Authorization = 'Bearer manual-test-token' }
Invoke-RestMethod -Method Put "http://localhost:8090/api/v1/secrets/discord.bot_token" `
  -Headers $h -ContentType 'application/json' -Body '{"value":"real-value-never-returned"}'
```

**7. Generate events.** A real
Core publishes only what happens, there is no heartbeat, and an empty stream
panel is the correct rendering of an idle Core.

Start and stop publish `core.module.started` / `core.module.stopped`, source
`core` — on both the Core and the mock, since [KB-43](KNOWN_BUGS.md#kb-43):

```powershell
Invoke-RestMethod -Method Post "http://localhost:8090/api/v1/modules/echo/stop"  -Headers $h
Invoke-RestMethod -Method Post "http://localhost:8090/api/v1/modules/echo/start" -Headers $h
```

The webhook route exercises more of the system, and is worth doing as well:
`echo` is subscribed to it, so one request produces two events —
`webhook.manual`, then `echo.webhook.manual` — showing the bus round-trip in the
panel rather than a single write:

```powershell
$secret = 'manual-test-secret'      # NEXUSCORE_WEBHOOK_SECRET
$body   = '{"hello":"world"}'
$hmac   = [System.Security.Cryptography.HMACSHA256]::new([Text.Encoding]::UTF8.GetBytes($secret))
$sig    = ([BitConverter]::ToString($hmac.ComputeHash([Text.Encoding]::UTF8.GetBytes($body))) -replace '-').ToLower()

Invoke-RestMethod -Method Post "http://localhost:8090/api/v1/webhooks/manual" `
  -Headers @{ Authorization = 'Bearer manual-test-token'; 'X-NexusCore-Signature' = $sig } `
  -ContentType 'application/json' -Body $body
```

The signature is HMAC-SHA256 of the raw body, hex, keyed with
`NEXUSCORE_WEBHOOK_SECRET`. The route also requires the admin token — that is
[KB-12](KNOWN_BUGS.md#kb-12), still open.

**An open stream logs nothing.** `withLogging` records a request after the
handler returns, and an SSE connection does not return while it is open, so
`GET /api/v1/events/stream` never appears in the Core's log until it closes. Its
absence is not evidence of a problem. The `GET /api/v1/modules` line every five
seconds is what tells you the dashboard is connected. To watch the stream
directly:

```powershell
curl.exe -N -H "Authorization: Bearer manual-test-token" http://localhost:8090/api/v1/events/stream
```

**Which checks transfer.** 1–8, 10 and 14 apply unchanged and are the point of
the exercise. Checks 9 and 11–13 do not: `NEXUSCORE_MOCK_EMPTY` and
`NEXUSCORE_MOCK_FAIL` are mock switches with no Core equivalent. For 14, stop
the Core rather than the mock.

### Troubleshooting

**`EADDRINUSE` / `bind: Only one usage of each socket address`.** Something holds
the port. Find it by name:

```powershell
Get-NetTCPConnection -LocalPort 8080,8090,5173 -State Listen -ErrorAction SilentlyContinue |
  Select-Object LocalPort, OwningProcess,
    @{n='Process'; e={ (Get-Process -Id $_.OwningProcess -ErrorAction SilentlyContinue).ProcessName }}
```

`node.exe` is a mock or Vite; `nexuscore.exe` is a Core. Stop it with
`Stop-Process -Id <pid>`, or move whichever server you are starting. Nothing in
this repository uses 8080 by default except a plain `nexuscore.exe`
(`NEXUSCORE_LISTEN_ADDR` defaults to `:8080`) — `smoke-test.sh` uses `:8099`,
`windows_test.ps1` 8241/8242, `pg_test.sh` `:8231`, and
`docker-compose.dev.yml` exposes only 5432. **The Core reports a taken port about
six seconds after its last startup line** (observed twice, 2026-08-03); the
pause is elsewhere in startup, and is not a hang.

**Every token is rejected at the gate.** Almost always the right token at the
wrong server, and a dead mock is the usual cause: if M exited on `EADDRINUSE`,
V still proxies to 8080, so the login form reaches whatever else holds that port
and `TokenGate.jsx` reports "The Core rejected that token" — accurate and
completely misleading. Ask the port directly, without the browser or proxy:

```powershell
Invoke-RestMethod http://localhost:8080/api/v1/modules -Headers @{ Authorization = 'Bearer dev-token' }
```

Three modules means the mock is healthy and the token is right. `/healthz`
cannot help here: it answers `{status, uptime_sec}` from both the mock and a
real Core, by design.

**The dashboard loads but every request fails.** V is proxying somewhere nothing
is listening — usually `NEXUSCORE_CORE_URL` set without restarting V, or set in
the wrong window.

**Opening the Core in a browser returns `{"error":"unauthorized"}`.** That is the
Core working. Every route but `/healthz` requires `Authorization: Bearer`, and an
address bar sends no header. To check a Core is up without a token, use
`http://localhost:8090/healthz` — it answers `{"status":"ok","uptime_sec":N}`.

**Running the Core on 8080 instead of 8090** is fine if you do not need the mock
at the same time: stop M, and skip Part B step 3, because V already proxies to
8080 by default.

**Only `echo` appears in the rail.** Correct against a real Core:
`NEXUSCORE_MODULES=echo` registers exactly one. Three modules is the mock.

### What `autotest.sh` already covers

Step 19 runs `npm test` and `npm run build`, so the unit tests and the
production build — which catches import errors `vite dev` tolerates — are
covered by a green suite. **The fourteen checks above are the entire value of
this section**, and none of them is reachable from a terminal.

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

Two things decide every address below, and only one of them is obvious.

**Pick ports nothing else holds.** 5433 is what the PostgreSQL installer falls
back to when 5432 is taken, so on a machine that satisfied §1 with a native
install, a container published on 5433 will collide with it and the harness will
read the wrong server. 5443/5444 are used below for that reason.

**Do not put `127.0.0.1` in the two `export` lines.** `CREATE SUBSCRIPTION` is
executed by node B's *PostgreSQL server*, which resolves the publisher's address
inside its own container — where `127.0.0.1` is that container and the host's
published ports do not exist. The address has to work from the host, because
Core and `synccheck` connect from there, *and* from inside the other container.
Under Docker Desktop `host.docker.internal` is the one name that does both; on
Linux add `--add-host=host.docker.internal:host-gateway` to each `docker run`.
This cost a run — [KB-44](KNOWN_BUGS.md#kb-44).

```bash
docker rm -f pg-a pg-b 2>/dev/null
docker run -d --name pg-a -e POSTGRES_PASSWORD=x -p 5443:5432 postgres:16 -c wal_level=logical
docker run -d --name pg-b -e POSTGRES_PASSWORD=x -p 5444:5432 postgres:16 -c wal_level=logical
sleep 5
for c in pg-a pg-b; do
  for f in deploy/migrations/*.sql; do
    docker exec -i "$c" psql -U postgres -d postgres -v ON_ERROR_STOP=1 < "$f" || break
  done
done
export NEXUSCORE_SYNC_TEST_DB_A='postgres://postgres:x@host.docker.internal:5443/postgres?sslmode=disable'
export NEXUSCORE_SYNC_TEST_DB_B='postgres://postgres:x@host.docker.internal:5444/postgres?sslmode=disable'
```

`docker rm -f` first: the containers survive a failed run, and `docker run`
against a name already taken fails while leaving the *old* container up, so a
second attempt silently tests whatever the first one built. Migrations go in
through `docker exec` rather than a host `psql` because that reaches the
container even when something else holds the port, and because it connects over
the container's socket, where the image's `pg_hba.conf` trusts local
connections — no password, and no argument mangling from a host shell.

**Confirm before running.** Both databases must answer `logical` and report the
same table count, and node B's container must be able to reach node A:

```bash
for c in pg-a pg-b; do
  docker exec "$c" psql -U postgres -tAc "SHOW wal_level"
  docker exec "$c" psql -U postgres -tAc \
    "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'"
done
docker exec pg-b psql "$NEXUSCORE_SYNC_TEST_DB_A" -tAc "select 1"
```

The last line is the one worth keeping. It asks node B's container exactly the
question `CREATE SUBSCRIPTION` will ask it, and a `1` means the address is right
from the only place whose opinion counts.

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

**Reading a peer failure.** Node B is started with two peers on purpose. One is
node A; the other is `host=127.0.0.1 port=1`, unreachable by construction, and
it buys two assertions from one process — an unreachable peer must not stop the
reachable one, and its password must not reach the log. **Seeing it named in an
error is the harness working, not a fault.** When both peers fail, the two
errors are distinguishable by who produced them:

| Error text | Who reported it | Means |
| --- | --- | --- |
| `dial tcp …: connectex:` / `dial tcp …: connection refused` | Core's own dialer, in Go | Core cannot reach the address from the host. |
| `pq: could not connect to the publisher` | **PostgreSQL**, through Core | Core reached the database fine; the *database* could not reach the publisher. An address that is correct from the host and wrong from inside the container looks exactly like this. |

`no peer line: no log line containing "sync peer" within 30s` is the symptom of
the second: the subscription was never created, so the line that reports one
never came.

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

## Results on record

| § | Run | Host | Outcome |
| --- | --- | --- | --- |
| 4 | 2026-08-03 | Windows, `autotest.sh` under Git Bash | **PASS, live.** All three live halves contacted the real service. Discord: Gateway open with the Message Content intent enabled in the portal, message delivered to the channel. Telegram: polling healthy, message delivered to the chat. AI: local Ollama `llama3.2:latest` at `http://localhost:11434/v1` answered. Both messages were confirmed by eye in the client, which is the half `live send:` cannot report. |
| 5 Part A | 2026-08-03 | Windows, Chrome, `web/mock/server.js` | **PASS on the 9 checks that existed then.** Including the two that matter most: killing the mock produced "unreachable" rather than a silent freeze, and restarting it re-established the stream. Empty states pass under `NEXUSCORE_MOCK_EMPTY=1`. Check 2 was recorded as a failure and was not one; the checklist was wrong, see [KB-42](KNOWN_BUGS.md#kb-42). No component defect was found. **The run showed the section was too small**: five checks were added afterwards (config panel, three failure paths, Core unreachable) and none has been run. |
| 5 Part B | 2026-08-04 | Windows, Chrome, real Core on `:8090`, pgstore, keyring | **Partial — and it earned its keep.** The dashboard authenticated against a real Core, the module rail showed the Core's one module, and the event stream delivered two live events from the webhook route. **It also found [KB-43](KNOWN_BUGS.md#kb-43) within minutes**: the mock published module lifecycle events on a topic only a module may use, and the Core published none at all. Both sides now publish `core.module.started`/`.stopped`; `autotest.sh` is 24/24 with the fix. Checks 1–4, 6–8, 10 and 14 against the real Core are still to run. |
| 6 | 2026-08-04 | Windows, Git Bash, two `postgres:16` containers | **PASS, 13/13.** The offline half passed first try. The two-node half failed twice before it ran, both times on the environment and neither time on Core: this section's own ports collided with the native PostgreSQL left from §1, and its `127.0.0.1` peer address could not be resolved by the process that actually resolves it — node B's PostgreSQL, inside its container. That is [KB-44](KNOWN_BUGS.md#kb-44), and the setup above now says so. **Once the address was right, all thirteen passed, including the three that carry the weight**: `filtered`, `local-only` and `aggregate`. A sync that copied everything would have passed `replicates` and failed those, which is why they are separate lines. No component defect was found. |

**Six of the seven are now on record.** §1, §2 and §3 were run on 2026-07-31
and 2026-08-02 (see the *Verified by* column in
[KNOWN_BUGS.md](KNOWN_BUGS.md) for KB-16, KB-32 and KB-7). Only §7 remains. It
needs PostgreSQL — §2's compose file is the cheapest way to get it, and the two
containers §6 leaves running will also do.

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
