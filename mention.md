# mention.md — project reference (data from merged plans)

> **Superseded.** Now `docs/REFERENCE.md`. Kept for history; not maintained.

Factual record of what each merged plan added to `nexuscore-core-v2` and how to
build, run, test, regenerate, and develop it. This is reference data, not
advice. The other documents, so you land in the right one:

| Document | Holds |
| --- | --- |
| `mention.md` (this file) | what each merged plan added, and how to build/run/test it |
| `RUNBOOK.md` | how the running system behaves, breaks, and is fixed or replaced |
| `PLAN_BDEFGH_MERGE.md` | what the *next* plan should act on in the module/gRPC lineage (Plans B + D + E + F + G + H) |
| `PLAN_C_MERGE.md` | the same, for the web dashboard (Plan C) |
| `AUDIT.md` | known defects, duplication and design findings, with reproductions |
| `TESTING.md` | how to test everything — the automated suite and the manual guide |

Merged so far: Plan A (core admin essentials), Plan B (gRPC module contract +
proxy), Plan C (web admin dashboard), Plan D (Discord module), Plan E (Telegram
module), Plan F (AI module), Plan G (Obsidian module), Plan H (Notepad++
module).

---

## Plan B — gRPC module contract + proxy

**What it adds.** The wire contract between Core and any out-of-process module,
the generated Go stubs, and `grpcmodule.Proxy`, which lets a remote module
register with `module.Manager` exactly like the in-process `echomodule` — proven
end to end by a throwaway `ping` module.

**Files — new (additive):**

- `proto/module.proto`, `proto/go.mod`, `proto/README.md` — the contract, in its
  own module (`nexuscore/proto`) so a module imports the stubs without importing
  `core/internal/*`.
- `proto/gen/go/modulev1/module.pb.go`, `module_grpc.pb.go` — committed
  generated stubs (fixed path; nothing downstream generates its own copy).
- `core/internal/module/grpcmodule/proxy.go`, `coreservice.go`,
  `coreservice_test.go` — the proxy + Core-side `CoreService` server + tests.
- `modules/ping/` (`go.mod`, `main.go`) — throwaway proof module.
- `core/cmd/pingcheck/main.go` — end-to-end verification harness.
- `deploy/migrations/0002_module_records.sql` — the `module_records` table.

**Files — changed:**

- `core/internal/store/store.go` — added the `Record` type and `SaveRecord` /
  `ListRecords` to the `Store` interface. (The one interface change; it fans out
  to every implementer below.)
- `core/internal/store/memstore/memstore.go` — implements the two new methods in
  memory (same sort-by-`CreatedAt`, mutex style as the event methods).
- `core/internal/store/pgstore/pgstore.go` — implements them against
  `module_records` (a separate Go module).
- `core/go.mod` — adds `google.golang.org/grpc` + `nexuscore/proto` (relative
  `replace`), plus grpc's indirect deps.
- `go.work` — adds `./proto` and `./modules/ping` to `use`.

**Deliberately untouched:** `module.go` / `Manager` (the proxy satisfies
`module.Module` with no interface change — compile-time
`var _ module.Module = (*Proxy)(nil)`), `eventbus`, the whole `secrets` package,
`api/*`, `config`, and `main.go`.

**Store interface change — the four coupled edits.** `store.Store` has two
backends, and `pgstore` is its own workspace module with
`var _ store.Store = (*Store)(nil)`, so extending the interface breaks the build
until *both* memstore and pgstore implement the new methods. pgstore also needs
a table, so the change is really four edits: the interface, memstore, pgstore,
and migration `0002_module_records.sql`. `pgstore.Open` does **not** run
migrations, so `0002` must be applied the same way as `0001` (docker compose
mounts the whole migrations directory; by hand it's a second `psql -f`). A grep
confirmed only memstore and pgstore implement `SaveEvent` — there are no mocks
to move too.

**Module graph wiring (networked machine).** Core gains
`google.golang.org/grpc` (+ transitive deps) and in-repo `nexuscore/proto`.
Finish wiring with:

```bash
go work sync                 # updates go.work.sum for the new modules
(cd core && go mod tidy)     # pins grpc's indirect deps precisely
(cd modules/ping && go mod tidy)
(cd proto && go mod tidy)
```

The indirect versions written into `core/go.mod` are reasonable defaults; `go
mod tidy` settles them exactly. `nexuscore/proto` resolves via both the root
`go.work` and a relative `replace` in `core/go.mod` and `modules/ping/go.mod`,
so each module still builds standalone.

**Regenerating proto stubs.** `proto/gen/go/` is committed so a fresh checkout
builds without a `protoc` toolchain. `proto/README.md` has the exact `protoc` +
`protoc-gen-go` + `protoc-gen-go-grpc` command and pinned tool versions.

**Module template.** `modules/ping` is the pattern every real module follows:
own `go.mod`, `replace nexuscore/proto => ../../proto`, an entry in `go.work`,
imports only `nexuscore/proto`. Copy it.

**module_records shape.** The table/struct omit `sync_scope` and `updated_at`
(nothing reads them yet); §7 wants them eventually.

**Verification performed** (offline, Go 1.22.2, whole workspace):
`gofmt -l` clean; `go build ./...` for core, pgstore, proto, modules/ping;
cross-compiled `GOOS=windows` **and** `GOOS=linux` for the Core binary and ping;
`go vet` clean; `go test` (grpcmodule unit tests: topic-namespace, `module_id`,
secret-scope enforcement); end-to-end `pingcheck` registered ping through
`grpcmodule.New` via `Manager`, ping called back into
`CoreService.PublishEvent`, and the event landed on the real bus **and** in the
store (source assigned by Core to `ping`, Core-assigned id, status `running`):

```
PASS: ping event reached both the event bus and the store
```

Reproduce: `go work sync`, then `go build ./...`, `go vet ./...`,
`go test ./...`, then
`go build -o bin/ping ./modules/ping && go run ./core/cmd/pingcheck -ping bin/ping`.
Run both migrations against Postgres before using pgstore.

---

## Plan C — web admin dashboard

**What it adds.** `web/` — the NexusCore Control Center, a standalone Vite +
React dashboard for viewing live Core status and configuring it. It talks to the
Core **only** over the HTTP/SSE API — no Go, no database, no filesystem, no
shared process. It consumes exactly the Plan A contract (health, modules, events
+ SSE, module start/stop, secrets, config), with the bearer token entered once
and held in memory. Ships with a zero-dependency mock Core
(`web/mock/server.js`) so it runs and is testable without a Go toolchain.

**Files — new (additive; nothing in the Go tree imports `web/`):**

- `web/` — the whole dashboard: `src/api/client.js` (one function per endpoint +
  a `fetch`-based SSE reader), read components (`StatusBar`, `ModuleRail`,
  `EventStream`, `EmptyState`), admin components (`ModuleControls`,
  `SecretsPanel`, `ConfigPanel`), `TokenGate`, `vite.config.js` (dev proxy),
  unit tests under `web/test/`, and `web/mock/server.js`.
- `core/internal/api/cors_test.go` — unit test for the one Core change below.

**Files — changed:**

- `core/internal/api/server.go` — `withCORS` now advertises
  `GET, POST, PUT, DELETE, OPTIONS` and
  `Authorization, Content-Type, X-NexusCore-Signature` (was `GET, POST, OPTIONS`
  and `Content-Type` + signature only). The **only** Go source change Plan C
  needs. See "CORS" below.
- `smoke-test.sh` — adds a live CORS-preflight check against the running Core.
- `autotest.sh` — adds step 7 (web dashboard: `npm test` + `npm run build`),
  self-skipping without `npm` like step 6 self-skips without curl/openssl.

**Deliberately untouched:** every other Go package. Plan C is a pure API
consumer — no interface change and no new Go dependency, so this merge does not
fan out to the stores or `go.work`.

**Run / build / test.**

```bash
cd web
npm install

# A) against a real Core on :8080
npm run dev            # http://localhost:5173  (Vite proxies /api + /healthz to :8080)

# B) against the bundled mock Core (no Go needed) — two terminals:
npm run mock           # zero-dependency stand-in on :8080  (token: dev-token)
npm run dev

npm run build          # static production build -> web/dist/
npm test               # 14 unit tests (SSE frame parser + payload/format helpers)
```

Dev proxy target defaults to `http://localhost:8080`; override with
`NEXUSCORE_CORE_URL`. The full suite runs via `./autotest.sh` (steps 1-6 Go +
CORS, step 7 the web app).

**CORS (why the Core change).** The dashboard calls `PUT`/`DELETE` on
`/api/v1/secrets/{key}` and sends `Authorization: Bearer …` on every
authenticated request — each triggers a CORS preflight the Plan A allowlist
would block, so a cross-origin browser could never reach an admin route.
`withCORS` was widened to allow them. This only matters cross-origin: in dev the
dashboard uses a same-origin Vite proxy (`/api/*` and `/healthz` → `:8080`) and
skips preflight entirely. The auth model is unchanged — `auth.Middleware` still
exempts only `OPTIONS` and `GET /healthz`, so widening CORS does not widen who
can call an authenticated route.

**SSE via `fetch`, not `EventSource`.** The stream is guarded by the same bearer
token, but the browser's native `EventSource` cannot send an `Authorization`
header, so the client reads the stream with `fetch()` and parses the `id:` /
`data:` frames itself (`createSSEParser`, unit-tested). No Core change needed.

**Event payloads are base64.** The Core's event `Payload` is Go `[]byte`, which
`encoding/json` marshals as base64. The event view best-effort decodes it to
text when printable, else labels it; the raw value is untouched.

**Token is in memory only.** No `localStorage`/`sessionStorage` — held in React
state, so a reload returns to the token screen.

**Secrets list caveat (keyring backend).** The list shows only credentials
written *through the API*; with the OS keyring backend a credential placed in the
keyring out of band won't appear. Expected, not a bug (also in `web/README.md`).

**Verification performed** (Node present; no Go toolchain here, hence the mock):
`npm install` + `npm run build` clean (static `web/dist/`); `npm test` 14/14
(SSE parser incl. chunk-splitting / CRLF / keep-alive; base64 decode with
fallback; timestamps); live run of the built app in a real headless browser
against the mock through the Vite proxy (token auth, dashboard renders with no
console errors, module statuses + controls work, event stream goes live over
SSE, config + secrets populate); every endpoint exercised directly against the
mock (correct shapes, `401`/`204`/`400`, base64 payloads); `bash -n` clean on
`autotest.sh` and `smoke-test.sh`. Not run here: `go build`/`go vet`/`go test`
of the `withCORS` change + `cors_test.go`, and the live CORS preflight in
`smoke-test.sh` — all covered by `./autotest.sh` (steps 4 and 7) on a Go machine.

---

## Plan D — Discord module

**What it adds.** `modules/discord/` — the first real module: an
out-of-process Go module that connects to Discord as a bot, publishes inbound
messages onto Core's event bus, and posts outbound messages when asked to over
that same bus. It talks to Core only through the Part B gRPC contract, imports
`nexuscore/proto` and `github.com/bwmarrin/discordgo` and never
`core/internal/*`. Along with it, the module-registration seam Plan B's notes
asked for: Core now builds its module set from configuration instead of
hard-coding it.

**DiscordGo version.** `github.com/bwmarrin/discordgo v0.29.0` — the current
release, confirmed against `proxy.golang.org` at merge time rather than
assumed. It pulls in `github.com/gorilla/websocket` and `golang.org/x/crypto`,
which is why `go.work.sum` changed.

**Files — new (additive):**

- `modules/discord/` — `go.mod` (own module, `replace nexuscore/proto =>
  ../../proto`), `main.go` (process wiring: env → listen → serve
  `ModuleService`), `module.go` (Start/Stop/HealthCheck), `payload.go` (the two
  event payload shapes), `backoff.go` (429 handling), `README.md`, and unit
  tests for all three non-`main` files.
- `core/internal/config/modules.go` + `modules_test.go` — `ModuleSpec` and the
  `NEXUSCORE_MODULES` / `NEXUSCORE_MODULE_<NAME>_*` parsing.
- `core/cmd/nexuscore/main_test.go` — tests for `buildModule`.
- `core/cmd/discordcheck/main.go` — the end-to-end verification harness
  (offline by default; live checks opt in).

**Files — changed:**

- `core/cmd/nexuscore/main.go` — registers `cfg.Modules` in a loop instead of
  `modules.Register(echomodule.New())`. Adds `inProcessModules` (only `echo`),
  `buildModule`, `freeLoopbackAddr`, and `moduleDialTimeout`.
- `core/internal/config/config.go` — `Config.Modules []ModuleSpec`, populated
  by `loadModules()`; `Load` now fails on a bad module list.
- `go.work` — adds `./modules/discord`.
- `autotest.sh` — discord added to `PKGS` and to both cross-compiles; new step 6
  (`discordcheck`); old steps 6 and 7 renumbered to 7 and 8.
- `TESTING.md` — documents step 6 and the opt-in live variables.
- `core/go.mod`, `core/go.sum`, `modules/ping/go.mod`, `proto/go.mod`,
  `go.work.sum`, and new `proto/go.sum` + `modules/ping/go.sum` — the result of
  finally running the `go work sync` + per-module `go mod tidy` that Plan B's
  entry above prescribed but that had never been run on a networked machine.
  Tidy pinned the previously-approximate indirect versions and filled in the
  missing `go.sum` hashes, so each module now builds standalone as intended. No
  dependency was added to anything but `modules/discord`.

**Deliberately untouched:** `proto/*` (the contract needed no change — Plan D is
its first real consumer, which is the point), `module.go` / `Manager`,
`eventbus`, `secrets`, `api/*`, every store, and `web/`.

**The module-registration seam.** Core's module set now comes from the
environment:

```bash
NEXUSCORE_MODULES=echo,discord              # default: "echo"
NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord   # Core spawns it
NEXUSCORE_MODULE_DISCORD_ADDR=127.0.0.1:9100     # …or dials one already running
```

`<NAME>` is the module id upper-cased with everything outside `[A-Z0-9]`
replaced by `_`. A name in `inProcessModules` (only `echo`) becomes that
in-process module and rejects a `_COMMAND`/`_ADDR`; anything else becomes a
`grpcmodule.Proxy`, and with a command but no address Core picks a free
loopback port and passes it at spawn time. Unset `NEXUSCORE_MODULES` reproduces
the previous behaviour exactly, so this is backward compatible.

**Event payload shapes** (also in `modules/discord/README.md`, which is the
authority):

- `module.discord.message_received`, published by the module —
  `{message_id, channel_id, guild_id?, author_id, author_username, author_bot,
  content, timestamp}`. `guild_id` is omitted for a DM. `timestamp` is
  Discord's send time, distinct from the event's Core-assigned `created_at`.
  The bot's own messages are never published, so a reply rule can't loop.
- `module.discord.send_request`, consumed by the module —
  `{channel_id, content, reply_to_message_id?}`. First two required; unknown
  fields ignored, so publishers can add fields later. A malformed or failing
  request is logged and dropped, never fatal.

**Credentials.** The bot token is read once per `Start` via
`CoreService.GetSecret("discord.bot_token")` — never from an environment
variable or a config file. Store it with
`PUT /api/v1/secrets/discord.bot_token` before starting the module. The token
never reaches a log line or an error: errors built by DiscordGo are passed
through `scrub`, which redacts it if present. The bot also needs the
**Message Content** privileged intent enabled in the Discord developer portal,
or `content` arrives empty.

**Rate limits.** `Session.ShouldRetryOnRateLimit` is set to `false` and 429s are
retried in `sendWithBackoff` instead, honouring `Retry-After`, bounded to
`maxSendAttempts` tries and `maxRetryAfterWait` per wait, and cancellable by
context. DiscordGo's built-in retry uses a bare `time.Sleep` that `Stop` cannot
interrupt — that is the whole reason for taking it over. Non-429 errors are
returned on the first attempt.

**Shutdown.** `Stop` sets `runState.stopping` (refusing new work), cancels the
subscription, closes the Gateway, waits for in-flight publishes, and only then
closes the connection back to Core — in that order, because a handler still
publishing needs Core reachable to finish. `runState` exists because inbound
handlers run on DiscordGo's own goroutines, where a plain `WaitGroup` would
race `Stop`'s `Wait`.

**Health.** `HealthCheck` reports the live Gateway connection, tracked from
DiscordGo's `Connect`/`Disconnect` events (it exposes no "is connected"
accessor). Nothing in Core consumes it yet.

**Build / run / test.**

```bash
go build -o bin/discord ./modules/discord

NEXUSCORE_MODULES=echo,discord \
NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord \
go run ./core/cmd/nexuscore

go test ./modules/discord/...
go run ./core/cmd/discordcheck -discord bin/discord   # offline
```

`discordcheck` stands up real Core infrastructure (event bus, memstore, and a
real file-backed `secrets.Store` in a temp dir), registers the module through
`grpcmodule.New` via `Manager`, and asserts: the token is read under exactly
`discord.bot_token`; a missing token is a clean `Start` failure with the module
marked `failed` while the bus and store keep working; the token never appears in
the error Core receives; and `Stop` after a failed `Start` is a no-op. Setting
`NEXUSCORE_DISCORD_BOT_TOKEN` (and optionally
`NEXUSCORE_DISCORD_TEST_CHANNEL_ID`) adds the live Gateway and outbound checks;
without them they self-skip.

**Verification performed** (offline, Go 1.22.12, whole workspace): `gofmt -l`
clean; `go vet` clean; `go build` for core, proto, ping, discord, plus
`GOOS=linux` **and** `GOOS=windows` cross-compiles; `go test` across the
workspace, including `-race` on `modules/discord`; and `discordcheck` end to
end:

```
no-token:    Start failed cleanly, module status=failed
bogus-token: read discord.bot_token from Core, then failed at Discord without leaking it
live:        SKIP (set NEXUSCORE_DISCORD_BOT_TOKEN to run it)
PASS: discord module honours the contract (secret scope, clean failure, clean stop)
```

`./autotest.sh` was run end to end: steps 1–7 all pass, including the HTTP smoke
test (17/17 — which also confirms the config seam still starts Core with `echo`
by default) and the web dashboard's 14 unit tests.

Not run here: the live Discord Gateway checks (no bot token — step 6's live part
self-skipped). Step 8's `npm run build` fails **in this Linux sandbox only**:
`web/node_modules` was installed on Windows, so it contains only
`@rollup/rollup-win32-*` and Vite cannot find the Linux native binary. That is
a pre-existing platform artifact of the shared checkout, unrelated to Plan D;
it passes on the machine the dependencies were installed on, and `rm -rf
web/node_modules && npm install` fixes it anywhere else.

Reproduce everything with `./autotest.sh`.

### Plan D post-merge review

A failure-injection pass after the merge (`AUDIT.md` has the full report) found
and fixed two defects, both of which broke the rule that a module failure must
not take Core down:

- `core/internal/module/grpcmodule/proxy.go` — the CoreService serve goroutine
  read `p.srv` instead of a local, so when `Start` failed and its unwind nil'd
  the field first, it called `Serve` on a nil `*grpc.Server` and panicked,
  killing Core. Reproduced with
  `NEXUSCORE_MODULE_DISCORD_COMMAND=/no/such/binary`.
- `core/cmd/nexuscore/main.go` — `StartAll`'s aggregate error was fatal, so one
  module failing to start exited Core, undoing the isolation `StartAll`
  documents. Now logged (with the failed module names, via the new
  `failedModules` helper) and Core keeps serving.

New test files from that pass:
`core/internal/module/grpcmodule/failure_test.go` (unspawnable command,
unreachable module, incomplete `Config`, Manager isolation) and
`TestFailedModules` in `core/cmd/nexuscore/main_test.go`.

Also verified in that pass: `-race` clean across the workspace; the build
matrix extended to linux/windows/darwin × amd64/arm64 (all six pass); the web
dashboard installed clean, tested 14/14, built, and served, with its mock Core
exercised end to end including SSE and CORS preflight. Measured, for the
record: the event bus delivers 64 of 200 events to an idle subscriber and drops
136 — the documented per-subscriber buffer, not a leak.

Known-but-unfixed findings are in `AUDIT.md`; the manual procedures that expose
them are `TESTING.md` sections 9–13.

---

## Plan E — Telegram module

**What it adds.** `modules/telegram/` — the second real module: an
out-of-process Go module that connects to Telegram as a bot, publishes inbound
messages onto Core's event bus, and sends outbound messages when asked to over
that same bus. It talks to Core only through the Part B gRPC contract, imports
`nexuscore/proto` and `github.com/go-telegram/bot` and never `core/internal/*`.
It runs in **polling mode** (`getUpdates`), so it needs no public HTTPS
endpoint; webhook mode is deliberately deferred. Core needed no change at all
to host it — the Plan D registration seam was sufficient, which is the seam
working as designed.

**Library version.** `github.com/go-telegram/bot v1.22.0` — the current release
(2026-06-30), confirmed against `proxy.golang.org` at merge time rather than
assumed. It has **no dependencies of its own** (its `go.mod` requires nothing
but Go 1.18), so this module adds exactly one third-party entry to `go.work.sum`
and pulls in no new transitive packages anywhere else in the workspace.

**Files — new (additive):**

- `modules/telegram/` — `go.mod` + `go.sum` (own module, `replace nexuscore/proto
  => ../../proto`), `main.go` (process wiring: env → listen → serve
  `ModuleService`), `module.go` (Start/Stop/HealthCheck, the inbound handler and
  the outbound watch loop), `payload.go` (the two event payload shapes and the
  `chat_id` type), `throttle.go` (per-chat send spacing), `backoff.go`
  (`retry_after` handling), `poll.go` (the HTTP wrapper that makes polling health
  observable), `README.md`, and unit tests for every non-`main` file
  (`module_test.go`, `payload_test.go`, `throttle_test.go`, `backoff_test.go`,
  `poll_test.go`).
- `core/cmd/telegramcheck/main.go` — the end-to-end verification harness
  (offline by default; live checks opt in).

**Files — changed:**

- `go.work` — adds `./modules/telegram`.
- `go.work.sum` — the one new entry for `github.com/go-telegram/bot`.
- `autotest.sh` — telegram added to `PKGS` and to both cross-compiles; new step 7
  (`telegramcheck`); old steps 7 and 8 renumbered to 8 and 9.
- `TESTING.md` — documents step 7 and the opt-in live variables.
- `PLAN_BD_MERGE.md` → `PLAN_BDE_MERGE.md` — the module lineage's
  forward-looking notes now cover B + D + E in one file, for the same reason B
  and D were merged. `PLAN_C_MERGE.md` and this file's index were repointed.
  (Plans F and G folded themselves in again the same way: the file is now
  `PLAN_BDEFGH_MERGE.md`.)

**Deliberately untouched:** `proto/*` (the contract needed no change — Plan E is
its *second* real consumer, unchanged again), `core/` apart from the new check
harness, `modules/discord`, `modules/ping`, every store, and `web/`.

**Wiring.** Nothing new; the Plan D seam, with the module's own name:

```bash
NEXUSCORE_MODULES=echo,telegram
NEXUSCORE_MODULE_TELEGRAM_COMMAND=./bin/telegram   # Core spawns it
NEXUSCORE_MODULE_TELEGRAM_ADDR=127.0.0.1:9101      # …or dials one already running
```

**Event payload shapes** (also in `modules/telegram/README.md`, which is the
authority):

- `module.telegram.message_received`, published by the module —
  `{message_id, chat_id, chat_type, chat_title?, author_id, author_username,
  author_bot, content, timestamp, thread_id?}`. Field names match
  `module.discord.message_received` for everything both platforms have;
  `chat_id` stands where Discord has `channel_id`. Types are Telegram's own:
  `message_id` and `thread_id` are integers, `chat_id` is an int64 (negative for
  groups, supergroups and channels), and `message_id` is unique only *within its
  chat*. `author_id`/`author_username` are zero for a channel post; `content` is
  the text or a media caption and may be empty. Message and channel-post updates
  are published; nothing else is even requested from Telegram. The bot's own
  messages are never published, so a reply rule can't loop.
- `module.telegram.send_request`, consumed by the module —
  `{chat_id, text, reply_to_message_id?, thread_id?}`. `chat_id` and `text`
  required. `chat_id` accepts a number, a **quoted** number (a full-width
  Telegram id does not survive a `float64` round trip, so publishers in many
  languages must quote it) or `"@channelusername"`. `content` is accepted as an
  alias for `text` because that is Discord's name for the same field; `text`
  wins if both are present. Unknown fields are ignored. A malformed or failing
  request is logged and dropped, never fatal.

**Credentials.** The bot token is read once per `Start` via
`CoreService.GetSecret("telegram.bot_token")` — never from an environment
variable or a config file. Store it with
`PUT /api/v1/secrets/telegram.bot_token` before starting the module. Telegram
puts the token in the **request path**, so any error carrying a URL carries the
credential: the module installs its own errors handler for the bot library and
passes everything through `scrub` before logging or returning it.
`telegramcheck` asserts that neither the token nor its secret half reaches the
error Core receives. Two BotFather settings matter operationally: get the token
from `/newbot`, and to receive ordinary group messages either make the bot a
group admin or turn **Group Privacy** off (`/setprivacy` → Disable).

**Rate limits.** Two layers. `throttle.go` spaces sends per chat at Telegram's
documented per-chat ceiling (`perChatRate` = 30/second, so `perChatInterval` ≈
33ms), as a reservation ledger rather than a queue of sleeping goroutines, with
different chats never waiting on each other and elapsed chats pruned so the map
cannot grow forever. `backoff.go` then honours `retry_after` when Telegram says
no anyway — bounded to `maxSendAttempts` tries and `maxRetryAfterWait` per wait,
cancellable by context, and non-429 errors returned on the first attempt.
Telegram's sustained guidance for groups is stricter than 30/second (nearer one
per second); the module relies on `retry_after` for that lower bound rather than
enforcing it.

**Shutdown.** `Stop` sets `runState.stopping` (refusing new work), cancels the
module's context — which is the entire bot shutdown: it aborts the in-flight
`getUpdates`, ends the poll loop and the library's update workers, and ends the
subscription — waits for in-flight publishes, and only then closes the
connection back to Core, in that order because a handler still publishing needs
Core reachable to finish. `runState` exists because inbound handlers run on the
bot library's own goroutines, where a plain `WaitGroup` would race `Stop`'s
`Wait`. The library has no `Close`; context cancellation is the whole API.

**Health.** `HealthCheck` reports `polling && reachable`: the poll loop is
running *and* its most recent `getUpdates` round trip succeeded. The library
exposes no per-poll callback, so `poll.go` wraps the HTTP client it polls with
and reads the outcome of every `getUpdates` — a transport error, a `401`/`403`,
or a `5xx` clears the flag; a `429` does **not**, because being rate-limited
means Telegram is answering. A cancelled request is ignored, since that is
`Stop`. Nothing in Core consumes any of this yet.

**Build / run / test.**

```bash
go build -o bin/telegram ./modules/telegram

NEXUSCORE_MODULES=echo,telegram \
NEXUSCORE_MODULE_TELEGRAM_COMMAND=./bin/telegram \
go run ./core/cmd/nexuscore

go test ./modules/telegram/...
go run ./core/cmd/telegramcheck -telegram bin/telegram   # offline
```

`telegramcheck` stands up real Core infrastructure (event bus, memstore, and a
real file-backed `secrets.Store` in a temp dir), registers the module through
`grpcmodule.New` via `Manager`, and asserts: `HealthCheck` reports **unhealthy
before `Start`** — checked by spawning the binary with no Core at all, because a
module that reports healthy merely for being alive makes a health poll
worthless; the token is read under exactly `telegram.bot_token`; a missing token
is a clean `Start` failure with the module marked `failed` while the bus and
store keep working; neither the token nor its secret half appears in the error
Core receives; and `Stop` after a failed `Start` is a no-op. Setting
`NEXUSCORE_TELEGRAM_BOT_TOKEN` (and optionally
`NEXUSCORE_TELEGRAM_TEST_CHAT_ID`, which may be a quoted id or `@username`) adds
the live polling and outbound checks; without them they self-skip.

**Verification performed** (offline, Go 1.22.12, whole workspace): `gofmt -l`
clean; `go vet` clean; `go build` for core, proto, ping, discord, telegram, plus
`GOOS=linux` **and** `GOOS=windows` cross-compiles; `go test` across the
workspace, and `-race` on `modules/telegram` and `nexuscore/core/...`; and
`telegramcheck` end to end:

```
no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op
no-token:    Start failed cleanly, module status=failed
bogus-token: read telegram.bot_token from Core, then failed at Telegram without leaking it
live:        SKIP (set NEXUSCORE_TELEGRAM_BOT_TOKEN to run it)
PASS: telegram module honours the contract (health before start, secret scope, clean failure, clean stop)
```

`./autotest.sh` steps 1–8 all pass, including the HTTP smoke test (17/17) and
the web dashboard's 14 unit tests.

Not run here: the live Telegram checks (no bot token — step 7's live part
self-skipped). Step 9's `npm run build` fails **in this Linux sandbox only**, for
the pre-existing reason recorded under Plan D: `web/node_modules` was installed
on Windows, so Vite cannot find `@rollup/rollup-linux-x64-gnu`. Unrelated to
Plan E; `rm -rf web/node_modules && npm install` fixes it on any host.

Reproduce everything with `./autotest.sh`.

---

## Plan F — AI module

**What it adds.** `modules/ai/` — the third real module, and the first that is
not a chat connector: an out-of-process Go module that answers completion
requests published on Core's event bus by calling an external AI API over HTTP,
and publishes each answer back onto that same bus. It talks to Core only through
the Part B gRPC contract, imports `nexuscore/proto` **and nothing else** — no
third-party package at all — and never `core/internal/*`. Core needed no change
to host it, which is the Plan D registration seam working as designed for the
second time running.

**Provider-agnostic by construction.** No vendor is named in the module's
interface or hardcoded anywhere in its code. The internal seam is one method,
`completer.Complete(ctx, completion) (string, error)`, and the single wired-up
implementation (`provider.go`) speaks the OpenAI-compatible chat-completions
request shape — chosen because several providers serve it under their own base
URLs — against a **configurable base URL and model name**. A second provider is a
second implementation of that one method. Local model inference is explicitly
out of scope and would be its own module.

**Dependencies.** None. The provider client is `net/http`, so this module adds
nothing to `go.work.sum` and pulls in no new transitive package anywhere in the
workspace. It is the only module besides `ping` with no third-party requirement.

**Files — new (additive):**

- `modules/ai/` — `go.mod` + `go.sum` (own module, `replace nexuscore/proto =>
  ../../proto`), `main.go` (process wiring: env → listen → serve
  `ModuleService`), `module.go` (Start/Stop/HealthCheck, the subscription loop
  and per-request handling), `provider.go` (the `completer` interface, the
  HTTP implementation, provider configuration and the reachability rule),
  `payload.go` (the two event payload shapes and the correlation rule),
  `README.md`, and unit tests for every non-`main` file (`module_test.go`,
  `provider_test.go`, `payload_test.go`).
- `core/cmd/aicheck/main.go` — the end-to-end verification harness (offline by
  default; the live provider check opts in).

**Files — changed:**

- `go.work` — adds `./modules/ai`.
- `autotest.sh` — ai added to `PKGS` and to both cross-compiles; new step 8
  (`aicheck`); old steps 8 and 9 renumbered to 9 and 10.
- `TESTING.md` — documents step 8, what it proves, and the opt-in live variables.
- `PLAN_BDE_MERGE.md` → `PLAN_BDEF_MERGE.md` — the module lineage's
  forward-looking notes now cover B + D + E + F in one file, the same way Plan E
  folded itself in. `PLAN_C_MERGE.md` and this file's index were repointed.

**Deliberately untouched:** `proto/*` (the contract needed no change — Plan F is
its *third* real consumer and its first non-connector one), `core/` apart from
the new check harness, `modules/discord`, `modules/telegram`, `modules/ping`,
every store, and `web/`.

**Wiring.** The Plan D seam, plus this module's own two settings:

```bash
NEXUSCORE_MODULES=echo,ai
NEXUSCORE_MODULE_AI_COMMAND=./bin/ai       # Core spawns it
NEXUSCORE_MODULE_AI_ADDR=127.0.0.1:9102    # …or dials one already running

NEXUSCORE_AI_BASE_URL=https://api.example.com/v1   # required, no default
NEXUSCORE_AI_MODEL=<model name>                    # required, no default
```

The last two are the first use of the contract's "non-secret configuration goes
over the environment at spawn time, not over gRPC" rule for something other than
an address. No plumbing was needed: `grpcmodule` spawns with `os.Environ()`, so
setting them on Core is enough. Neither has a default on purpose — a default
base URL would hardcode the vendor the module exists not to name, and a default
model would be a name only one provider recognises. A missing or malformed value
is a `Start` failure before any network call.

**Event payload shapes** (also in `modules/ai/README.md`, which is the
authority):

- `module.ai.completion_request`, consumed by this module —
  `{prompt, request_id?, system?, model?, max_tokens?, temperature?}`. Only
  `prompt` is required. `model` overrides `NEXUSCORE_AI_MODEL` for one request;
  `temperature` is a pointer internally so an explicit `0` is distinguishable
  from "not specified". Unknown fields are ignored.
- `module.ai.completion_result`, published by this module —
  `{request_id, event_id, ok, completion?, model?, error?}`. **Every request
  produces exactly one of these**, success or failure.

**Correlation rule.** `request_id` on the result is the publisher's own
`request_id` when it supplied one, and otherwise the Core-assigned id of the
request event — which the publisher received back from `PublishEvent`, so there
is always something to match on, including for a payload too malformed to read
an id from. `event_id` is always the request event's id, so both kinds of
publisher can correlate. This is the first request/response pair on the bus; the
convention is worth reusing.

**Failure is an event, not silence.** A malformed payload, a timeout and a
provider refusal all arrive as `ok:false` with a readable `error`. The module
does not crash, does not retry, and does not drop the request. It does not retry
on purpose: a completion costs money and may not be idempotent for the caller,
so that decision belongs to whoever published the request.

**Credentials.** The API key is read once per `Start` via
`CoreService.GetSecret("ai.api_key")` — never from an environment variable or a
config file. Store it with `PUT /api/v1/secrets/ai.api_key` before starting the
module. It travels to the provider as an `Authorization: Bearer` header and
nowhere else — never in a URL. Providers do sometimes quote the rejected
credential back in their own error body, so foreign text is bounded
(`maxErrorBody`, 512 bytes) and passed through `scrub` before it is logged or
published; `aicheck` proves this against a provider that does exactly that.

**Concurrency and timeouts.** Requests are handled concurrently, up to
`maxInFlight` (4) at once — a completion takes seconds where a chat message
takes milliseconds, so the serial outbound loop the connector modules use would
make one slow request delay every request behind it, and Core's bus buffers only
64 events per subscriber. One provider call is bounded by `completionTimeout`
(120s) and one result publish by `publishTimeout` (10s), the latter also being
the longest a single stuck publish can hold `Stop` up.

**Shutdown.** `Stop` sets `runState.stopping` (refusing new work), cancels the
module's context — which ends the subscription and aborts every in-flight
provider call — waits for in-flight results to be published, and only then
closes the connection back to Core, in that order because a completion still
publishing needs Core reachable to finish. `runState` and `scrub` are the same
code the Discord and Telegram modules carry; see `PLAN_BDEFGH_MERGE.md` on the
shared package that should absorb them.

**Health.** `HealthCheck` reports `subscribed && reachable`: the subscription
loop is running *and* the provider is answering. A `429` counts as answering
(being rate-limited means we are being served); a transport failure, a
`401`/`403`, a `404` (the base URL does not serve this route) and any `5xx` do
not. Nothing in Core consumes it yet.

**A contract gap Plan F surfaced.** `CoreService.SubscribeEvents` returns a
stream to the module as soon as the RPC is *sent*, so Core's handler — which is
what calls `Bus.Subscribe` — may not have run when the module's `Start` returns.
An event published in that window reaches nobody. Discord and Telegram never
noticed, because nothing publishes to them the instant they start; `aicheck`
publishes a completion request immediately after `StartAll` and hit it
intermittently. The harness republishes to work around it (matching results on
`event_id`, so a duplicate is skipped rather than mistaken for the next phase's
answer). `PLAN_BDEFGH_MERGE.md` records the two additive Core-side fixes.

**Build / run / test.**

```bash
go build -o bin/ai ./modules/ai

NEXUSCORE_MODULES=echo,ai \
NEXUSCORE_MODULE_AI_COMMAND=./bin/ai \
NEXUSCORE_AI_BASE_URL=https://api.example.com/v1 \
NEXUSCORE_AI_MODEL=<model name> \
go run ./core/cmd/nexuscore

go test ./modules/ai/...
go run ./core/cmd/aicheck -ai bin/ai   # offline, whole loop
```

`aicheck` stands up real Core infrastructure (event bus, memstore, and a real
file-backed `secrets.Store` in a temp dir), registers the module through
`grpcmodule.New` via `Manager`, and — because the module is provider-agnostic —
serves its **own fake OpenAI-compatible endpoint on loopback**, so the entire
request → completion → result loop runs offline rather than only the failure
paths. It asserts: `HealthCheck` is unhealthy before `Start`; a missing
`NEXUSCORE_AI_BASE_URL` and a missing `ai.api_key` are each clean `Start`
failures naming what is missing, with the module marked `failed` and the bus and
store still working; a request published on Core's real bus comes back as a
correlated result on the bus **and** in the store, with `source` assigned by
Core; the key reached the provider as a bearer token (proof it came from Core
under exactly `ai.api_key`, not the environment); a provider `500` becomes a
failed result event with an echoed key redacted, while the module keeps serving
and `HealthCheck` goes unhealthy; and `Stop` is clean. Setting
`NEXUSCORE_AI_TEST_BASE_URL`, `NEXUSCORE_AI_TEST_MODEL` and
`NEXUSCORE_AI_TEST_API_KEY` adds one real completion against a real provider;
without them it self-skips.

**Verification performed** (offline, Go 1.22.12, whole workspace): `gofmt -l`
clean; `go vet` clean; `go build` for core, proto, ping, discord, telegram, ai,
plus `GOOS=linux` **and** `GOOS=windows` cross-compiles; `go test` across the
workspace, and `go test -race -count=2` on `modules/ai`; `aicheck` end to end,
run five times consecutively after the subscription-race fix, all passing:

```
no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op
no-config:   Start failed cleanly naming NEXUSCORE_AI_BASE_URL, module status=failed
no-key:      Start failed cleanly naming ai.api_key, module status=failed
round-trip:  module.ai.completion_request -> module.ai.completion_result, completion returned on the bus and in the store, HealthCheck healthy
failure:     provider 500 became a failed module.ai.completion_result (ok=false), key redacted, module still serving
live:        SKIP (set NEXUSCORE_AI_TEST_BASE_URL, NEXUSCORE_AI_TEST_MODEL and NEXUSCORE_AI_TEST_API_KEY to run it)
PASS: ai module honours the contract (health before start, secret scope, request/result loop, failure as a result, clean stop)
```

`./autotest.sh` steps 1–9 all pass, including `pingcheck`, `discordcheck`,
`telegramcheck`, `aicheck` and the HTTP smoke test (17/17 — which also confirms
the config seam still starts Core with `echo` by default), plus the web
dashboard's 14 unit tests.

Not run here: the live provider check (no API key — step 8's live part
self-skipped). Step 10's `npm run build` fails **in this Linux sandbox only**,
for the pre-existing reason recorded under Plans D and E: `web/node_modules` was
installed on Windows, so Vite cannot find `@rollup/rollup-linux-x64-gnu`.
Unrelated to Plan F; `rm -rf web/node_modules && npm install` fixes it on any
host.

Reproduce everything with `./autotest.sh`.

---

## Plan G — Obsidian module

**What it adds.** `modules/obsidian/` — the fourth real module, and the first
whose outside dependency is not a network service: an out-of-process Go module
that watches an Obsidian vault folder and publishes every change inside it onto
Core's event bus, and writes notes into that vault in response to requests
published on the same bus. It talks to Core only through the Part B gRPC
contract, imports `nexuscore/proto`, gRPC and `fsnotify`, and never
`core/internal/*`. Core needed no change to host it — the Plan D registration
seam working as designed for the third time running.

**It knows nothing about Obsidian.** A vault *is* a folder of Markdown files, so
this module is a folder watcher: no API, no plugin, no file format. That is also
what makes it **cross-platform by construction** — the same code runs under
Windows Core and Linux Core.

**It reads no secret.** A vault path is configuration, not a credential, so this
is the first NexusCore module that never calls `CoreService.GetSecret`.
`obsidiancheck` wraps Core's secrets store in a read counter and requires zero
reads, so it stays that way.

**Dependencies.** One: `github.com/fsnotify/fsnotify v1.9.0`, plus the
`golang.org/x/sys` the workspace already carries. It is unavoidable — filesystem
change notification is an OS API (inotify on Linux, ReadDirectoryChangesW on
Windows) with no standard-library equivalent. **v1.9.0 rather than the newest**:
v1.10 declares `go 1.23` and this workspace is Go 1.22, so taking it would have
raised the floor for six modules to get a release this one does not need.

**Files — new (additive):**

- `modules/obsidian/` — `go.mod` + `go.sum` (own module, `replace
  nexuscore/proto => ../../proto`), `main.go` (process wiring: env → listen →
  serve `ModuleService`), `module.go` (Start/Stop/HealthCheck, the watch loop
  and the write-request loop), `vault.go` (the vault type: configuration,
  accessibility, path validation and containment, the atomic write, hashing),
  `watch.go` (the fsnotify wrapper: recursive watching and burst coalescing),
  `guard.go` (the self-write guard), `payload.go` (the two event payload shapes
  and the op-merge rule), `README.md`, and unit tests for every non-`main` file
  (`module_test.go`, `vault_test.go`, `watch_test.go`, `guard_test.go`,
  `payload_test.go`).
- `core/cmd/obsidiancheck/main.go` — the end-to-end verification harness. Fully
  offline, with **no live half to opt into** — the outside service is the
  filesystem, so a temp folder is the real thing rather than a stand-in.

**Files — changed:**

- `go.work` — adds `./modules/obsidian`; `go.work.sum` updated by `go work sync`.
- `autotest.sh` — obsidian added to `PKGS` and to both cross-compiles; new step 9
  (`obsidiancheck`); old steps 9 and 10 renumbered to 10 and 11.
- `TESTING.md` — documents step 9 and what it proves, adds the module's unit-test
  coverage to §0, and repoints the dashboard step number.
- `PLAN_BDEF_MERGE.md` → `PLAN_BDEFG_MERGE.md` — the module lineage's
  forward-looking notes now cover B + D + E + F + G in one file, the same way
  Plan F folded itself in. `PLAN_C_MERGE.md`, `modules/ai/README.md` and this
  file's index were repointed.

**Deliberately untouched:** `proto/*` (the contract needed no change — Plan G is
its *fourth* real consumer and its first non-network one), `core/` apart from the
new check harness, every other module, every store, and `web/`.

**Wiring.** The Plan D seam, plus this module's one setting:

```bash
NEXUSCORE_MODULES=echo,obsidian
NEXUSCORE_MODULE_OBSIDIAN_COMMAND=./bin/obsidian   # Core spawns it
NEXUSCORE_MODULE_OBSIDIAN_ADDR=127.0.0.1:9103      # …or dials one already running

NEXUSCORE_OBSIDIAN_VAULT_PATH=/home/you/Obsidian/MyVault   # required, no default
```

`NEXUSCORE_OBSIDIAN_VAULT_PATH` is the second use of the contract's "non-secret
configuration goes over the environment at spawn time, not over gRPC" rule, and
it follows the `NEXUSCORE_<MODULE_ID>_<SETTING>` shape the AI module chose. No
plumbing was needed: `grpcmodule` spawns with `os.Environ()`. There is no default
on purpose — guessing at a vault folder and watching the wrong one is worse than
refusing to start. A missing path, a path that does not exist, and a path that is
not a directory are each a `Start` failure before anything else happens.

**Event payload shapes** (also in `modules/obsidian/README.md`, which is the
authority):

- `module.obsidian.note_changed`, published by this module —
  `{path, op, size?, hash?}`. `op` is `created`, `modified`, `deleted` or
  `renamed`. `size` and `hash` (SHA-256, hex) are omitted for a deletion, for a
  file that could not be read when the event was published, and above
  `maxHashBytes` (8 MiB). A rename is reported against the path the file *left*;
  its arrival elsewhere is a separate `created`, because that is all the OS says.
- `module.obsidian.write_request`, consumed by this module — `{path, content}`.
  Both required; `content` may be the empty string, because creating an empty
  note is a legitimate request. It is a **whole-file write**, not an append or a
  patch. There is no result topic and no `note_changed` for it, so a write is not
  acknowledged — see `PLAN_BDEFGH_MERGE.md`.

**Paths on the bus are vault-relative and always forward-slash**, whatever the
host OS, so a Windows Core and a Linux Core watching the same vault publish the
same string and a `path` from a `note_changed` can be fed straight back into a
`write_request`.

**What a write request is refused for**, before anything touches the disk: an
absolute path, a Windows drive letter (`C:/…`) or a UNC share (`//host/…`); any
`..` component at any depth; a backslash (a separator on Windows, a legal
filename character on Linux — accepting it would make one payload mean two
different files); a NUL byte; and any hidden component. Hidden entries
(`.obsidian`, `.trash`, `.git`, anything dot-prefixed) are excluded in **both**
directions — not watched, not writable — because `.obsidian` is machine state
Obsidian rewrites constantly, and one rule in both directions beats two half
rules.

**Writing is temp-file-plus-rename, never in place.** Content goes to
`.nexuscore-obsidian-*.tmp` in the *same folder* (a rename is only atomic within
one filesystem), is flushed to the device, takes the mode the existing note had
(a temp file is created `0600`, and silently locking other users out of a shared
vault would be a surprising thing for a write to do), and is then renamed over
the target — one atomic operation on Linux and Windows alike. Obsidian very
likely has the vault, and possibly the file, open: a direct write truncates
first, so a reader in that instant sees a half-written note and a crash in that
instant loses it. The leading dot on the temp name is load-bearing twice: this
module ignores hidden entries, so the temp file produces no event, and Obsidian
ignores dot-files, so a crash mid-write leaves nothing the vault shows as a note.
A missing parent folder is created; nothing is ever deleted. Writes are served
one at a time, so two requests for one path cannot interleave.

**The self-write guard.** Without it the loop is immediate: a write request
writes a note, the watcher sees the file change, the module publishes
`note_changed`, and any rule answering a `note_changed` with a `write_request`
runs forever. The module uses **both** available defences, because each covers
the other's gap — a short window (`selfWriteTTL`, 5s, three orders of magnitude
more than the gap between the rename and the event it causes) *and* a content
fingerprint (a change whose SHA-256 is not what we wrote is somebody else's,
however soon it arrives, and the entry is dropped so everything after it is
published too). The entry is recorded *before* the rename, so it cannot lose the
race against the event it exists to suppress. Consequence worth knowing: an
external write of byte-identical content within those 5 seconds is also
suppressed — a change that changed nothing.

**Watching.** `fsnotify` watches one directory at a time on both target
platforms, so the tree is walked once at `Start` and folders are added as they
appear. Changes to a path are coalesced until it has been quiet for
`debounceInterval` (300ms), and no longer than `maxDebounce` (2s) in total:
saving a note is not one filesystem event — an editor truncates, writes in
chunks and may create-and-rename, and Obsidian saves while you type — and Core's
bus buffers only 64 events per subscriber. A `chmod` is not a change. A
directory's own creation or removal is never published as a note.

**Health.** `HealthCheck` reports `watching && vault.accessible()`: the watch
loop is running *and* the vault folder is still there. The second half is checked
**live**, with one `stat`, rather than remembered — a vault on a removable drive
or a network share can go away underneath a running module, and that is exactly
what a health probe is for. (Discord, Telegram and AI cache the equivalent
because for them it is a network round trip.) Nothing in Core consumes it yet.

**Shutdown.** `Stop` sets `runState.stopping` (refusing new work), cancels the
module's context, closes the watcher, waits for a change already being published,
and only then closes the connection back to Core — in that order because a
publish in flight needs Core reachable to finish. `runState` and the teardown
ordering are the same code the Discord, Telegram and AI modules carry; see
`PLAN_BDEFGH_MERGE.md` on the shared package that should absorb them, which now
costs five copies.

**Build / run / test.**

```bash
go build -o bin/obsidian ./modules/obsidian

NEXUSCORE_MODULES=echo,obsidian \
NEXUSCORE_MODULE_OBSIDIAN_COMMAND=./bin/obsidian \
NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/Obsidian/MyVault" \
go run ./core/cmd/nexuscore

go test ./modules/obsidian/...
go run ./core/cmd/obsidiancheck -obsidian bin/obsidian   # offline, whole loop
```

`obsidiancheck` stands up real Core infrastructure (event bus, memstore, and a
real file-backed `secrets.Store` in a temp dir, wrapped in a read counter),
registers the module through `grpcmodule.New` via `Manager`, and drives both
directions against a **real vault folder it creates in the OS temp directory**.
It asserts: `HealthCheck` is unhealthy before `Start`; a missing and an unusable
`NEXUSCORE_OBSIDIAN_VAULT_PATH` are each clean `Start` failures naming what is
wrong, with the module marked `failed` and the bus and store still working; an
external edit becomes a `note_changed` on Core's real bus **and** in the store,
with the right path, size and hash and `source` assigned by Core; so does a note
in a folder created *after* `Start`; a `write_request` writes the note atomically
with no temp file left behind and publishes **nothing** back, while a later
external edit of that same note *is* published; a request naming `../escape.md`
writes nothing anywhere and the module keeps serving what follows it;
`HealthCheck` goes unhealthy when the vault folder is removed underneath the
running module; and `Stop` is clean with no secret ever read. Nothing in it
self-skips.

**Verification performed** (offline, Go 1.22.12, whole workspace): `gofmt -l`
clean; `go vet` clean; `go build` for core, proto, ping, discord, telegram, ai
and obsidian, plus `GOOS=linux` **and** `GOOS=windows` cross-compiles; `go test`
across the workspace, and `go test -race -count=2` on `modules/obsidian`;
`obsidiancheck` end to end, run repeatedly, all passing:

```
no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op
no-config:   Start failed cleanly for a missing and an unusable NEXUSCORE_OBSIDIAN_VAULT_PATH, module status=failed
watch:       an external edit became module.obsidian.note_changed on the bus and in the store (op=modified)
subfolder:   a folder created after Start is watched too
write:       a write_request wrote the note atomically and published nothing back
no-echo:     the guard suppressed our own write, not the note
containment: a request naming a path outside the vault wrote nothing, module still serving
vault-gone:  HealthCheck went unhealthy when the vault disappeared
clean-stop:  Stop left no module process behind, and no secret was ever read
PASS: obsidian module honours the contract (health before start, watch loop, atomic writes, no self-echo, clean stop)
```

`./autotest.sh`: steps 1–7 and 9 passed in one scripted pass (`gofmt`, `vet`,
build + both cross-compiles, `go test`, `pingcheck`, `discordcheck`,
`telegramcheck`, `obsidiancheck`); steps 8 and 10 (`aicheck`, 17/17 on
`smoke-test.sh`) passed run directly in the same session. They were split
because **this Linux sandbox intermittently stalls a gRPC dial to a loopback
address when several harnesses are competing for its two cores** — `aicheck`
hung before printing its first line in one scripted pass and passed on its own
minutes later, unchanged. Nothing about it is Plan G's; on an ordinary machine
run `./autotest.sh` once and expect steps 1–10 to pass together.

One harness assertion was written and then removed on purpose: dialling the
module's own address after `StopAll` to show nothing answers there any more. It
stalls in a sandboxed network stack, where a connect to a closed loopback port
neither completes nor refuses. `StopAll` already carries that claim — it calls
the module's `Stop` over the wire and then `Proxy.teardown`, which waits for the
process and kills it after 3s — and that is how `discordcheck`, `telegramcheck`
and `aicheck` assert it too.

Not run here: anything manual against real Obsidian (see `PLAN_BDEFGH_MERGE.md`;
it is worth ten minutes with a real vault). Step 11's `npm run build` fails **in
this Linux sandbox only**, for the pre-existing reason recorded under Plans D, E
and F: `web/node_modules` was installed on Windows, so Vite cannot find
`@rollup/rollup-linux-x64-gnu`. Unrelated to Plan G; `rm -rf web/node_modules &&
npm install` fixes it on any host.

Reproduce everything with `./autotest.sh`.

---

## Plan H — Notepad++ module

**What it adds.** `modules/notepadpp/` — the fifth real module, and the first
that is a deliberate second copy of an existing one: an out-of-process Go module
that watches a configured folder of files edited in Notepad++ and publishes
every change inside it onto Core's event bus, and writes files into that folder
in response to requests published on the same bus. It talks to Core only through
the Part B gRPC contract, imports `nexuscore/proto`, gRPC and `fsnotify`, and
never `core/internal/*`. Core needed no change to host it — the Plan D
registration seam working as designed for the fourth time running.

**It is `modules/obsidian` with different nouns.** Plan H's own text said to use
the same approach as Part G, so it does: the same watcher, the same coalescing,
the same self-write guard, the same path validation, the same atomic write, the
same lifecycle. What differs is the module id, the two topic names, the env-var
name, one type name (`folder` rather than `vault`) and the prose. This is the
sixth copy of the module boilerplate and the second copy of the folder-watcher
machinery; `PLAN_BDEFGH_MERGE.md` opens with why that must not happen a third
time.

**Windows is the target; the code is portable anyway.** Notepad++ only runs
natively on Windows, so unlike the Obsidian module this one has no Linux
counterpart and none is expected. But at the v1 tier the module is deliberately
a plain folder watcher — Plan H says so explicitly — so nothing in it is
Windows-specific, it compiles and its unit tests and check harness run on any
host, and `autotest.sh` claims only the `GOOS=windows` cross-compile for it. The
build matrix is expressed as two variables, `XC_LINUX` and `XC_WINDOWS`, which
differ by exactly this one module.

**It knows nothing about Notepad++, on purpose.** Notepad++ has no inbound
network control API: its plugin system is DLLs communicating over Win32
`SendMessage`/`WM_NOTIFY`, not something reachable over a socket. So this module
sees what Notepad++ *saves*, not what it has open — no tab list, no unsaved
edits, no cursor position. A plugin DLL for live-buffer awareness (writable in
Go via `go build -buildmode=c-shared`) and external Win32 control without a
plugin are both explicitly deferred; `modules/notepadpp/README.md` has an
*Out of scope* section so neither is attempted by accident.

**It reads no secret.** A folder path is configuration, not a credential — the
second NexusCore module with no credential at all. `notepadppcheck` wraps Core's
secrets store in a read counter and requires zero reads, so it stays that way.

**Dependencies.** One: `github.com/fsnotify/fsnotify v1.9.0`, plus the
`golang.org/x/sys` the workspace already carries — byte-identical `go.sum` to
`modules/obsidian`. v1.9.0 rather than the newest for the same reason: v1.10
declares `go 1.23` and this workspace is Go 1.22.

**Files — new (additive):**

- `modules/notepadpp/` — `go.mod` + `go.sum` (own module, `replace
  nexuscore/proto => ../../proto`), `main.go` (process wiring: env → listen →
  serve `ModuleService`), `module.go` (Start/Stop/HealthCheck, the watch loop
  and the write-request loop), `folder.go` (the watched-folder type:
  configuration, accessibility, path validation and containment, the atomic
  write, hashing), `watch.go` (the fsnotify wrapper: recursive watching and
  burst coalescing), `guard.go` (the self-write guard), `payload.go` (the two
  event payload shapes and the op-merge rule), `README.md`, and unit tests for
  every non-`main` file (`module_test.go`, `folder_test.go`, `watch_test.go`,
  `guard_test.go`, `payload_test.go`).
- `core/cmd/notepadppcheck/main.go` — the end-to-end verification harness. Fully
  offline, with **no live half to opt into**, exactly like `obsidiancheck`.

**Files — changed:**

- `go.work` — adds `./modules/notepadpp`. `go work sync` and a per-module
  `go mod tidy` produced no change to `go.work.sum`, because the dependency set
  is already the Obsidian module's.
- `autotest.sh` — notepadpp added to `PKGS`; the two cross-compile lists split
  into `XC_LINUX` / `XC_WINDOWS` with a comment saying why they differ; new step
  10 (`notepadppcheck`); old steps 10 and 11 renumbered to 11 and 12.
- `TESTING.md` — documents step 10 and what it proves, adds the module's
  unit-test coverage to §0, and repoints the dashboard step number.
- `PLAN_BDEFG_MERGE.md` → `PLAN_BDEFGH_MERGE.md` — the module lineage's
  forward-looking notes now cover B + D + E + F + G + H in one file, the same
  way Plan G folded itself in, plus a new table of the live `RUNBOOK.md` /
  `AUDIT.md` defects this lineage keeps stepping around, each with its real fix
  and the workaround to refuse. `PLAN_C_MERGE.md`, `RUNBOOK.md`,
  `modules/ai/README.md`, `modules/obsidian/README.md` and this file's index
  were repointed. Two stale `PLAN_BDEF_MERGE.md` references in `aicheck` and
  `obsidiancheck` (a file that has not existed since Plan G) were fixed at the
  same time.

**Deliberately untouched:** `proto/*` (the contract needed no change — Plan H is
its *fifth* real consumer), `core/` apart from the new check harness and that
one comment fix, every other module, every store, and `web/` (`PLAN_C_MERGE.md`
says not to special-case modules in the UI; notepadpp appears in the module rail
and its events in the stream with no dashboard change at all).

**Wiring.** The Plan D seam, plus this module's one setting:

```powershell
$env:NEXUSCORE_MODULES = "echo,notepadpp"
$env:NEXUSCORE_MODULE_NOTEPADPP_COMMAND = ".\bin\notepadpp.exe"  # Core spawns it
$env:NEXUSCORE_MODULE_NOTEPADPP_ADDR = "127.0.0.1:9104"          # …or dials one already running

$env:NEXUSCORE_NOTEPADPP_FOLDER_PATH = "C:\Users\you\Documents\notes"  # required, no default
```

`NEXUSCORE_NOTEPADPP_FOLDER_PATH` is the third use of the contract's "non-secret
configuration goes over the environment at spawn time, not over gRPC" rule, and
the third user of the `NEXUSCORE_<MODULE_ID>_<SETTING>` shape the AI module
chose. No plumbing was needed: `grpcmodule` spawns with `os.Environ()`. There is
no default on purpose — guessing at a folder and watching the wrong one is worse
than refusing to start. A missing path, a path that does not exist, and a path
that is not a directory are each a `Start` failure before anything else happens.
Changing it needs a Core restart, because it is read at spawn time.

**Event payload shapes** (also in `modules/notepadpp/README.md`, which is the
authority):

- `module.notepadpp.file_changed`, published by this module —
  `{path, op, size?, hash?}`. `op` is `created`, `modified`, `deleted` or
  `renamed`. `size` and `hash` (SHA-256, hex) are omitted for a deletion, for a
  file that could not be read when the event was published, and above
  `maxHashBytes` (8 MiB). A rename is reported against the path the file *left*;
  its arrival elsewhere is a separate `created`, because that is all the OS says.
- `module.notepadpp.write_request`, consumed by this module — `{path, content}`.
  Both required; `content` may be the empty string. It is a **whole-file write**,
  not an append or a patch. There is no result topic and no `file_changed` for
  it, so a write is not acknowledged — see `PLAN_BDEFGH_MERGE.md`.

Note the payload is byte-identical to Obsidian's and the topic noun is not:
`file_changed` here, `note_changed` there. Plan H named `file_changed`, so that
is what it is; `PLAN_BDEFGH_MERGE.md` records that a consumer wanting "any
watched file changed" now has two spellings to subscribe to.

**Paths on the bus are folder-relative and always forward-slash**, even though
this module targets Windows and a backslash would read naturally there. That is
the point: one spelling on the bus for every module, so a `path` from a
`file_changed` can be fed straight back into a `write_request`, and a consumer
written against the Obsidian module works here unchanged.

**What a write request is refused for**, before anything touches the disk: an
absolute path, a Windows drive letter (`C:/…`) or a UNC share (`//host/…`); any
`..` component at any depth; a backslash; a NUL byte; and any hidden component.
Hidden entries (`.git`, `.vscode`, anything dot-prefixed) are excluded in
**both** directions — not watched, not writable — because they are machine state
rather than files anyone is editing, and a dot-prefixed name is the one rule
that catches all of them, including this module's own temp files, without it
having to know which tools are in use.

**Writing is temp-file-plus-rename, never in place.** Content goes to
`.nexuscore-notepadpp-*.tmp` in the *same folder* (a rename is only atomic
within one filesystem, and on Windows only within one volume), is flushed to the
device, takes the mode the existing file had, and is then renamed over the
target — `MoveFileEx` with `MOVEFILE_REPLACE_EXISTING` on Windows. Notepad++ may
have the file open: a direct write truncates first, so a reader in that instant
sees a half-written file and a crash in that instant loses it. If another
program holds the target open without `FILE_SHARE_DELETE` the rename fails and
is logged — it cannot corrupt the file, because a failed rename leaves the old
one exactly as it was. A missing parent folder is created; nothing is ever
deleted. Writes are served one at a time.

**The self-write guard** is Plan G's verbatim: a 5s window *and* a content
fingerprint, the entry recorded *before* the rename so it cannot lose the race
against the event it exists to suppress, and dropped as soon as a change arrives
whose SHA-256 is not ours. Same consequence worth knowing: an external write of
byte-identical content within those 5 seconds is also suppressed.

**Watching.** `fsnotify` calls `ReadDirectoryChangesW` without `bWatchSubtree`,
so it watches one directory at a time; the tree is walked once at `Start` and
folders are added as they appear. Changes to a path are coalesced until it has
been quiet for `debounceInterval` (300ms), and no longer than `maxDebounce` (2s)
in total. This matters more than tidiness here: Notepad++ with **simple backup**
enabled renames the old file aside before writing the new one, so one save is a
rename plus a create plus writes — which is exactly the sequence `mergeOp` folds
into a single `created`. A `chmod` is not a change. A directory's own creation
or removal is never published as a file.

**Health.** `HealthCheck` reports `watching && folder.accessible()`: the watch
loop is running *and* the folder is still there, the second half checked **live**
with one `stat` rather than remembered — a folder on a removable drive or a
mapped network drive can go away underneath a running module. Nothing in Core
consumes it yet.

**Shutdown.** `Stop` sets `runState.stopping` (refusing new work), cancels the
module's context, closes the watcher, waits for a change already being
published, and only then closes the connection back to Core — in that order
because a publish in flight needs Core reachable to finish.

**Build / run / test.**

```bash
go build -o bin/notepadpp ./modules/notepadpp          # add .exe on Windows
go test ./modules/notepadpp/...
go run ./core/cmd/notepadppcheck -notepadpp bin/notepadpp   # offline, whole loop
GOOS=windows go build -o bin/notepadpp.exe ./modules/notepadpp
```

`notepadppcheck` stands up real Core infrastructure (event bus, memstore, and a
real file-backed `secrets.Store` in a temp dir, wrapped in a read counter),
registers the module through `grpcmodule.New` via `Manager`, and drives both
directions against a **real folder it creates in the OS temp directory**. It
asserts: `HealthCheck` is unhealthy before `Start`; a missing and an unusable
`NEXUSCORE_NOTEPADPP_FOLDER_PATH` are each clean `Start` failures naming what is
wrong, with the module marked `failed` and the bus and store still working; an
external edit becomes a `file_changed` on Core's real bus **and** in the store,
with the right path, size and hash and `source` assigned by Core; so does a file
in a folder created *after* `Start`; a `write_request` writes the file
atomically with no temp file left behind and publishes **nothing** back, while a
later external edit of that same file *is* published; a request naming
`../notepadppcheck-escaped.txt` writes nothing anywhere and the module keeps
serving what follows it; `HealthCheck` goes unhealthy when the folder is removed
underneath the running module; and `Stop` is clean with no secret ever read.
Nothing in it self-skips.

**Verification performed** (offline, Go 1.22.12, whole workspace): `gofmt -l`
clean; `go vet` clean for the host and for `GOOS=windows`; `go build` for core,
proto and all six modules; `GOOS=linux` and `GOOS=windows` cross-compiles as
`autotest.sh` now defines them; `go test` across the workspace, and
`go test -race -count=2` on `modules/notepadpp`; `notepadppcheck` end to end,
run repeatedly, all passing:

```
no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op
no-config:   Start failed cleanly for a missing and an unusable NEXUSCORE_NOTEPADPP_FOLDER_PATH, module status=failed
watch:       an external edit became module.notepadpp.file_changed on the bus and in the store (op=modified)
subfolder:   a folder created after Start is watched too
write:       a write_request wrote the file atomically and published nothing back
no-echo:     the guard suppressed our own write, not the file
containment: a request naming a path outside the folder wrote nothing, module still serving
folder-gone: HealthCheck went unhealthy when the watched folder disappeared
clean-stop:  Stop left no module process behind, and no secret was ever read
PASS: notepadpp module honours the contract (health before start, watch loop, atomic writes, no self-echo, clean stop)
```

`./autotest.sh` steps 1–11 all passed in this session (`gofmt`, `vet`, build +
both cross-compiles, `go test`, `pingcheck`, `discordcheck`, `telegramcheck`,
`aicheck`, `obsidiancheck`, `notepadppcheck`, and 17/17 on `smoke-test.sh`).
They were run in groups rather than in one scripted pass, for the sandbox reason
recorded under Plan G — this Linux sandbox will not keep a long-running script
alive across a single invocation window. On an ordinary machine run
`./autotest.sh` once and expect steps 1–11 to pass together. Step 12
(`npm run build`) still fails **in this Linux sandbox only**, for the
pre-existing reason recorded under Plans D, E, F and G: `web/node_modules` was
installed on Windows, so Vite cannot find `@rollup/rollup-linux-x64-gnu`.
Unrelated to Plan H; `rm -rf web/node_modules && npm install` fixes it on any
host.

**Not run here: Notepad++ itself.** The harness proves the filesystem contract,
which is the part that can be automated. Worth ten minutes with a real install
before anything depends on this, and specifically **with simple backup enabled
and disabled**, because that setting changes how Notepad++ writes a file. See
`PLAN_BDEFGH_MERGE.md`.

**One footgun this module introduces**, recorded here because it is a fact about
the deployed system rather than advice: `modules/obsidian` and
`modules/notepadpp` are the same watcher under two names, and nothing stops both
being pointed at the same folder. If they are, every save produces two events on
two topics, and each module announces the other's writes — the self-write guard
is per-process and knows nothing about its twin. `PLAN_BDEFGH_MERGE.md` has the
fix.

Reproduce everything with `./autotest.sh`.
