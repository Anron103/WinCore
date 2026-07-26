# Plans B + D — guidance for the next plan

Forward-looking notes from the module lineage: Plan B (the gRPC module contract
and proxy) and Plan D (the Discord module, the first real consumer of it).
They are one file because D depended on B and resolved or superseded most of
B's open items — keeping them apart meant reading two files to learn one
thing.

The factual record for both — what they added, file disposition, wiring
commands, payload shapes, how to regenerate stubs, verification performed —
lives in `mention.md`. Design and duplication findings live in `AUDIT.md`.
This file is only the things worth acting on in a later plan.

Plan C (the web dashboard) is independent of this lineage; its notes stay in
`PLAN_C_MERGE.md`.

## Resolved by Plan D — do not re-litigate

- **The `main.go` module-registration seam exists.** Plan B asked for it; Plan
  D built it. `NEXUSCORE_MODULES` plus `NEXUSCORE_MODULE_<NAME>_COMMAND` /
  `_ADDR` is how a module is registered. Parts E–H should need no edit to
  `core/cmd/nexuscore` at all — the only remaining reason to touch it is
  adding an *in-process* module to `inProcessModules`, which no remaining part
  should need.
- **The proto contract survived its first real consumer unchanged.** Plan D
  needed no field, no RPC, no renumbering. Keep it additive-only; the rule is
  stated in `proto/module.proto` and `proto/README.md`.
- **`go work sync` + per-module `go mod tidy` have now been run** on a
  networked machine, so the indirect versions and `go.sum` files are settled.
  That instruction from Plan B's notes is discharged.

## Act on these

- **Copy `modules/discord`, not `modules/ping`, for the next module.** Ping
  proves the contract; Discord is the first module that holds a credential,
  runs a long-lived connection, consumes a topic and shuts down cleanly.
  Telegram (Part E) is nearly the same shape: a bot token from `GetSecret`, an
  inbound `message_received` topic, an outbound `send_request` topic. Keep the
  payload field names parallel across modules so a consumer can treat "a chat
  message arrived" uniformly.

- **Reconcile the send-request shape once Telegram exists.** Discord defined
  `{channel_id, content, reply_to_message_id}` on its own, per its part's
  instructions. Once Telegram defines its near-identical shape, the two are
  worth unifying — either a documented convention or a shared message in
  `proto/`. Doing it once both exist is cheaper than guessing now.

- **Make module status an observation, not a memory. This is the big one.**
  `Manager` records `running` when `Start` returns nil and never looks again.
  `ModuleService.HealthCheck` exists, `modules/discord` implements it against
  the live Gateway, and *nothing calls it*. A poll loop in `Manager`, a fifth
  status for "running but unhealthy", and the dashboard's module rail showing
  it would close the largest gap between what this system is designed to do
  and what it does. `AUDIT.md` D-3 explains why three separate defects share
  this root cause.

- **Decide what the ctx passed to `Module.Start` means, and write it down.**
  `main.go` passes a process-lifetime context; the admin API passes the HTTP
  request's. A module deriving long-running work from it — the obvious reading,
  and what `echomodule` does — dies when the response is written. `AUDIT.md`
  A-1 has the reproduction. Whichever contract you pick, put it in the
  interface's doc comment, because the next module author will read that and
  nothing else.

- **Nothing restarts a module whose Start failed, and nothing notices one that
  dies later.** `StartAll` isolates the failure and Core keeps serving (as of
  the Plan D review — see `AUDIT.md` F-2), but recovery is a manual
  `POST /api/v1/modules/{name}/start`. A supervised-restart policy deserves a
  plan of its own; do not bolt retry loops into individual modules, which is
  what Plan D was explicitly told not to do.

- **Fold `pingcheck` and `discordcheck` into build-tagged `go test`
  integration tests, together.** Plan B proposed it for `pingcheck` alone;
  there are now two harnesses that are the same program twice (`AUDIT.md`
  C-2). One shared "stand up real Core infrastructure and register one
  out-of-process module" helper serves both, removes the duplication, and gets
  the cross-process gRPC loop running in CI where it catches contract
  regressions automatically.

- **Give the module boundary a shared package.** `modules/ping` and
  `modules/discord` each re-declare the spawn env-var names, and their
  `main.go` files are the same file twice — forced, because a module may not
  import `core/internal/*`. A small helper under `proto/` (the one place both
  sides may import) would make a new module's `main` three lines and give the
  env-var constants one home. `AUDIT.md` C-4 and C-5.

- **Split `store.Store` before widening it again.** It now carries events and
  module records, so a backend needing one must implement both, and `pgstore`'s
  compile-time assertion breaks the build until it does. `EventStore` +
  `RecordStore` composed into `Store` would make the next addition a new
  interface rather than a four-place lockstep edit. Prefer additive migrations
  and struct fields over interface changes regardless. `AUDIT.md` B-4.

- **Land `module_records`' full shape with the Sync Manager.** §7 also wants
  `sync_scope` and `updated_at`, omitted so far because nothing reads them.
  Adding them later is an additive migration plus additive struct fields, so
  the `Store` interface should not need to change again — keep it that way.

- **Four consequential packages have no tests at all:** `eventbus`,
  `module` (the `Manager`), `secrets` and `auth`. Both defects `AUDIT.md`
  section A reports live in exactly those packages. Whatever the next plan is,
  it is worth carrying a test for the part of that list it touches.
