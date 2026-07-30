# RUNBOOK — operating NexusCore as it stands today

> **Superseded.** Operations content now lives in `docs/OPERATIONS.md`; the §4 traps and the §8 defect table now live in `docs/KNOWN_BUGS.md`. Kept for history; not maintained.

What the running system actually does, how to see it, and what to do when it
goes wrong. Scope is what is **merged**: Core, the module contract, and the six
modules (`echo`, `discord`, `telegram`, `ai`, `obsidian`, `notepadpp`). Nothing
here is about Parts I–N.

Everything below was reproduced against a Core running Plans A–G. Plan H's
`notepadpp` is the Obsidian module under another name and another folder, so it
behaves identically everywhere this file names Obsidian — including §4.1, which
is the one to read before restarting it.

The other documents, so you land in the right one:

| Document | Holds |
| --- | --- |
| `RUNBOOK.md` (this file) | how it behaves, breaks, and is fixed or replaced |
| `mention.md` | what each merged plan added, and how to build/run it |
| `TESTING.md` | how to test it — automated suite and manual guide |
| `AUDIT.md` | design findings and duplication, with reproductions |
| `PLAN_BDEFGH_MERGE.md` / `PLAN_C_MERGE.md` | what the next plan should act on |

Everything marked **verified** below was reproduced against a running Core while
writing this file. Everything else is read from the code and marked as such.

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

Order in `core/cmd/nexuscore/main.go`: config → store → bus → secrets probe →
module *registration* → signal handler → `StartAll` → **then** the HTTP
listener. The listener is last, which is why a slow module delays the port
opening (`AUDIT.md` B-3).

**Fatal — Core exits 1 and prints `nexuscore: fatal`** (all verified):

| Cause | Error you get |
| --- | --- |
| `NEXUSCORE_ADMIN_TOKEN` or `NEXUSCORE_WEBHOOK_SECRET` unset | `config: config: NEXUSCORE_ADMIN_TOKEN is required but not set` |
| A module listed twice in `NEXUSCORE_MODULES` | `config: config: NEXUSCORE_MODULES lists "echo" more than once` |
| A module in the list that is not built in and has neither `_COMMAND` nor `_ADDR` | `module "nosuch" is not built into Core: set NEXUSCORE_MODULE_NOSUCH_COMMAND …` |
| `_COMMAND`/`_ADDR` set for `echo` (built in) | `module "echo" is built into Core, so it takes no NEXUSCORE_MODULE_ECHO_COMMAND or _ADDR` |
| `NEXUSCORE_DATABASE_URL` set and unreachable | `connecting to NEXUSCORE_DATABASE_URL (did you run deploy/migrations/0001_init.sql …)` |
| The listen address is taken | `http server: listen tcp 127.0.0.1:8080: bind: address already in use` |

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
exits 1 leaving them running. See §4.2.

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
echo hello > "$NEXUSCORE_OBSIDIAN_VAULT_PATH/liveness.md"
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
`module.ai.completion_request` (§5).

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

## 4. The five traps that will cost you an hour

All five are verified, not theoretical.

### 4.1 Starting a module that is already running wedges it permanently

`Manager.Stop` guards on status; `Manager.Start` does not (`AUDIT.md` A-2). What
happens on `POST /api/v1/modules/obsidian/start` while it is running:

1. The Proxy stands up a *second* CoreService listener and spawns a *second*
   module process, overwriting its references to the first.
2. The new process cannot bind the module port, or the running module answers
   `already started`, so `Start` fails and the unwind kills the **second**
   process — leaking the first listener.
3. Core marks the module **`failed`** while the original process is still
   running and still working. Verified: notes kept producing `note_changed`
   events with the module reported as `failed`.
4. `POST …/stop` now returns `200 {"status":"stopped"}` and **does nothing** —
   `Manager.Stop` no-ops because the status is `failed`, not `running`. The
   process keeps running.
5. `POST …/start` keeps failing with `already started`.

**There is no recovery through the API.** Restart Core, and kill the orphan if
Core did not stop it (§4.2). **Rule: never `start` a module that is not
`stopped` or `failed`. Check `/api/v1/modules` first.**

### 4.2 Orphaned module processes

Spawned modules are ordinary child processes with no process-group kill and no
parent-death signal. They survive:

- `kill -9` on Core (verified — the module process is still there afterwards);
- Core exiting because the HTTP port was taken (verified — `StopAll` is skipped
  on that path);
- the wedged-module case in §4.1.

An orphan keeps its port, keeps watching/polling, and fails every publish once
Core's CoreService is gone. Nothing warns you.

```bash
pgrep -laf 'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'   # find them
pkill -f bin/obsidian                                  # clear them
```

```powershell
# Windows Core
Get-Process obsidian, notepadpp, ai, discord, telegram -ErrorAction SilentlyContinue
Stop-Process -Name notepadpp -Force
```

Windows makes this more likely, not less: there is no `SIGTERM`, so Core unwinds
only on a console `Ctrl+C` (which `signal.NotifyContext` receives as
`os.Interrupt`). Ending it from Task Manager, closing the console window, or
`taskkill /F` is the `kill -9` case every time — the modules stay.

Always check this before blaming a module that "will not start" — a stale
process holding a **pinned** `_ADDR` makes the new one fail to listen. (A module
Core spawned on an ephemeral port does not collide; Core picks a new port each
run.)

### 4.3 A single open SSE client holds shutdown for the full 10 seconds

`Shutdown` waits for active connections, and `GET /api/v1/events/stream` is a
connection that never ends on its own. Measured: **10s** with one browser tab or
`curl -N` attached, versus immediate without.

The 10s budget is shared: `httpServer.Shutdown` first, `modules.StopAll` second.
When the stream eats all of it, `StopAll` runs with an already-expired context,
so each module's graceful `Stop` RPC fails immediately and the Proxy falls
through to `SIGINT`, then `SIGKILL` after 3s. Modules do die — they just do not
get to unwind. For the Obsidian module that can leave a
`.nexuscore-obsidian-*.tmp` file in the vault (harmless, hidden, and never shown
by Obsidian; delete it), and the same for `.nexuscore-notepadpp-*.tmp` in the
Notepad++ module's folder.

**Close the dashboard before a planned restart** if you want clean module
shutdowns.

### 4.4 `echo` doubles everything in the store

`echomodule` subscribes to `*` and republishes every event as `echo.<topic>`
(skipping its own, so it does not loop). With `echo` in `NEXUSCORE_MODULES`,
your event count — and `memstore`'s memory — grows at twice the rate, and
`/api/v1/events?limit=20` is half echoes. Verified. It is the default module
list. Drop it from `NEXUSCORE_MODULES` on anything real.

### 4.5 The bus drops at 64 events per subscriber, silently

`eventbus.New(0)` gives every subscriber a 64-event buffer and **drops rather
than blocks** when it is full — per subscriber, with no error to the publisher
and no log line. Each SSE client is one subscriber; each out-of-process module's
`SubscribeEvents` is one.

It stops being theoretical the moment something bursts: restoring a vault from
backup, a sync client rewriting a folder, a chatty channel. The Obsidian module
coalesces per path, which does not help when the paths are all different.

There is no metric for drops. If events are "missing", this is the first
suspect.

---

## 5. Nothing in a running system can trigger the AI, Obsidian or Notepad++ inbound half

`CoreService.PublishEvent` enforces that a module may only publish into its own
`module.<its id>.` namespace, and the only HTTP publish route is
`POST /api/v1/webhooks/{source}`, hard-wired to `webhook.<source>`. Consuming is
unrestricted; publishing is not.

Consequence: **no module and no API caller can publish
`module.ai.completion_request`, `module.obsidian.write_request` or
`module.notepadpp.write_request`.** All three loops are proven by their check
harnesses (which publish from inside Core) and none is reachable in a
deployment. If you were expecting to POST a write request and see a file
appear — you cannot, by design, today. `PLAN_BDEFGH_MERGE.md` has the three
candidate fixes; it is a Core change.

---

## 6. Data: what survives, what grows, what is lost

**Events and records**

- Default is `memstore`: **nothing survives a restart**, and it is
  **unbounded** — `SaveEvent` appends forever, with no cap and no eviction. A
  long-running Core with a chatty module is a slow memory leak by design.
  `ListEvents` also copies and sorts the whole history on every call, so
  `/api/v1/events` gets slower as it grows.
- `NEXUSCORE_DATABASE_URL` switches to `pgstore`. **`pgstore.Open` does not run
  migrations** — apply `deploy/migrations/0001_init.sql` *and*
  `0002_module_records.sql` yourself first, or Core exits at boot.
- `?limit=` that is not a positive integer means "no limit", by design.
- `SaveRecord`/`ListRecords` are implemented and unit-tested but **no module
  uses them**. The first plan that needs durable module state is the one that
  will discover whatever is wrong with them.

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

## 7. Security surface as configured

- Every route needs `Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN`, compared in
  constant time. Two exemptions, both deliberate: `GET /healthz` and any
  `OPTIONS` (CORS preflight carries no auth header).
- `NEXUSCORE_CORS_ORIGINS` defaults to `*`, and the Plan C widening allows
  `Authorization` plus `PUT`/`DELETE`. That is fine on localhost and wrong the
  moment the port is reachable from elsewhere — set it to the dashboard's origin.
- Webhooks require a hex HMAC-SHA256 of the **raw body** keyed with
  `NEXUSCORE_WEBHOOK_SECRET`, in `X-NexusCore-Signature`; unsigned or wrong →
  `401`. Body cap 1 MiB.
- A module's identity is assigned by Core, never taken from the wire: `Source`
  on every published event comes from the Proxy's configured name, and secret
  keys are forced into `<module_id>.`.
- Module ids are unvalidated bare strings (`AUDIT.md` B-5) — an id containing a
  dot will produce confusing topic namespaces. Keep them `[a-z0-9]`.

---

## 8. Known defects, current status

| Ref | What | Still present |
| --- | --- | --- |
| `AUDIT.md` A-1 | `POST /modules/{name}/start` passes the **HTTP request context** into `Module.Start`. An in-process module that derives long-running work from it dies when the response is written — `echo` does exactly that, reports `running`, and echoes nothing. | **Yes.** Out-of-process modules are immune: they build their own `context.Background()` and the Proxy uses the ctx only to bound `callStart`. |
| `AUDIT.md` A-2 | No guard on starting a running module → §4.1. | **Yes**, and worse for out-of-process modules than the audit records. |
| `AUDIT.md` A-3 | An oversized `PUT /secrets/{key}` body is reported as `invalid JSON body`. | **Yes.** Cosmetic; the 64 KiB cap works. |
| `AUDIT.md` B-1 | Nothing supervises a module after a successful start; no health polling, no restart. | **Yes.** |
| `AUDIT.md` B-2 | A dropped `SubscribeEvents` stream is never re-established. Discord, Telegram, Obsidian and Notepad++ keep reporting healthy with their outbound half dead; the AI module at least reports unhealthy. | **Yes.** |
| `AUDIT.md` B-3 | Startup is serial and precedes the listener: several slow/failing modules delay the port opening (15s dial timeout each). | **Yes.** |
| `AUDIT.md` B-4 | `store.Store` carries events *and* records, so a new backend must implement both. | **Yes.** |
| `AUDIT.md` B-5 | Module ids are unvalidated. | **Yes.** |
| Contract | `SubscribeEvents` has no readiness signal: an event published in the microseconds after a module's `Start` returns can reach nobody. Publishers must be prepared to republish. | **Yes.** `aicheck`, `obsidiancheck` and `notepadppcheck` all work around it. |
| Doc bug | `config.Config.DatabaseURL`'s comment still says Core "refuses to start when this is set". It does not — `pgstore` has been wired in since Plan B. | **Yes.** Harmless, misleading. |

`AUDIT.md` §F records two defects already fixed during Plan D's review: a panic
that killed Core when a module binary could not be spawned, and `StartAll`'s
error being treated as fatal. Both have regression tests.

---

## 9. Changing it: upgrade, replace, roll back

### Rebuild and hot-swap one module binary

The supported path, and the reason modules are separate processes:

```bash
go build -o bin/obsidian ./modules/obsidian     # build the new one first
curl -X POST -H "Authorization: Bearer $TOKEN" $U/api/v1/modules/obsidian/stop
# confirm it really stopped before starting again — see §4.1
curl -s -H "Authorization: Bearer $TOKEN" $U/api/v1/modules
curl -X POST -H "Authorization: Bearer $TOKEN" $U/api/v1/modules/obsidian/start
```

`stop` kills the process; `start` spawns the binary at the configured path
again, so replacing the file between the two is the swap. **Verify the status
between the two calls** — if `stop` did not take, `start` wedges it (§4.1).

Changing a module's *configuration* (vault path, watched folder path, AI base
URL) is not hot-swappable: it is read at spawn time from Core's environment, so
it needs a Core restart.

### Add a module to a running deployment

Configuration, not code (`main.go` has needed no edit since Plan D):

```bash
export NEXUSCORE_MODULES=obsidian,ai
export NEXUSCORE_MODULE_AI_COMMAND=./bin/ai
export NEXUSCORE_AI_BASE_URL=... NEXUSCORE_AI_MODEL=...
```

Per-module settings follow `NEXUSCORE_<MODULE_ID>_<SETTING>`; Core's own
registration variables are `NEXUSCORE_MODULE_<NAME>_COMMAND` / `_ADDR`. Store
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

12 steps, exit 0 only if all pass; `TESTING.md` §0 says what each proves and
which need optional credentials. It is the single gate — run it after every
change above.

---

## 10. Cold restart: the procedure that always works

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
echo hello > "$NEXUSCORE_OBSIDIAN_VAULT_PATH/liveness.md" && sleep 2 && \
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
