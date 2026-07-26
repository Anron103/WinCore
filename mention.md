# mention.md — project reference (data from merged plans)

Factual record of what each merged plan added to `nexuscore-core-v2` and how to
build, run, test, regenerate, and develop it. This is reference data, not
advice. The other documents, so you land in the right one:

| Document | Holds |
| --- | --- |
| `mention.md` (this file) | what each merged plan added, and how to build/run/test it |
| `PLAN_BD_MERGE.md` | what the *next* plan should act on in the module/gRPC lineage (Plans B + D) |
| `PLAN_C_MERGE.md` | the same, for the web dashboard (Plan C) |
| `AUDIT.md` | known defects, duplication and design findings, with reproductions |
| `TESTING.md` | how to test everything — the automated suite and the manual guide |

Merged so far: Plan A (core admin essentials), Plan B (gRPC module contract +
proxy), Plan C (web admin dashboard), Plan D (Discord module).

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
