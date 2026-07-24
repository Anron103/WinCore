# Merging Plan B (gRPC module contract + proxy) into Core

This records how Plan B was merged into `nexuscore-core-v2` (which already has
Plan A merged), what needed care, how it was verified, and what later plans can
do to make the next merge cheaper.

## What Plan B adds

The wire contract between Core and any out-of-process module, the generated Go
stubs, and the `grpcmodule.Proxy` that lets a remote module register with
`module.Manager` exactly like the in-process `echomodule` — proven end to end by
a throwaway `ping` module.

## File disposition

**New (additive — dropped in, nothing else references them yet):**

- `proto/module.proto`, `proto/go.mod`, `proto/README.md` — the contract, its
  own module (`nexuscore/proto`) so a module imports the stubs without importing
  `core/internal/*`.
- `proto/gen/go/modulev1/module.pb.go`, `module_grpc.pb.go` — committed
  generated stubs. Fixed path; nothing downstream generates its own copy.
- `core/internal/module/grpcmodule/proxy.go`, `coreservice.go`,
  `coreservice_test.go` — the proxy + Core-side `CoreService` server + tests.
- `modules/ping/` (`go.mod`, `main.go`) — throwaway proof module.
- `core/cmd/pingcheck/main.go` — end-to-end verification harness.
- `deploy/migrations/0002_module_records.sql` — the `module_records` table.

**Changed:**

- `core/internal/store/store.go` — added the `Record` type and `SaveRecord` /
  `ListRecords` to the `Store` interface. This is the one interface change, and
  it fans out to every implementer (below).
- `core/internal/store/memstore/memstore.go` — implements the two new methods
  in memory (same sort-by-`CreatedAt`, mutex style as the event methods).
- `core/internal/store/pgstore/pgstore.go` — implements them against
  `module_records` (this is a **separate Go module** — see below).
- `core/go.mod` — adds `google.golang.org/grpc` + `nexuscore/proto` (with a
  relative `replace`), plus grpc's indirect deps.
- `go.work` — adds `./proto` and `./modules/ping` to `use`.

**Deliberately untouched:** `module.go` / `Manager` (the proxy satisfies
`module.Module` with no interface change — there's a compile-time
`var _ module.Module = (*Proxy)(nil)` assert), `eventbus`, the whole `secrets`
package (Plan A already gave it everything Plan B needs), `api/*`, `config`, and
`main.go`.

## The three integration points that needed care

### 1. The `Store` interface change fans out to three places, not one

`store.Store` is implemented by **two** backends, and `pgstore` is its own
module in the workspace with a compile-time `var _ store.Store = (*Store)(nil)`
assertion — so extending the interface breaks the build until *both* memstore
and pgstore implement the new methods. pgstore also needs a table, so this
change is really four edits: the interface, memstore, pgstore, and migration
`0002_module_records.sql`. `pgstore.Open` does not run migrations (by design),
so the new migration must be applied the same way as `0001` (docker compose
mounts the whole directory; by hand it's a second `psql -f`).

This is the reason to think twice before widening a core interface mid-project:
every backend and every mock has to move with it. (There are no mocks here — a
grep confirmed only memstore and pgstore implement `SaveEvent` — which is what
made this safe to do.)

### 2. Module graph: one new third-party dep, and `go.work.sum`

Core gains `google.golang.org/grpc` (and its transitive deps) and the in-repo
`nexuscore/proto`. On a networked machine, finish the wiring with:

```bash
go work sync                 # updates go.work.sum for the new modules
(cd core && go mod tidy)     # pins grpc's indirect deps precisely
(cd modules/ping && go mod tidy)
(cd proto && go mod tidy)
```

The indirect versions written into `core/go.mod` are reasonable defaults; `go
mod tidy` will settle them exactly. `nexuscore/proto` is resolved both by the
root `go.work` and by a relative `replace` in `core/go.mod` and
`modules/ping/go.mod`, so each module still builds standalone.

### 3. Stubs are committed; document how to regenerate

`proto/gen/go/` is committed so a fresh checkout builds without a `protoc`
toolchain. `proto/README.md` has the exact `protoc` + `protoc-gen-go` +
`protoc-gen-go-grpc` command and pinned tool versions. Keep proto changes
**additive only** now that this contract exists.

## Verification performed

Built offline (Go 1.22.2) across the whole workspace:

- `gofmt -l` clean on every new/changed file.
- `go build ./...` for `core`, `pgstore`, `proto`, `modules/ping`.
- Cross-compiled `GOOS=windows` **and** `GOOS=linux` for the Core binary and
  ping.
- `go vet` clean.
- `go test` — `grpcmodule` unit tests pass (topic-namespace, `module_id`, and
  secret-scope enforcement); base Core packages unchanged.
- End-to-end: `pingcheck` registered ping through `grpcmodule.New` via
  `Manager`, ping called back into `CoreService.PublishEvent`, and the event
  landed on the real event bus **and** in the store (source assigned by Core to
  `ping`, Core-assigned id, module status `running`):

  ```
  PASS: ping event reached both the event bus and the store
  ```

To reproduce on a networked machine: `go work sync`, then `go build ./...`,
`go vet ./...`, `go test ./...`, then
`go build -o bin/ping ./modules/ping && go run ./core/cmd/pingcheck -ping bin/ping`.
Run both migrations against Postgres before using pgstore.

## What later plans can do to ease this

- **Give `main.go` a module-registration seam now.** Today it hard-codes
  `modules.Register(echomodule.New())`. If it instead built a `[]module.Module`
  from config (name → constructor, including `grpcmodule.New(...)` for
  out-of-process modules), Parts D–H would add Discord/Telegram/AI/etc. by
  config, never by editing `main.go` wiring. Plan B intentionally didn't touch
  `main.go`; the first module part (D) is the natural place to add this seam and
  wire the first real `grpcmodule`.
- **Standardize the module template.** `modules/ping` is the pattern every real
  module follows: own `go.mod`, `replace nexuscore/proto => ../../proto`, an
  entry in `go.work`, imports only `nexuscore/proto`. Copy it; don't reinvent.
- **Land `module_records`' full shape with the Sync Manager.** §7 also wants
  `sync_scope` and `updated_at`; they're omitted here (nothing reads them yet).
  Adding them later is an additive migration + additive struct fields, so the
  `Store` interface shouldn't need to change again — keep it that way.
- **Carry Plan A's CORS note into Part C (important).** `withCORS` was left
  untouched per Plan A's constraint, but the admin routes (`Authorization`
  header, `PUT`/`DELETE`) each trigger a preflight the current allowlist would
  block. Part C must extend `withCORS` to allow the `Authorization` header and
  `PUT`/`DELETE` methods before the browser client can call any admin route.
- **Keyring `List` caveat (from Plan A) still applies.** The secrets side-index
  only sees keys written through the API; credentials placed in the OS keyring
  out of band won't appear in `List`. Fine for the admin UI; worth a line in
  Part C's docs so it isn't mistaken for a bug.
- **Promote `pingcheck` into a build-tagged `go test` integration test.** It's a
  `cmd` today (spawns a built ping binary). As a tagged test it would run the
  cross-process gRPC loop in CI, catching contract regressions automatically.
- **Keep the proto additive-only rule visible** (it's in `proto/module.proto`
  and `proto/README.md`) so Parts D–H add fields/RPCs without renumbering.
