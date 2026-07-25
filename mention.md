# mention.md — project reference (data from merged plans)

Factual record of what each merged plan added to `nexuscore-core-v2` and how to
build, run, test, regenerate, and develop it. This is reference data, not
advice: for forward-looking guidance and cautions aimed at the *next* plan, see
the `PLAN_*_MERGE.md` files.

Merged so far: Plan A (core admin essentials), Plan B (gRPC module contract +
proxy), Plan C (web admin dashboard).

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
`smoke-test.sh` — all covered by `./autotest.sh` (steps 4 and 6) on a Go machine.
