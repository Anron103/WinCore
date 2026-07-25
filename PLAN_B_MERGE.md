# Plan B — guidance for the next plan

Forward-looking notes from merging Plan B (gRPC module contract + proxy). The
factual record — what it added, file disposition, wiring commands, how to
regenerate stubs, verification performed — lives in `mention.md`. This file is
only the things worth acting on in a later plan.

- **Give `main.go` a module-registration seam.** It still hard-codes
  `modules.Register(echomodule.New())`. If it instead built a `[]module.Module`
  from config (name → constructor, including `grpcmodule.New(...)` for
  out-of-process modules), Parts D–H would add Discord/Telegram/AI/etc. by
  config, never by editing `main.go` wiring. Plan B intentionally didn't touch
  `main.go`; the first module part (D) is the natural place to add this seam and
  wire the first real `grpcmodule`.

- **Copy `modules/ping`; don't reinvent the module template.** It's the pattern
  every real module follows (own `go.mod`, `replace nexuscore/proto =>
  ../../proto`, an entry in `go.work`, imports only `nexuscore/proto`).

- **Keep `proto` changes additive-only.** The contract exists and is committed;
  add fields/RPCs without renumbering or removing. The rule is stated in
  `proto/module.proto` and `proto/README.md` — keep it visible.

- **Land `module_records`' full shape with the Sync Manager.** §7 also wants
  `sync_scope` and `updated_at`, omitted for now (nothing reads them). Adding
  them later is an additive migration + additive struct fields, so the `Store`
  interface shouldn't need to change again — keep it that way.

- **Promote `pingcheck` into a build-tagged `go test` integration test.** It's a
  `cmd` today (spawns a built ping binary). As a tagged test it would run the
  cross-process gRPC loop in CI and catch contract regressions automatically.

- **Think twice before widening a core interface mid-project.** The Plan B
  `Store` change had to move in lockstep across four places (the interface, both
  backends, and a migration) because `pgstore` is a separate module with a
  compile-time `var _ store.Store` assertion. It was safe only because a grep
  confirmed no other implementers/mocks. Prefer additive migrations + struct
  fields over interface changes when you can.
