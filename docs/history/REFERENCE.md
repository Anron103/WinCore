# REFERENCE — what each merged plan added

Factual record of what each merged plan added to `nexuscore-core-v2` and how to
build, run, test, regenerate, and develop it. Carried from the repo-root
`mention.md`, which is kept as history.


| Document | Holds |
| --- | --- |
| `SETUP.md` | getting it running and connected |
| `KNOWN_BUGS.md` | what is broken, how to reproduce it, and the real fix |
| `OPERATIONS.md` | running it day to day |
| `TESTING.md` | the automated suite and the manual test guide |
| `ROADMAP.md` | what the next plan should act on |
| `REFERENCE.md` | what each merged plan added, in detail |

The per-plan record below is the *factual* half: what each plan added, which
files it touched, the exact wiring commands, the payload shapes, and the
verification that was performed. It is reference data, not advice.

Merged so far: Plan A (core admin essentials), Plan B (gRPC module contract +
proxy), Plan C (web admin dashboard), Plan D (Discord module), Plan E (Telegram
module), Plan F (AI module), Plan G (Obsidian module), Plan H (Notepad++
module), Plan I (rule engine), Plan J (scheduler), Plan K (task manager),
Plan L (cluster manager scaffolding), Plan M (sync manager), Plan N (workflow
engine).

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

---

## Plan I — rule engine

**What it adds.** The first Core component that *acts* rather than observes:
`core/internal/rules`, an in-process engine that subscribes to every event on
the bus, evaluates stored rules against each one, and republishes onto a
different topic (or invokes a callback) when a rule matches. It sits on top of
the event bus, not in place of any part of it — the bus routes by topic
pattern; a rule adds a payload condition the bus cannot express and an action
the bus does not have.

It is Core code deliberately. A module may publish only into its own
`module.<its id>.` namespace, so no module can ask another for anything; the
engine runs inside Core and is therefore the one component that can legitimately
route one module's output into another module's inbound topic. That is
`docs/KNOWN_BUGS.md` KB-1's preferred fix, built — with the scope check itself
untouched.

**Files — new (additive):**

- `core/internal/rules/rules.go` — the `Rule` type, `Action`, `Rule.Validate`
  and `Rule.Match` (topic pattern + optional payload field equality).
- `core/internal/rules/store.go` — `rules.Store` (`CreateRule`, `ListRules`,
  `UpdateRule`, `DeleteRule`) and `rules.ErrNotFound`.
- `core/internal/rules/engine.go` — `Engine`, `Config`, `EventSaver`,
  `NotifyFunc`, `SourceName`, `DefaultMaxChainDepth`, and the bounded
  id→depth map behind the chain limit.
- `core/internal/rules/rules_test.go`, `engine_test.go` — 23 matching/validation
  cases and 10 engine tests against the real bus and the real memstore.
- `core/internal/store/memstore/rules.go`, `rules_test.go` — the in-memory
  `rules.Store`.
- `core/internal/store/pgstore/rules.go` — the PostgreSQL `rules.Store`.
- `deploy/migrations/0003_rules.sql` — the `rules` table.
- `core/cmd/rulescheck/main.go` — the end-to-end proof harness (nine checks).

**Files — changed:**

- `core/internal/eventbus/eventbus.go` — `matches` → exported `Matches`, so the
  engine matches topics with the *same* matcher delivery uses rather than a
  second copy. One rename plus a doc comment; no behaviour change.
- `core/internal/store/memstore/memstore.go` — two fields (`rules`, `ruleSeq`)
  on the existing `Store`.
- `core/internal/store/pgstore/pgstore_test.go` — `TestPgstoreRulesRoundTrip`,
  self-skipping without `NEXUSCORE_DATABASE_URL` like the tests beside it.
- `core/internal/config/config.go` — `RulesEnabled`, `RulesReloadInterval`, and
  `getBool`/`getDuration` helpers that error on an unparseable value rather
  than silently defaulting.
- `core/cmd/nexuscore/main.go` — constructs the engine when
  `NEXUSCORE_RULES_ENABLED` is set.
- `autotest.sh` — new step 11 (`rulescheck`); the smoke test and the web
  dashboard shift to 12 and 13.

**The rule shape.**

```json
{
  "id": "…", "name": "github opened -> notepadpp",
  "topic": "webhook.github",
  "field": "action", "equals": "opened",
  "action": {"kind": "publish", "topic": "module.notepadpp.write_request"},
  "enabled": true,
  "created_at": "…", "updated_at": "…"
}
```

- `topic` is matched with `eventbus.Matches` — `*` matches everything, a
  trailing `.*` matches the prefix and anything below it, anything else must
  match exactly. Identical to a subscription's pattern, because it is the same
  function.
- `field` is a dotted path into the JSON payload (`action`,
  `pull_request.state`). Empty means topic-only. A literal dot in a key is not
  addressable.
- `equals` is compared textually against the JSON scalar at `field`: a string
  to its contents, a number to its **literal text as it appears in the payload**
  (`1` ≠ `1.0`, and an int64 chat id or a Discord snowflake survives intact,
  because decoding uses `json.Number`), a bool to `true`/`false`, null to
  `null`. An object or an array at `field` never matches — there is no textual
  form of one that is stable under key order.
- `action.kind` is `publish` (republish on `action.topic`) or `notify` (hand
  the event to the engine's `NotifyFunc` with `action.module`). `publish`
  requires a literal topic, not a pattern.
- `enabled: false` is stored, listed and skipped. Disabling is not deleting.

**What a published action does.** New event id (16 random bytes hex, matching
the HTTP API's format), `topic` from the action, `source` `"rules"`, `created_at`
now — and the **payload carried through byte-for-byte**. The point of the action
is putting an existing payload in front of a different consumer, which expects
the shape its own topic documents. The engine publishes then saves, the same
order the HTTP API and `CoreService.PublishEvent` use, so `GET /api/v1/events`
matches what the SSE stream announced.

**Reload — the mechanism, since the plan left it open.** Explicit
`Engine.Reload(ctx)`, plus an optional poll. `New` loads once; `Reload` re-reads
and swaps the set atomically (an in-flight event sees the old set or the new
one, never a mixture); `Config.ReloadInterval` /
`NEXUSCORE_RULES_RELOAD_INTERVAL` polls as well, for deployments where rules are
written straight into Postgres with nothing in-process to call `Reload`. A
stored rule that fails `Validate` is logged and skipped, not fatal.

**Chain bound.** A rule-produced event may match further rules, up to
`DefaultMaxChainDepth` (3) hops. Depth is tracked in the engine, in a
fixed-size (4096) insertion-ordered id→depth map, rather than as a field on
`eventbus.Event` — that type is shared with every module and the HTTP API, and
this is entirely an engine concern. `Config.MaxChainDepth` overrides it; a
negative value disables evaluation of everything. Hitting the limit logs
`rules: chain depth limit reached` and increments the counter `Engine.Stats()`
returns.

**Not blocking Publish.** The engine is an ordinary subscriber draining its own
channel on its own goroutine, so `Bus.Publish` drops for it exactly as for a
slow SSE client, and the engine may safely do slow work (a store write, a
notify callback) inline. Measured: 6096 publishes in ~3–4 ms with the engine
held inside an action that never returns. The same property is why the engine
publishing while draining its own channel cannot deadlock.

**Configuration.**

| Variable | Default | What it does |
| --- | --- | --- |
| `NEXUSCORE_RULES_ENABLED` | `false` | Construct the engine at startup |
| `NEXUSCORE_RULES_RELOAD_INTERVAL` | off | e.g. `30s`; poll the store as well as on `Reload()` |

Off by default because a rule can republish onto **any** topic, including the
module `*_request` topics nothing else in a running Core can reach and the AI
module's, which costs money. Both values error at boot if unparseable
(`NEXUSCORE_RULES_ENABLED=yes` is refused, not read as false). Startup logs
`rules: engine started rules=N max_chain_depth=3 reload_interval=…`.

**Persistence.** `rules.Store` is its own interface, not an extension of
`store.Store`, following the one-small-interface-per-concern pattern of
`store.Store` and `secrets.Store` — so a backend can implement rule persistence
without touching the event path, and `store.Store` was not widened a third time
(`KNOWN_BUGS.md` KB-19). `memstore.Store` and `pgstore.Store` each satisfy both
interfaces; the methods are named `*Rule(s)` rather than bare
`Create/List/Update/Delete` because on those types a bare `List` would sit next
to `ListEvents` and `ListRecords`.

The `rules` table stores `Rule.Field`/`Rule.Equals` as `match_field` /
`match_value` — `field` and `equals` both read as SQL keywords, and a column you
have to quote is a column someone will forget to quote. `action_kind` is TEXT,
not an enum, so adding an action kind stays an additive Go change.

**Build and run.**

```bash
go build ./...                              # or: go build nexuscore/core/...
go test nexuscore/core/internal/rules/...
go run nexuscore/core/cmd/rulescheck        # the end-to-end harness

# With the engine on (Postgres, since memstore starts empty every boot):
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0003_rules.sql
export NEXUSCORE_RULES_ENABLED=true
./nexuscore
```

**Verification performed.**

- `gofmt -l core proto modules` clean; `go vet` clean across the workspace;
  `go build` host, `GOOS=linux` and `GOOS=windows` all pass.
- `go test` across every module: 12 packages ok, including
  `nexuscore/core/internal/rules` (33 tests) and the new memstore rules CRUD
  tests. `-race` clean for the rules package.
- `rulescheck`: all nine checks pass — topic match with the payload unchanged on
  the bus *and* in the store, field condition narrowing one topic to one of
  three payloads, disabled rule stored/listed/never firing, `Reload()` both
  ways, poll reload, a self-feeding rule stopping after 3 hops, 6096 publishes
  in 3.4 ms against a wedged engine, notify reaching its callback, and `Close`
  stopping evaluation.
- Pre-existing harnesses re-run and unaffected: `pingcheck`, `discordcheck`,
  `aicheck`, plus `smoke-test.sh` (17 passed, 0 failed) — which also confirms a
  real Core still boots and serves with these changes in.
- Live Core: boots silently with the flag unset; with
  `NEXUSCORE_RULES_ENABLED=true NEXUSCORE_RULES_RELOAD_INTERVAL=30s` logs
  `rules: engine started rules=0 max_chain_depth=3 reload_interval=30s` and
  serves normally; `NEXUSCORE_RULES_ENABLED=yes` and
  `NEXUSCORE_RULES_RELOAD_INTERVAL=soon` are each refused at boot with the
  variable named.
- **Not verified:** the pgstore rules round trip (no PostgreSQL in the build
  environment — the test self-skips, exactly like the two beside it), and a
  rule firing inside a running Core, which needs either Postgres or the rules
  API that does not exist yet (`KNOWN_BUGS.md` KB-1). `docs/TESTING.md` §14 is
  the procedure for both.

**What Plan I deliberately did not build.**

- **No rules API.** Not in the plan's expected result. The consequence is
  KB-1's remaining half: `INSERT` is the only way to write a rule.
- **No time-window condition.** The plan's Scope names one as an example; its
  Expected result's "at minimum" list does not include it. One field, one
  clause in `Match`, one column when someone wants it.
- **No boolean combinators, negation, or a second field test.** One topic
  pattern and one field test covers the routing this exists for; every extra
  operator is a query language nobody asked for yet.
- **No payload transformation.** A rule re-routes a payload; it does not
  rewrite one. That would be a new action kind.
- **No rate limit or spend ceiling.** KB-2, and now overdue — see
  `docs/ROADMAP.md` part 3.

## Plan J — scheduler

**What it adds.** The one event source in the Core that is not downstream of
something arriving: `core/internal/scheduler`, an in-process component that runs
one cron entry per stored schedule and publishes a synthetic event on the bus
when one fires. Everything else in the system reacts — a webhook, a module's
observation, a rule matching one of those. A schedule starts on its own, which
is what makes "publish a summary every morning at seven" expressible at all.

It is Core code for the same reason the rule engine is: a module may publish
only into its own `module.<its id>.` namespace, so no module could own a topic
that other components are meant to react to. It is deliberately *less* capable
than the rule engine — a schedule has no action, no condition and no
operator-supplied payload. Its whole effect is one event, and what happens next
is a rule's business or a module's own subscription. The Scheduler never calls
into a module, and nothing in the package imports one.

**Files — new (additive):**

- `core/internal/scheduler/schedule.go` — the `Schedule` type, `Validate`,
  `TopicFor`, `TopicPrefix`, `MinInterval`, and the single cron parser both
  `Validate` and the `Scheduler` use.
- `core/internal/scheduler/store.go` — `scheduler.Store` (`CreateSchedule`,
  `ListSchedules`, `UpdateSchedule`, `DeleteSchedule`) and
  `scheduler.ErrNotFound`.
- `core/internal/scheduler/scheduler.go` — `Scheduler`, `Config`, `EventSaver`,
  `SourceName`, `Reload`, `Stop`, `Stats`, `Entries`.
- `core/internal/scheduler/README.md` — the cron-versus-interval decision the
  plan's step 1 asked to be written down, plus the dialect, the topic
  convention and what the package deliberately will not do.
- `core/internal/scheduler/schedule_test.go`, `scheduler_test.go` — 26
  validation cases and 10 scheduler tests against the real bus and the real
  memstore.
- `core/internal/store/memstore/schedules.go`, `schedules_test.go` — the
  in-memory `scheduler.Store`.
- `core/internal/store/pgstore/schedules.go` — the PostgreSQL
  `scheduler.Store`.
- `deploy/migrations/0004_schedules.sql` — the `schedules` table.
- `core/cmd/schedulercheck/main.go` — the end-to-end proof harness (nine
  checks).

**Files — changed:**

- `core/go.mod` — adds `github.com/robfig/cron/v3 v3.0.1`. It has zero
  third-party dependencies of its own, so nothing arrives transitively.
- `core/internal/store/memstore/memstore.go` — two fields (`schedules`,
  `scheduleSeq`) on the existing `Store`, and the doc comment now names three
  interfaces rather than two.
- `core/internal/store/pgstore/pgstore_test.go` —
  `TestPgstoreSchedulesRoundTrip`, self-skipping without
  `NEXUSCORE_DATABASE_URL` like the two tests beside it.
- `core/internal/config/config.go` — `SchedulerEnabled`,
  `SchedulerReloadInterval`, `SchedulerLocation`.
- `core/cmd/nexuscore/main.go` — constructs the Scheduler when
  `NEXUSCORE_SCHEDULER_ENABLED` is set.
- `autotest.sh` — new step 12 (`schedulercheck`); defectcheck, the smoke test
  and the web dashboard shift to 13, 14 and 15.

**Deliberately untouched:** `eventbus`, `store.Store`, `rules`, the HTTP API,
the module contract. The Scheduler is a publisher and nothing else, so it needed
no change to what it publishes on.

**The schedule shape.**

```json
{
  "id": "…",
  "name": "nightly-summary",
  "cron": "0 7 * * *",
  "enabled": true,
  "created_at": "…", "updated_at": "…"
}
```

- `name` identifies the schedule **and** names its topic. It is validated the
  way a module id is (`docs/KNOWN_BUGS.md` KB-18): 1–64 characters of lowercase
  letters, digits and hyphens, starting with a letter. A dot would redraw the
  namespace, a `*` would turn the topic into a pattern.
- `cron` is the standard **five-field** dialect (minute, hour, day-of-month,
  month, day-of-week) plus the `@` descriptors. There is no seconds field:
  adding one changes what every five-field expression means, and `@every 30s`
  covers sub-minute triggers without that ambiguity.
- `enabled: false` is stored, listed and given no timer. Disabling is not
  deleting.
- There is **no topic column**. See below.
- There is **no payload column**. A trigger that could also carry arbitrary
  content is two features, and the second belongs to whatever reacts to the
  event.

**The topic is derived, not stored.** A schedule fires on
`scheduler.<name>.fired`, computed by `scheduler.TopicFor`. The plan lists "a
topic to publish on firing" among the minimum fields and then states the
convention; those are one requirement, and deriving the topic is what makes the
convention a convention instead of a default that can be quietly opted out of.
An operator who knows a schedule is called `nightly-summary` can write the rule
that answers it without looking anything up, and two schedules can never
contend for one topic — which is also why `schedules.name` is `UNIQUE`, the
only configuration table in this repo that is.

**The cron dialect.**

```
0 7 * * *                        07:00 every day
*/15 * * * *                     every quarter hour
0 9 * * 1-5                      09:00 on weekdays
@daily / @hourly / @weekly       midnight / on the hour / Sunday midnight
@every 90m                       every 90 minutes from start-up
CRON_TZ=Europe/Prague 0 7 * * *  07:00 Prague time, whatever the Core's zone is
```

Expressions are evaluated in `Config.Location`
(`NEXUSCORE_SCHEDULER_TIMEZONE`, default the host's local zone) because an
operator who writes `0 7 * * *` means their own seven o'clock. A schedule
needing a different zone says so inline with `CRON_TZ=`.

**One second is the floor.** `robfig/cron` silently rounds a sub-second
`@every` up, so `@every 100ms` would parse cleanly and then fire once a second
— ten times slower than it reads. `Validate` refuses anything below
`scheduler.MinInterval` rather than let the expression mean something other than
what it says, which is the same call this system makes for
`NEXUSCORE_RULES_ENABLED=yes`.

**What a firing does.** New event id (16 random bytes hex, matching the HTTP
API's and the rule engine's format), `topic` from the convention, `source`
`"scheduler"`, `created_at` now, and a small JSON payload:

```json
{
  "schedule": "nightly-summary",
  "schedule_id": "…",
  "cron": "0 7 * * *",
  "fired_at": "2026-07-31T07:00:00.001234Z"
}
```

Only what a consumer cannot reconstruct from the topic. The Scheduler publishes
then saves, the same order the HTTP API, `CoreService.PublishEvent` and the rule
engine use, so `GET /api/v1/events` matches what the SSE stream announced.

**Reload restarts one timer, not all of them.** `Reload(ctx)` re-reads the store
and applies the *difference*, comparing on (name, expression) only. A schedule
that did not change keeps the cron entry it already had, and with it its next
firing time; a schedule whose row changed is removed and re-added; a schedule
that is gone or newly disabled is removed. Rebuilding everything would be
correct and would also reset every schedule's phase — a daily schedule reloaded
at 06:59 waits another 24 hours. An update that only moves `updated_at`
deliberately costs nothing. As with the rule engine the explicit call is the
mechanism and `NEXUSCORE_SCHEDULER_RELOAD_INTERVAL` is the fallback, for
deployments where schedules are written straight into Postgres with nothing
in-process to call `Reload`. A stored schedule that fails `Validate` is logged
and skipped, not fatal.

**A firing that fails does not stop the others.** cron runs each job on its own
goroutine, so a slow firing delays only itself and an unrecovered panic would
otherwise kill the process and every other schedule with it. `fire` recovers,
counts (`Stats().Failed`) and logs. A store write that fails is logged and the
event has already reached the bus — `Bus.Publish` neither blocks nor returns an
error, so "failed to publish" is not a case that exists here.

**Stop is clean.** `Scheduler.Stop` closes the poll goroutine, waits for it,
then waits on `cron.Stop().Done()` — which completes only once every job already
running has returned — and clears the entry map. Idempotent, and safe to call
concurrently: a second caller waits for the first to finish rather than
returning early.

**Configuration.**

| Variable | Default | What it does |
| --- | --- | --- |
| `NEXUSCORE_SCHEDULER_ENABLED` | `false` | Construct the Scheduler at startup |
| `NEXUSCORE_SCHEDULER_RELOAD_INTERVAL` | off | e.g. `30s`; poll the store as well as on `Reload()` |
| `NEXUSCORE_SCHEDULER_TIMEZONE` | host local zone | e.g. `Europe/Prague`; what `0 7 * * *` means |

Off by default, but **not** for the rule engine's reason: a schedule can only
publish into `scheduler.<its name>.fired`, which nothing acts on until a rule
says so, so the capability is not what needs consent. It is off because
switching it on against a `NEXUSCORE_DATABASE_URL` that has not had
`0004_schedules.sql` applied is a boot failure, and an upgrade should not break
a running Core by default. All three values error at boot if unparseable — an
unknown IANA zone is refused with the variable named rather than every schedule
quietly running in UTC. Startup logs
`scheduler: started schedules=N location=… reload_interval=…`.

**Persistence.** `scheduler.Store` is its own interface, not an extension of
`store.Store` and not a second use of `rules.Store`, following the
one-small-interface-per-concern pattern (`KNOWN_BUGS.md` KB-19). `store.Store`
was not widened a fourth time. `memstore.Store` and `pgstore.Store` each satisfy
all three interfaces; the methods are named `*Schedule(s)` rather than bare
`Create/List/Update/Delete` because on those types a bare `List` would sit next
to `ListEvents`, `ListRecords` and `ListRules`.

The `schedules` table stores `Schedule.Cron` as `cron_expr` — a column called
`cron` reads as the table rather than as the field in it. `name` is `UNIQUE`
because it is the topic. There is no "next run" or "last run" column: the next
firing time is derived by the running Scheduler (`Entries()`), and persisting it
would create a second source of truth that is wrong for as long as the Core is
down.

**Build and run.**

```bash
go build ./...                                  # or: go build nexuscore/core/...
go test nexuscore/core/internal/scheduler/...
go run nexuscore/core/cmd/schedulercheck        # the end-to-end harness

# With the scheduler on (Postgres, since memstore starts empty every boot):
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0004_schedules.sql
psql "$NEXUSCORE_DATABASE_URL" -c "
INSERT INTO schedules (name, cron_expr, enabled)
VALUES ('nightly-summary', '0 7 * * *', true);"
export NEXUSCORE_SCHEDULER_ENABLED=true
./nexuscore
```

**Verification performed.**

- `gofmt -l core proto modules` clean; `go vet` clean across the workspace;
  `go build` host, `GOOS=linux` and `GOOS=windows` all pass.
- `go test` across every workspace module, including
  `nexuscore/core/internal/scheduler` (13 tests) and the new memstore schedule
  CRUD tests. `-race` clean for the scheduler package.
- `schedulercheck`: all nine checks pass — a stored schedule firing on the
  convention's topic with the name, id, expression and firing time in the
  payload and a distinct event id each time; the event in the store as well as
  on the bus, byte-for-byte; a rule on `scheduler.<name>.fired` turning a
  firing into `module.ai.completion_request` with the schedule's payload
  intact; a disabled schedule stored, listed, given no timer and never firing;
  a targeted reload leaving an unchanged schedule's next firing time exactly
  where it was while one timer is restarted, one removed and one added; the
  poll picking up a schedule with nobody calling `Reload`; a firing whose store
  write fails *and* one whose store write panics each leaving the other
  schedules running; a name that would redraw the topic namespace and an
  `@every` below the floor both refused on write; and `Stop` cancelling every
  timer and the poll with nothing firing after it.
- Pre-existing harnesses re-run and unaffected — `autotest.sh` end to end.
- **Not verified:** the pgstore schedules round trip (no PostgreSQL in the
  build environment — the test self-skips, exactly like the two beside it), and
  a schedule firing inside a running Core, which needs either Postgres or the
  schedules API that does not exist yet. `docs/TESTING.md` §15 is the procedure
  for both.

**What Plan J deliberately did not build.**

- **No schedules API.** Not in the plan's expected result. The consequence is
  Plan I's gap repeating: `INSERT` is the only way to write a schedule, so a
  `memstore` deployment can never have one. See `docs/ROADMAP.md` part 4.
- **No misfire or catch-up policy.** A Core down at 07:00 misses that day's
  firing; there is no "run it late" and no record that it was missed.
- **No per-schedule timezone column.** One process-wide zone with `CRON_TZ=` as
  the inline escape hatch. A column is right once schedules have owners.
- **No overlap guard.** cron does not skip a firing because the previous one is
  still running. Harmless for the Scheduler, which only publishes; the bound
  belongs on whatever does the work.
- **No dashboard view and no smoke-test coverage.** Both need the API first.

---

## Plan K — task manager

**What it adds.** `core/internal/tasks`, the record of async work a module
currently has in flight, plus the one RPC that lets a module keep it up to
date. It exists because the event bus cannot answer "is it still going?". An
event is a fact about an instant — *a completion was requested*, *a completion
came back* — and the interval between two of them is not represented anywhere.
A module that dies mid-job publishes the first event and never the second, and
nothing in the Core can tell that from a job that is merely slow. A Task is
exactly that missing interval, with a status that moves.

It is deliberately **not** general module storage. Module data is
`module_records` (`docs/ARCHITECTURE.md` §7), typed by the
`(module_id, record_type)` pair and opaque to Core; a Task is operational
metadata Core itself understands, which is why it has a fixed set of statuses
and its own table rather than being a `record_type`. Nothing here carries a
payload, and nothing here is for anything but job status.

**Files — new (additive):**

- `core/internal/tasks/task.go` — the `Task` type, `Status` and its four
  values, `Statuses`, `Status.Valid`, `Status.Terminal`, `Validate`,
  `Normalize`.
- `core/internal/tasks/store.go` — `tasks.Store` (`CreateTask`,
  `UpdateTaskStatus`, `GetTask`, `ListTasks`), `tasks.Filter` and
  `tasks.ErrNotFound`.
- `core/internal/tasks/task_test.go` — status, validation, and the
  error-handling invariants.
- `core/internal/store/memstore/tasks.go`, `tasks_test.go` — the in-memory
  `tasks.Store`, including `DefaultMaxTasks`.
- `core/internal/store/pgstore/tasks.go` — the PostgreSQL `tasks.Store`.
- `core/internal/module/grpcmodule/tasks_test.go` — the handler's scoping,
  validation and wire-mapping tests.
- `deploy/migrations/0005_tasks.sql` — the `tasks` table.
- `core/cmd/taskcheck/main.go` — the end-to-end proof harness (seven checks).

**Files — changed:**

- `proto/module.proto` — **additive only**: one new RPC
  (`CoreService.ReportTaskStatus`), one new enum (`TaskStatus`) and three new
  messages (`Task`, `ReportTaskStatusRequest`, `ReportTaskStatusResponse`). No
  existing field renumbered, renamed or removed, so Parts D–H keep working
  unchanged and simply gain the ability to call it.
- `proto/gen/go/modulev1/module.pb.go`, `module_grpc.pb.go` — regenerated.
- `proto/README.md` — a note that protoc reports the same release as `v5.27.3`
  or `v27.3.0` depending on the build, so that line moving is not a version
  drift.
- `core/internal/module/module.go` — one field, `Deps.Tasks`. This is the
  struct extending rather than the `Module` interface growing a method, which
  is what `Deps`' own comment asks for; every existing module keeps compiling.
- `core/internal/module/grpcmodule/coreservice.go` — the `ReportTaskStatus`
  handler and the wire↔Go status mapping.
- `core/internal/module/grpcmodule/coreservice_test.go` — `newTestCore` now
  wires `Deps.Tasks`.
- `core/internal/store/memstore/memstore.go` — two fields (`tasks`, `taskSeq`)
  on the existing `Store`; the doc comment now names four interfaces.
- `core/internal/store/pgstore/pgstore_test.go` —
  `TestPgstoreTasksRoundTrip`, self-skipping without `NEXUSCORE_DATABASE_URL`
  like the three tests beside it.
- `core/cmd/nexuscore/main.go` — fills `Deps.Tasks` from the active store.
- `autotest.sh` — new step 13 (`taskcheck`); defectcheck, the smoke test and
  the web dashboard shift to 14, 15 and 16.

**Deliberately untouched:** `eventbus`, `store.Store`, `rules`, `scheduler`,
the HTTP API, `ModuleService`. Task reporting adds nothing to what a module
must implement.

**The task shape.**

```json
{
  "id": "…",
  "module_id": "ai",
  "kind": "completion",
  "status": "running",
  "error": "",
  "created_at": "…", "updated_at": "…"
}
```

- `module_id` is set by Core from the calling module's **bound identity**, never
  from the request (`docs/ARCHITECTURE.md` §9). There is no `module_id` field on
  the request to forge in the first place.
- `kind` is a short module-defined label (`"completion"`, `"ocr"`). Core never
  interprets it; it exists so a module with two sorts of slow job can tell them
  apart in a list. Set once, at open — a later report does not change it.
- `status` is one of exactly four values. See below.
- `error` is only meaningful with `failed`. Any other status clears it.
- There is **no payload, result or progress column.** A result belongs on the
  bus (`PublishEvent`) or in the record store (`SaveRecord`); a percentage is a
  second reporting vocabulary that only some jobs can supply.

**The four statuses are a closed set.**

| Status | Means | Terminal |
| --- | --- | --- |
| `pending` | accepted but not started — queued, or waiting on a rate limit | no |
| `running` | in flight | no |
| `done` | finished successfully | yes |
| `failed` | finished unsuccessfully; expects `error` to say something | yes |

Closed because a module that could invent a status would make "how many jobs
are stuck" unanswerable without knowing every module's private vocabulary,
which is the thing a shared task record exists to prevent. A terminal task is
not *locked*, though: a module that retries in place and reports `running`
again is describing something real, and refusing it would only push the module
into inventing a second task.

**One RPC, and an empty id means "open".**

```protobuf
rpc ReportTaskStatus(ReportTaskStatusRequest) returns (ReportTaskStatusResponse);
```

`task_id` empty → Core creates the task, assigns the id, the owner and the
timestamps, and returns them; the module holds the id and passes it on every
subsequent report. `task_id` set → that task moves to the reported status. One
RPC is what the plan specifies, and Core assigning the id is the same call
`rules`, `schedules` and `module_records` all make — two callers that both pick
`"job-1"` produce one task that disagrees with itself.

`TASK_STATUS_UNSPECIFIED` is proto3's zero value, so it is exactly what a caller
sends by forgetting the field. It is **refused**, not defaulted to `pending`:
defaulting would turn an omission into a claim about the job, and the whole
point of the record is that its status is trustworthy.

**A task belongs to the module that opened it.** The bound-identity anchor means
there is nothing to forge on create; the check that has to exist is on the
*update* path, where an id alone would otherwise be enough to march someone
else's job to `failed`. `ReportTaskStatus` reads the task first and compares the
owner. A mismatch is reported as **`NotFound`, not `PermissionDenied`** — a
`PermissionDenied` would confirm the id exists and belongs to someone else,
which is itself a fact about tasks outside the caller's namespace. From the
module's side, "someone else's" and "nobody's" are the same answer.

**Error messages follow the status.** `Task.Normalize` clears `error` on any
non-`failed` status and truncates a long one to 4 KiB. Both are applied in Go,
in one place, so the two backends cannot drift: a task that reads `running`
while still carrying last attempt's reason is the record that gets misread at
three in the morning, and a provider's whole HTML error page stored once per
failed job is how an operational table becomes a content store.

**There is no `NEXUSCORE_TASKS_ENABLED`, and that is a decision.** The rule
engine is off by default because it can publish anywhere — the capability needs
an operator's consent. The scheduler is off because enabling it against a
database missing `0004_schedules.sql` fails at boot. Neither argument applies
here: a task record causes nothing to happen, and nothing loads tasks at
startup, so a Core pointed at a database without `0005_tasks.sql` boots and
serves normally and the missing table surfaces on the first module that
reports, to that module only. **Opt-in is the module's**, expressed by calling
`ReportTaskStatus` at all. A module that never calls it has no tasks and is
unaffected — which is the plan's one hard constraint, and `taskcheck`'s
`silent` check is what keeps it true.

If the active store does not persist tasks, `Deps.Tasks` is nil and
`ReportTaskStatus` answers `Unavailable`. Both backends satisfy the interface
today, so that is a belt-and-braces path rather than a live branch — the
difference from the rules wiring is that it degrades instead of refusing to
start, because nothing was switched on to disappoint.

**Persistence.** `tasks.Store` is its own interface — not an extension of
`store.Store`, not a fourth use of `rules.Store` or `scheduler.Store` —
following the one-small-interface-per-concern pattern (`KNOWN_BUGS.md` KB-19).
`store.Store` was not widened a fifth time. `memstore.Store` and `pgstore.Store`
each satisfy all four interfaces; the methods are named `*Task(s)` rather than
bare `Create/Update/Get/List` because on those types a bare `List` would sit
beside `ListEvents`, `ListRecords`, `ListRules` and `ListSchedules`.

`ListTasks` takes a `tasks.Filter` (`ModuleID`, `Status`, `Limit`) rather than
positional arguments, because this is the first `List` here whose narrowing is
more than one dimension and `List(ctx, "", "", 0)` is a call site nobody can
decode. It returns **newest first, by `updated_at`** — the opposite of
`ListRules` and `ListSchedules`, which list configuration and are read whole.
A task changes after it is written, which is what distinguishes it from an
event, so "what has been happening" is answered by when a row last moved.

**memstore caps finished tasks and refuses to cap live ones.** Tasks are
history, so they grow with traffic the way events do — one per AI completion on
a Core left running for a week is the same slow leak `DefaultMaxEvents` exists
to bound (KB-5). `DefaultMaxTasks` is 10,000, and eviction drops the oldest
**terminal** tasks only. A bound that evicted by insertion order would
eventually drop a task that is still running, which is the single record here
worth keeping. A store whose cap can only be met by forgetting live work grows
instead: 10,000 simultaneously unfinished jobs is a module that has stopped
reporting completion, and a table that keeps growing is the honest symptom of
it. Rules and schedules need no cap for the opposite reason — an operator
writes those by hand and there are a handful.

**Build and run.**

```bash
go build ./...                              # or: go build nexuscore/core/...
go test nexuscore/core/internal/tasks/...
go run nexuscore/core/cmd/taskcheck         # the end-to-end harness

# Regenerating the stubs after the proto change (see proto/README.md):
protoc -I proto \
  --go_out=proto      --go_opt=module=nexuscore/proto \
  --go-grpc_out=proto --go-grpc_opt=module=nexuscore/proto \
  proto/module.proto

# With Postgres, so tasks survive a restart:
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0005_tasks.sql
psql "$NEXUSCORE_DATABASE_URL" -c "SELECT id, module_id, kind, status, error, updated_at
                                     FROM tasks ORDER BY updated_at DESC LIMIT 20;"
```

There is no environment variable to set and no route to call: today `psql` (or
`memstore` plus a harness) is the only way to *read* a task back. See "what
Plan K deliberately did not build".

**What a module does.** In Go, against the generated stubs:

```go
core := modulev1.NewCoreServiceClient(conn)

// Open the task when the slow work starts. Core assigns the id.
opened, err := core.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
    Kind:   "completion",
    Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
})
id := opened.GetTask().GetId()

// …and again when it ends, either way.
_, err = core.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
    TaskId: id,
    Status: modulev1.TaskStatus_TASK_STATUS_FAILED,
    Error:  "provider returned 500",
})
```

No module does this yet — see below.

**Verification performed.**

- `gofmt -l core proto modules` clean; `go vet` clean across the workspace;
  `go build` host, `GOOS=linux` and `GOOS=windows` all pass.
- `go test` across every workspace module, including
  `nexuscore/core/internal/tasks`, the new memstore task tests and the new
  `grpcmodule` handler tests.
- The proto change confirmed additive: the only non-addition in the regenerated
  stubs is gofmt realigning an existing constant block and the protoc version
  string, and every pre-existing module harness re-runs unchanged.
- `taskcheck`: all seven checks pass — a module opening a task over a real gRPC
  connection with Core assigning the id, owner and timestamps; `pending →
  running → done` moving one task rather than three, into the store the Core is
  actually using; a failed report carrying its reason and any later status
  clearing it; a second module refused when it reports against the first
  module's task, and refused as `NotFound`; an unset status refused with nothing
  written; `ListTasks` narrowing by module and status, newest first; and a
  module that never reports task status publishing, saving records and running
  with no task ever created.
- Pre-existing harnesses re-run and unaffected — `autotest.sh` end to end.
- **Not verified:** the pgstore tasks round trip (no PostgreSQL in the build
  environment — the test self-skips, exactly like the three beside it), and a
  real module reporting from its own process, which needs a module that
  reports. `docs/TESTING.md` §16 is the procedure for both.

**What Plan K deliberately did not build.**

- **No tasks API.** The plan's step 5 calls a `GET /api/v1/tasks` route "a
  reasonable follow-on, not required to consider this part done", and its
  Expected result does not list one. The consequence is Plan I's and Plan J's
  gap repeating for the third time: with `memstore` there is no way to read a
  task at all, and with `pgstore` it is a `SELECT`. See `docs/ROADMAP.md`
  part 5.
- **No module reports task status yet.** `modules/ai` is the obvious first
  caller — a completion is the slow job the plan names — but adding it is Part
  F's work, not this one's. `taskcheck` drives the contract with a fake caller,
  which is what the plan sanctions building against.
- **No timeout, staleness or reaping.** A task left `running` by a module that
  died stays `running` forever. Nothing sweeps, and nothing marks a task stale.
- **No events on task transitions.** A task changing status puts nothing on the
  bus, so nothing can react to one.
- **No dashboard view and no smoke-test coverage.** Both need the API first.

---

## Plan L — cluster manager scaffolding

**What it adds.** `core/internal/cluster`, the membership half of running
NexusCore on more than one machine: what part this node plays, and which other
Cores it knows about. Two new environment variables, a `cluster.Manager` built
in `main.go`, and one log line at startup. Nothing else in the Core behaves
differently for having a role.

That is the whole of it on purpose. The networking, the replication and the
question of how peers find and authenticate each other are Part M's (the Sync
Manager, `docs/ARCHITECTURE.md` §7), which needs a second real node to test
against. What can be built and proved with one node is the state that work will
read — a validated role, a peer list parsed from configuration, and one place
that holds both — so this part is solo-testable by construction.

**Files — new (additive):**

- `core/internal/cluster/role.go` — the package doc, `Role` and its three
  values, `Roles`, `DefaultRole`, `Role.Valid`, `Role.String`, `ParseRole`.
- `core/internal/cluster/manager.go` — `Node`, `Node.Seen`, `Manager`,
  `Config`, `New`, the read-only `Role()`, `Peers()` and `PeerAddrs()`
  accessors, and `ParsePeers`.
- `core/internal/cluster/role_test.go`, `manager_test.go` — the closed role
  set, parsing and its refusals, peer parsing, and that `Peers()` hands out a
  copy.
- `core/internal/config/cluster_test.go` — the two variables through
  `config.Load`, including the boot errors.
- `core/cmd/clustercheck/main.go` — the end-to-end proof harness (eight
  checks), which builds on a real Core binary for the two claims only the
  wired-up program can make.

**Files — changed:**

- `core/internal/config/config.go` — two fields (`Role cluster.Role`,
  `Peers []string`), parsed in `Load` and documented in its env-var list.
- `core/cmd/nexuscore/main.go` — builds the `cluster.Manager` immediately after
  `config.Load` (before the store is opened, so a bad role is refused before
  anything external is touched) and logs the membership line.
- `autotest.sh` — new step 14 (`clustercheck`); defectcheck, the smoke test and
  the web dashboard shift to 15, 16 and 17.

**Deliberately untouched:** `eventbus`, `store.Store`, `rules`, `scheduler`,
`tasks`, the HTTP API, `proto/module.proto`, every module. Nothing a module
implements changed, and no migration was added — a role is configuration, not a
record.

**The roles.**

| Role | Means |
| --- | --- |
| `client-only` | Runs modules for the person at this machine; keeps nothing on anyone else's behalf. The default. |
| `server` | A Core other nodes are expected to reach — the always-on box, typically headless (§6). |
| `server+aggregate` | A server that additionally holds the merged view of what the other nodes have. |

They are a closed set: an unrecognized value is refused, and there is no
`unknown` role. Surrounding whitespace and letter case are tolerated
(`" Server "` loads as `server`); synonyms are not (`aggregate`, `primary`).

**The peer shape.** A `cluster.Node` is `{id, addr, role, last_seen}`. For a
statically configured peer the id **is** the address — identity comes out of a
handshake and there is no handshake yet — and `role` and `last_seen` are left at
their zero values, meaning *not known* and *never seen*. Nothing in this part
contacts a peer, so anything else in those two fields would be a guess recorded
as a fact.

**Configuration.**

| Variable | Default | What it does |
| --- | --- | --- |
| `NEXUSCORE_ROLE` | `client-only` | This node's role; also `server` or `server+aggregate` |
| `NEXUSCORE_PEERS` | none | Comma-separated peer addresses, e.g. `10.0.0.2:8080,10.0.0.3:8080` |

Both are read once, at startup. **Changing a role takes a restart**, and so does
changing the peer list — this system's multi-node behaviour is config-driven
rather than negotiated, so there is no live renegotiation to race with and no
state machine that can disagree with the operator.

`NEXUSCORE_ROLE` is resolved to a typed `cluster.Role` inside `config.Load` for
the same reason `NEXUSCORE_SCHEDULER_TIMEZONE` is resolved to a `*time.Location`
there: an unrecognized value stops the Core at boot with the variable named and
the three valid values listed, rather than falling back to the default. The
failure that avoids is quiet — a typo that demotes a server to a client gives a
Core that works perfectly and keeps nothing.

`NEXUSCORE_PEERS` splits like `NEXUSCORE_CORS_ORIGINS` (trimmed, blanks
dropped, so `"a, b,"` and `"a,b"` are the same list) but refuses a repeated
address like `NEXUSCORE_MODULES` does: a duplicate is always a typo or a bad
paste, and both silent options are wrong — deduplicating hides it, keeping both
would have Part M open two connections to one node and count it twice. A peer
address is **not** checked for shape, because what a peer address *is* is the
transport question Part M answers.

**Startup.** The membership line is logged before the listener opens:

```
level=INFO msg="nexuscore: cluster membership" role=server+aggregate peers=2 \
  peer_addrs=10.0.0.2:8080,10.0.0.3:8080
```

A single-node Core logs `role=client-only peers=0`, which is not a degraded
state. The line exists because a node's role is otherwise invisible: a machine
meant to be a server that came up client-only looks identical from the outside
until somebody goes looking for data it was never keeping.

**Build and run.**

```bash
go build ./...                                  # or: go build nexuscore/core/...
go test nexuscore/core/internal/cluster/...
go test nexuscore/core/internal/config/...

# A single-node Core — no configuration needed, this is the default:
NEXUSCORE_WEBHOOK_SECRET=dev NEXUSCORE_ADMIN_TOKEN=dev ./nexuscore

# A headless box that other nodes reach, holding the merged view:
NEXUSCORE_ROLE=server+aggregate \
NEXUSCORE_PEERS=10.0.0.2:8080,10.0.0.3:8080 \
NEXUSCORE_WEBHOOK_SECRET=dev NEXUSCORE_ADMIN_TOKEN=dev ./nexuscore

# The end-to-end harness (autotest step 14 does both lines):
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go run nexuscore/core/cmd/clustercheck -core /tmp/nexuscore
```

**Reading it from Go.**

```go
mgr, err := cluster.New(cluster.Config{Role: cfg.Role, Peers: cfg.Peers})
if err != nil {
    return err
}
mgr.Role()      // cluster.Role — "client-only", "server", "server+aggregate"
mgr.Peers()     // []cluster.Node, a copy; role and last-seen are zero
mgr.PeerAddrs() // []string, for the log line
```

There is no setter, on purpose. See `docs/ROADMAP.md` part 6.

**Verification performed.**

- `gofmt -l core proto modules` clean; `go vet` clean across the workspace;
  `go build` host, `GOOS=linux` and `GOOS=windows` all pass.
- `go test` across every workspace module, including the new
  `nexuscore/core/internal/cluster` tests and the new `config` tests.
- `clustercheck`: all eight checks pass — an unset `NEXUSCORE_ROLE` loading as
  client-only with no peers; all three roles loading with case and spacing
  tolerated and `aggregate`/`primary`/`client`/`server-aggregate` refused; an
  unknown role and a repeated peer each refused with the variable named; the
  peer list parsing in order with each peer's role and last-seen unknown;
  `Peers()` handing out a copy and `*cluster.Manager` carrying no mutator at
  all; a real Core binary logging its role and peers before it serves; and a
  fully started Core with two peers configured — one of them a listener the
  harness owns and watches — connecting to neither.
- Pre-existing harnesses re-run and unaffected — `autotest.sh` end to end.
- **Not verified:** anything involving a second node, which is Part M by
  definition. `docs/TESTING.md` §17 is the manual procedure for the two
  configurations that can be checked by hand today.

**What Plan L deliberately did not build.**

- **No networking of any kind.** No dial, no discovery, no handshake, no
  heartbeat — the constraint is checked, not just stated: `clustercheck` gives a
  Core a peer address it owns and asserts nothing connects.
- **No sync, replication or leader election.** Explicitly Part M, and only once
  a second node exists to test against.
- **No behaviour attached to the role.** A `client-only` Core serves exactly
  what a `server` does; `server` and `server+aggregate` differ in name only
  until something merges. See `docs/ROADMAP.md` part 6 — this is the first thing
  Part M has to fix or retract.
- **No local node identity.** The Manager holds this node's role, not its id or
  address. Part M needs one; where it comes from is a decision that has not been
  made.
- **No `GET /api/v1/config` field.** The plan's step 4 calls it "if useful, not
  required for this part to be done". The accessors it would read are in place.
- **No live role change, ever.** Not an omission — see the package comment.

## Plan M — sync manager

**What it adds.** `core/internal/sync`, the replication half of running
NexusCore on more than one machine: which `module_records` rows leave a node,
and which of the rows arriving from a peer that node keeps. One migration, one
environment variable, a `sync.Manager` applied at startup, and the DDL that
makes PostgreSQL do the actual work.

The mechanism is **PostgreSQL logical replication with publication row filters**
(PostgreSQL 15 or newer), not row-by-row copying in Go. That is the whole
design and it is the reason the strongest guarantee here is strong: a row that
must not leave a node is not in the WAL stream any subscriber can ask for,
rather than being fetched and then discarded by code that could have a bug in
it. Nothing in Core moves a row, retries a connection, or resolves a conflict.

Plan L supplied the vocabulary this is written against — a validated role and a
peer list — and Plan L deliberately gave the role no behaviour. This part gives
it one: `server+aggregate` now receives rows for modules it does not run, which
`server` does not.

**Files — new (additive):**

- `deploy/migrations/0006_module_records_sync.sql` — `sync_scope` (TEXT with a
  CHECK on the three values, defaulting to `module-match`) and `updated_at` on
  `module_records`, a unique index on `(id, module_id, sync_scope)` set as the
  table's `REPLICA IDENTITY`, and the exact publication/subscription DDL Core
  issues, written out so it is reproducible and reviewable by hand.
- `core/internal/sync/scope.go` — the package doc, `Scope` and its three
  values, `Scopes`, `DefaultScope`, `Scope.Valid`, `Scope.String`, `ParseScope`.
- `core/internal/sync/ddl.go` — the publication names (`PubGlobal`, `PubAll`,
  `ModulePublication`), `SubscriptionName`, the `Publication` type and its
  `DDL`/`DropDDL`, `CreateSubscriptionDDL`, `DropSubscriptionDDL`, and the SQL
  quoting.
- `core/internal/sync/manager.go` — `Replicates` (the decision as one pure
  function), `Config`, `Manager`, `New`, `ValidatePeerAddr`, `RedactPeerAddr`,
  the read-only accessors, `Participates`, `Publications`, `Keeps`, `Wants`,
  `Missing`, the `Applier` interface, `Report`/`PeerReport`, and `Apply`.
- `core/internal/sync/scope_test.go`, `manager_test.go` — the closed scope set,
  the decision table, the cross-check that the SQL filters and `Replicates`
  agree, redaction, and `Apply` driven against a recording fake.
- `core/internal/store/pgstore/sync.go` — the `Applier` implementation:
  `LogicalReplicationReady`, `EnsurePublications`, `PeerPublications`,
  `SubscriptionPublications`, `CreateSubscription`, `DropSubscription`.
- `core/internal/store/pgstore/sync_test.go` — the single-database half against
  a real PostgreSQL, and the record columns round-tripping.
- `core/cmd/synccheck/main.go` — the end-to-end proof harness: four offline
  checks, then a two-node half that starts two real Cores against two real
  databases.

**Files — changed:**

- `core/internal/store/store.go` — `Record` gains `SyncScope string` and
  `UpdatedAt time.Time`.
- `core/internal/store/memstore/memstore.go` — assigns both on write, so a
  record read back from either backend carries the same values.
- `core/internal/store/pgstore/pgstore.go` — `SaveRecord` and `ListRecords`
  carry the two new columns.
- `core/internal/config/config.go` — `SyncEnabled bool`; the two sync
  conditions answerable from configuration alone (a client-only role, a
  malformed peer address) are refused in `Load`, before any database connection
  is opened.
- `core/cmd/nexuscore/main.go` — builds and applies the `sync.Manager` after the
  store and before the modules start; logs the publications and each peer;
  **redacts peer addresses in the membership log line**.
- `deploy/docker-compose.dev.yml` — `wal_level=logical`.
- `autotest.sh` — new step 15 (`synccheck`); defectcheck, the smoke test and the
  web dashboard shift to 16, 17 and 18.

**Deliberately untouched:** `eventbus`, `rules`, `scheduler`, `tasks`,
`proto/module.proto`, every module, and every existing HTTP route. No module
implements anything new, and the gRPC contract did not change — which is also
why a module cannot yet choose a scope.

**The scopes.**

| `sync_scope` | Means |
| --- | --- |
| `module-match` | Goes wherever its module runs: a node keeps it if that node has the row's `module_id` in its own `NEXUSCORE_MODULES`. The default. |
| `global` | Every participating node keeps it, whatever modules it runs. |
| `local-only` | Never leaves the node that wrote it, for any role, including `server+aggregate`. |

A closed set, closed twice: `sync.Scope` in Go and a `CHECK` constraint in the
schema. Unlike `cluster.ParseRole`, the empty string is not an error — it is
`module-match`, agreeing with the column's `DEFAULT`, because a row written
before the column existed genuinely has no scope.

**The decision.** For a row `(scope, module_id)` and a subscriber
`(role, modules)`:

| | `client-only` | `server` | `server+aggregate` |
| --- | --- | --- | --- |
| `module-match`, module enabled | no | **yes** | **yes** |
| `module-match`, module not enabled | no | no | **yes** |
| `global` | no | **yes** | **yes** |
| `local-only` | no | no | no |
| anything unrecognized | no | no | no |

`sync.Replicates` is that table as one function. The publication row filters are
the same rule in SQL, and `TestFiltersAgreeWithReplicates` checks the two agree.

**The publications.** Every participating node offers, and a `client-only` node
offers none:

| Name | Row filter |
| --- | --- |
| `nexuscore_sync_global` | `sync_scope = 'global'` |
| `nexuscore_sync_all` | `sync_scope IN ('module-match', 'global')` |
| `nexuscore_sync_module_<id>` | `sync_scope = 'module-match' AND module_id = '<id>'`, one per entry in `NEXUSCORE_MODULES` |

`nexuscore_sync_all` is written as an enumeration rather than as
`sync_scope <> 'local-only'` on purpose: under the negation a scope this build
does not know about is not local-only, matches, and gets shipped by an aggregate
node. Enumerating makes the unknown case fail closed.

**The subscriptions.** One per peer, named
`nexuscore_from_<12 hex of sha256(peer connection string)>` — derived from the
address rather than from a position in `NEXUSCORE_PEERS` (so reordering the list
renames nothing) and rather than from a node id (there is no handshake, so an
address is still the only identity a peer has). Created with
`copy_data = false`.

| Role | Subscribes to |
| --- | --- |
| `server` | `nexuscore_sync_global`, plus `nexuscore_sync_module_<m>` for each `m` this node runs **that the peer actually publishes** |
| `server+aggregate` | `nexuscore_sync_all` |
| `client-only` | nothing; it never publishes or subscribes |

"That the peer actually publishes" is required, not cautious. `CREATE
SUBSCRIPTION` naming a publication the publisher does not have succeeds with
only a `WARNING`, and then the apply worker dies on its first
`START_REPLICATION` with `publication ... does not exist` and retries forever —
so one module the peer happens not to run would stop that peer's entire stream.
The subscriber reads `pg_publication` on the peer first and names only the
intersection.

**The peer address changed meaning.** From this part, a `NEXUSCORE_PEERS` entry
is a **PostgreSQL connection string** for that peer's database —
`postgres://nexuscore@10.0.0.2:5432/nexuscore`, or libpq keyword form. Part L
left the shape unvalidated saying it was the transport question Part M would
answer; this is the answer. `host:port` is refused at boot, naming the variable.
Because a connection string can carry a password, the startup membership log
line now redacts it (`sync.RedactPeerAddr`).

**Core still dials no peer.** The replication connection is made by the local
PostgreSQL server to the peer's. The one connection Core opens is a single
catalog read at startup, on the same connection string, to find out which
publications exist. With `NEXUSCORE_SYNC_ENABLED` unset — the default — Core
opens nothing at all, which is what `clustercheck` has always asserted and still
does.

**The environment variable.**

```
NEXUSCORE_SYNC_ENABLED    optional, default false
```

Off by default for the scheduler's reason rather than the rule engine's: what
needs consent is not a capability — a replicated row causes nothing to happen —
but that switching it on issues DDL against the operator's database, and against
a schema that needs `0006_module_records_sync.sql` first.

With it on, each of these is a **boot failure naming what is wrong**:

| Condition | Message names |
| --- | --- |
| `NEXUSCORE_ROLE=client-only` | both variables, and which roles do participate |
| No `NEXUSCORE_DATABASE_URL` (memstore) | the active store, and the variable to set |
| A `host:port` peer address | `NEXUSCORE_PEERS`, the value, and both accepted forms |
| `wal_level != logical` | the current value, and that PostgreSQL must be restarted |
| `module_records` has no `sync_scope` | the migration file, and that every node needs it |

A peer that cannot be *reached* is not in that list: it is logged as an error
and the Core serves anyway, the same call `StartAll` makes about a module that
will not start.

**Forward-only, and why.** Subscriptions are created with `copy_data = false`,
so replication starts from the moment a subscription exists and never
back-fills. With no conflict resolution — the plan's own constraint — a copy
into a table already holding the same primary keys ends as a duplicate-key
error that stops the apply worker permanently. A subscription is replaced only
when its publication list actually changes, compared as a set, because
PostgreSQL returns the list in its own order and re-creating a correct
subscription on every restart would silently lose whatever happened in the gap.

**Why the replica identity is an index.** A publication row filter naming a
column PostgreSQL cannot see in an UPDATE or DELETE is refused *at write time*:

```
ERROR:  cannot update table "module_records"
DETAIL: Column used in the publication WHERE expression is not part of the
        replica identity.
```

The filters test `sync_scope` and `module_id`, neither of which is the primary
key, so without this every UPDATE on `module_records` would start failing the
moment a publication existed — on a node that may not even be the one syncing.
`REPLICA IDENTITY FULL` also fixes it, at the cost of full-row WAL on every
update and a sequential scan on apply; a unique index carrying the filter's
columns keeps the match on an index lookup.

**How to run it.**

```bash
# Both nodes: apply every migration, and run PostgreSQL with wal_level=logical.
for f in deploy/migrations/*.sql; do psql "$NEXUSCORE_DATABASE_URL" -f "$f"; done

# Node A — the always-on box other nodes read from.
export NEXUSCORE_ROLE=server
export NEXUSCORE_MODULES=discord,obsidian
export NEXUSCORE_DATABASE_URL='postgres://nexuscore@10.0.0.2:5432/nexuscore'
export NEXUSCORE_SYNC_ENABLED=true

# Node B — a second server that runs discord and telegram, reading from A.
export NEXUSCORE_ROLE=server
export NEXUSCORE_MODULES=discord,telegram
export NEXUSCORE_DATABASE_URL='postgres://nexuscore@10.0.0.3:5432/nexuscore'
export NEXUSCORE_PEERS='postgres://nexuscore@10.0.0.2:5432/nexuscore'
export NEXUSCORE_SYNC_ENABLED=true

# Node C — the aggregate: receives everything either node will part with.
export NEXUSCORE_ROLE=server+aggregate
export NEXUSCORE_PEERS='postgres://nexuscore@10.0.0.2:5432/nexuscore,postgres://nexuscore@10.0.0.3:5432/nexuscore'
export NEXUSCORE_SYNC_ENABLED=true
```

Node B then holds A's `discord` rows and A's `global` rows, and none of A's
`obsidian` rows. Node C holds everything from both except `local-only`.

**Verification.**

- `core/internal/sync` unit tests — the closed scope set and its refusals; the
  decision table including every role against every scope; the cross-check that
  the publication row filters and `Replicates` agree, stated as soundness
  always and equality where the two nodes run the same modules; that no
  publication can select a `local-only` row; that an aggregate node asks for
  more than a server; that `Wants` never names a publication the peer lacks;
  subscription-name stability; identifier quoting for a module id with a hyphen;
  peer-address validation; password redaction in both libpq forms; and `Apply`
  driven against a recording fake for ordering, idempotency, replacement,
  dropping, per-peer error isolation, and the client-only refusal.
- `core/internal/store/pgstore` integration tests (skipped without
  `NEXUSCORE_DATABASE_URL`) — the readiness check, publications created once
  and not re-created, a removed module's publication dropped, an absent
  subscription reading as absent, the peer catalog read against a real
  connection and against an unreachable one, and the record columns
  round-tripping including the schema's `CHECK`.
- `core/cmd/synccheck` (autotest step 15) — offline: the aggregate/server
  difference, no publication mentioning `local-only`, and three Cores that must
  refuse to boot. Two-node, with `NEXUSCORE_SYNC_TEST_DB_A` and
  `NEXUSCORE_SYNC_TEST_DB_B`: two real Core processes against two real
  databases, proving the shared module's row and a global row cross, the
  publisher-only module's row does not, neither `local-only` row does, a
  restart reports the subscription unchanged, a restart as `server+aggregate`
  starts receiving the module the node does not run, an unreachable peer is
  reported without leaking its password, and a Core with sync off creates
  nothing.
- `clustercheck` re-run unchanged and still passing — Core dials no peer.
- **Not verified:** two nodes on two machines rather than two clusters on one
  host; anything involving three or more nodes; a peer running a different
  PostgreSQL major version; and replication under sustained write load.

**What Plan M deliberately did not build.**

- **No multi-master and no conflict resolution.** Single primary per table,
  explicit row filters, forward-only. The plan's constraint, kept.
- **No module-facing scope.** `CoreService.SaveRecord` has no `sync_scope`
  field, so every module-written row is `module-match` and `local-only` is
  reachable only by writing SQL. Additive when it comes; see `ROADMAP.md`
  part 7.
- **No event replication.** Events have no `sync_scope` column, so there is
  nothing to filter them by. `pgstore.SaveEvent` has always been idempotent on
  event id in anticipation of it.
- **No task replication, ever.** A task is a statement about work in *this*
  node's process; a replicated `running` task from a node that is down is worse
  than no record.
- **No secret replication, ever** (`ARCHITECTURE.md` §7).
- **No replication health surface.** Nothing reads `pg_stat_subscription` after
  startup, so a subscription that stops streaming is visible only in the
  PostgreSQL log.
- **No node identity.** Not needed: subscription names are derived from the
  peer's connection string. It comes back the moment a row must record which
  node wrote it.
- **No back-fill.** Widening a node's scope applies from that moment on.

---

## Plan N — workflow engine

**What it adds.** `core/internal/workflows`, the piece that turns one triggering
event into an ordered, branching sequence of module requests where each step
decides from the previous step's outcome whether to proceed. One migration, one
package, one engine, an HTTP surface, and a proof harness.

It is the first component that *waits*. A rule fires and forgets; a schedule
fires and forgets; a workflow dispatches a request and holds a subscription open
until the answer arrives or its timeout expires. Everything unusual about this
part follows from that one difference.

It invents no way to talk to a module. A step names a module and an action, and
the engine publishes on `module.<module_id>.<action>_request` — the convention
every module already implements — and waits on the result topic the step names.
There is no gRPC client here, no module handle, and no import of
`core/internal/module`. That is the plan's first constraint, kept.

**Files — new (additive):**

- `deploy/migrations/0007_workflows.sql` — the `workflows` table (steps as
  `JSONB`) and the `workflow_runs` table (status as TEXT with a `CHECK` on the
  three values, `step`/`step_count`, nullable `error`), plus the partial index
  on in-flight runs that the startup sweep uses.
- `core/internal/workflows/workflow.go` — the package doc, `TopicPrefix`,
  `RequestTopic`, `ResultTopic`, `Condition` and its three values, `Step`,
  `Workflow`, `DefaultCorrelationField`, `CorrelateAny`, `DefaultStepTimeout`,
  `MaxStepTimeout`, `MaxSteps`, `Normalize` and `Validate`.
- `core/internal/workflows/run.go` — `RunStatus` and its three values, `Run`,
  `RunFilter`, `AbandonedReason`, `Validate` and `Normalize`.
- `core/internal/workflows/store.go` — `ErrNotFound`, and the persistence split
  in two: `Definitions` (the configuration) and `Runs` (the state), composed
  into `Store`.
- `core/internal/workflows/engine.go` — `SourceName`, `EventSaver`,
  `DefaultMaxConcurrentRuns`, `Config`, `Engine`, `New`, `Reload`, `Close`,
  `Workflows`, `Stats`, and the run executor.
- `core/internal/workflows/workflow_test.go`, `engine_test.go` — validation,
  the trigger matcher being the rule matcher, the condition table, and the
  engine driven against the real bus with a fake store.
- `core/internal/store/memstore/workflows.go` + `_test.go` — the in-memory
  backend, `DefaultMaxRuns`, and eviction that never drops an unfinished run.
- `core/internal/store/pgstore/workflows.go` + `_test.go` — the PostgreSQL
  backend, including the JSONB steps round trip and the abandon sweep.
- `core/internal/api/workflows.go` — `GET/POST/PUT/DELETE /api/v1/workflows`,
  `GET /api/v1/workflows/{id}`, and the read-only
  `GET /api/v1/workflows/runs`, `/runs/{id}` and `/stats`.
- `core/cmd/workflowcheck/main.go` — the end-to-end proof harness, which plays
  the module half on the real bus.

**Files — changed:**

- `core/internal/config/config.go` — `WorkflowsEnabled`,
  `WorkflowsReloadInterval`, `WorkflowsMaxConcurrentRuns`.
- `core/internal/store/memstore/memstore.go` — two slices and two sequences.
- `core/internal/api/server.go` — `Config.Workflows`/`WorkflowEngine`, the two
  `Server` fields, and eight routes.
- `core/cmd/nexuscore/main.go` — builds the engine after the rule engine and
  the scheduler, before the modules start; passes the store and the engine to
  `api.New`.
- `autotest.sh` — new step 16 (`workflowcheck`); defectcheck, the smoke test
  and the web dashboard shift to 17, 18 and 19.

**Deliberately untouched:** `eventbus`, `rules`, `scheduler`, `tasks`, `sync`,
`proto/module.proto`, and every module. No module implements anything new and
the gRPC contract did not change — which is also the source of this part's one
real compromise, below.

**The step, and why the result topic is optional.**

Only one module in this repo publishes a result: the AI module answers
`module.ai.completion_request` with `module.ai.completion_result`. Discord,
Telegram, Obsidian and Notepad++ publish nothing back — `ROADMAP.md` part 1 has
recorded this as an open gap since Plan H. A workflow engine that required a
result topic could use exactly one module, so `Step.ResultTopic` is optional:

| Step shape | Succeeds when | Costs |
| --- | --- | --- |
| With a `result_topic` | the correlated result arrives and does not report failure | needs a module that answers |
| Without one | the request reaches the bus | "succeeded" means *published*, not *done* |

The second kind is weaker and the weakness is stated rather than hidden: a
module that is stopped, or that failed the write, produces exactly the outcome a
module that succeeded does. When a module grows a result topic, the workflow
that uses it gains real confirmation by adding one field — no engine change.

**Correlation.** A step matches its result by the request event's id, read from
the `event_id` field of the result payload (`DefaultCorrelationField`) — the
convention `modules/ai/payload.go` implements. Without it, two runs waiting on
one module's result topic take whichever answer lands first, and a workflow can
branch on another workflow's outcome. `CorrelateAny` (`"-"`) opts out for a
module whose result carries no key; it is a sentinel rather than the default
because the unsafe choice should be something an operator typed.

**Conditions.** Branching is per step rather than a graph — the workflows this
exists for are a line with the occasional alternative, and a list cannot contain
a cycle, which is what makes `MaxSteps` × `MaxStepTimeout` a real bound on a run.

| `condition` | Runs when |
| --- | --- |
| `on_success` (the default) | the previous executed step succeeded |
| `on_failure` | it failed |
| `always` | either way |

A **skipped step is not an outcome**: `prevOK` passes through it unchanged, so a
step skipped because step 1 failed still leaves a failure for a later
`on_failure` to answer. And a run is `done` only if every step it executed
succeeded — an `on_failure` step that works means the compensation happened, not
that the workflow did what it was asked, so the run still reads `failed` with
the *first* error.

**The restart policy — plan N step 5's required decision.** A run interrupted by
a restart is **abandoned as failed, not resumed**. The engine cannot know
whether the step it was waiting on happened: a Discord message whose result
never arrived may or may not have been sent, no module here is idempotent, and
nothing carries a deduplication key. Failing the run states the one thing that
is true — nobody knows how far this got — and leaves acting on it to a person,
who can see the step index it stopped at. The reason is the exact constant
`workflows.AbandonedReason`, so "which runs died with the last process" is one
equality query rather than a `LIKE` over prose.

Two paths reach the same record:

- A clean `Close` cancels its own in-flight runs and writes them failed.
- A crash leaves rows marked `running`, and the next `New` sweeps them
  (`AbandonRunningRuns`) before the engine publishes anything.

The sweep closes every `running` row in *this* database, with no notion of which
process wrote them, because a node has no identity to filter on
(`ROADMAP.md` part 7). That is correct for one Core per database — runs, like
tasks, never replicate — and wrong for two Cores sharing one, which nothing here
supports.

**Not blocking anything.** `dispatch` runs on the engine's subscription
goroutine and does not execute steps: it starts each run on a new goroutine and
returns. `DefaultMaxConcurrentRuns` (16) bounds those, and a refused run is
dropped and counted, not queued — an orchestration that starts ten minutes after
its trigger is acting on a world that has moved on.

**The loop guard is one line.** The engine ignores events carrying its own
`Source` ("workflows"), so a workflow triggering on `module.*` cannot match the
requests it publishes itself. A rule needs a chain-depth counter because a
rule's output is *meant* to feed other rules; a workflow step's output is meant
for a module. Chaining still works through anything that is not this engine — a
module's result, a rule's output, a schedule firing.

**Configuration.**

| Variable | Default | Meaning |
| --- | --- | --- |
| `NEXUSCORE_WORKFLOWS_ENABLED` | `false` | the engine |
| `NEXUSCORE_WORKFLOWS_RELOAD_INTERVAL` | off | poll the store as well as on `Reload()` |
| `NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` | `16` | negative means unlimited |

Off by default, and it is the first component for which *both* earlier reasons
apply at once: it has the rule engine's capability (a step publishes onto a
module's inbound topic) and the scheduler's migration problem (enabling it
against a database without `0007_workflows.sql` fails at boot).

**Running it.**

```bash
# Apply the migration first — Core does not run migrations itself.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0007_workflows.sql

export NEXUSCORE_WORKFLOWS_ENABLED=true
./nexuscore
# level=INFO msg="workflows: engine started" workflows=0 abandoned_runs=0 …

# Create one over HTTP — no SQL needed, which is the point of the API.
curl -sS -X POST localhost:8080/api/v1/workflows \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "summarise a push, then file it",
    "trigger": "webhook.github",
    "trigger_field": "action",
    "trigger_equals": "opened",
    "steps": [
      {"name": "ask the model", "module_id": "ai", "action": "completion",
       "result_topic": "module.ai.completion_result",
       "result_field": "ok", "result_failure_value": "false",
       "timeout": 30000000000},
      {"name": "write the note", "module_id": "obsidian", "action": "write"},
      {"name": "tell me it broke", "module_id": "discord", "action": "send",
       "condition": "on_failure"}
    ]
  }'

# What happened.
curl -sS localhost:8080/api/v1/workflows/runs \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
curl -sS localhost:8080/api/v1/workflows/stats \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
```

`timeout` is a Go `time.Duration`, so JSON carries it as an integer count of
nanoseconds; omit it for the 30s default.

**Verification performed.**

- `core/internal/workflows` unit tests — validation including every rejection
  message, the trigger matcher being `rules.Rule.Match` rather than a second
  copy, the condition table, and the engine against the real bus: fire-and-
  forget, a confirmed step gating the next in both directions, an uncorrelated
  result being ignored, `CorrelateAny`, branching, a skip not counting as
  success, disabled workflows, the self-trigger guard, `Reload` picking up and
  dropping, an invalid stored row being skipped rather than fatal, the startup
  abandon, a run that could not be recorded not executing, the concurrency
  limit refusing rather than queuing, and `Close` being idempotent. Run under
  `-race`.
- `core/internal/store/memstore` unit tests — the CRUD, the steps slice not
  being shared with the caller, run filtering and ordering, the abandon sweep,
  and eviction never dropping an unfinished run.
- `core/internal/store/pgstore` integration test (needs
  `NEXUSCORE_DATABASE_URL`) — the JSONB steps round trip field by field
  including the duration, `Normalize` applied on write, the `CHECK` and the Go
  validator agreeing, `ErrNotFound` on every path, the abandon sweep being
  idempotent, and a deleted workflow leaving its runs behind.
- `core/cmd/workflowcheck` (autotest step 16) — ten checks on the real bus and
  the real store, with the harness playing the module half.
- `defectcheck` re-run unchanged and still passing.
- **Not verified:** a workflow against a real module process (every check plays
  the module half in-process); more than a few hundred concurrent runs; and
  anything about behaviour across two nodes, since runs do not replicate.

**What Plan N deliberately did not build.**

- **No payload templating.** Every step publishes the *triggering* event's
  payload, unchanged — the rule engine's bargain applied to a sequence. A step
  that could build its own payload needs an expression language, and the moment
  that exists every workflow is a program.
- **No result-topic additions to the four silent modules.** That is Parts D, E,
  G and H's work, and `ROADMAP.md` part 1 already specifies how it must be done
  (both folder modules in one change, with Plan F's correlation rule verbatim).
- **No graph.** An ordered list with per-step conditions, which cannot cycle.
- **No per-step result log.** A run records which step it reached, not what each
  step returned; the result event itself is already in the event store.
- **No use of `rules.ActionNotify`.** `ROADMAP.md` part 3 said Part N should
  use it or delete it. It did neither, and that is now the open item.
- **No spend limit of its own.** The rule engine's rate limit and ceiling are
  counters inside `rules.Engine`; a workflow step bypasses them entirely.
