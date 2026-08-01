# NexusCore design audit — duplication and design principles

> **Superseded.** Its findings now live in `docs/KNOWN_BUGS.md`, with current counts and reproductions. Kept for history; not maintained — this file is explicitly scoped "as of the Plan D merge".

Report only. **No code was changed for anything in this document**; two
defects found while testing were fixed separately and are listed at the end
for the record, not as part of the audit's recommendations.

Scope: the whole Go workspace (`core`, `proto`, `modules/ping`,
`modules/discord`) and the `web` dashboard, as of the Plan D merge.

Findings are graded:

- **Defect** — behaves incorrectly today; someone will hit it.
- **Risk** — correct today, but the design makes a future mistake likely.
- **Duplication** — the same idea expressed in more than one place.
- **Note** — worth knowing; not necessarily worth acting on.

Every entry says how it was found. Where a claim came from running the system
rather than from reading it, the observed output is quoted.

---

## A. Defects

### A-1 (Defect) `POST /modules/{name}/start` starts a module that immediately dies

`core/internal/api/admin.go` passes the **HTTP request context** into the
module lifecycle:

```go
if err := s.modules.Start(r.Context(), name); err != nil {
```

`Manager.Start` hands that ctx straight to `Module.Start(ctx, deps)`. A module
that derives its long-running work from that ctx — which is the obvious
reading of the interface, and exactly what `echomodule` does
(`runCtx, cancel := context.WithCancel(ctx)`) — is cancelled the moment the
HTTP response is written.

Observed on a live Core: stop `echo`, confirm it no longer echoes, restart it
through the API, and it reports running but does nothing.

```
-- clean stop, then clean restart via the admin API --
while stopped: 0 echo events (expect 0)
status: [{"name":"echo","status":"running"}]
after restart: 0 echo events (expect 1)
```

The status is a lie: `Manager` records `running` because `Start` returned nil,
and it did.

**Why Discord is not affected.** `modules/discord` deliberately builds its own
`context.WithCancel(context.Background())` for the subscription rather than
deriving from the `Start` ctx, and `grpcmodule.Proxy` uses the ctx only to
bound its `callStart` call. That is not luck, but it is also not enforced —
the next module written the obvious way will have this bug.

**Root cause.** `module.Module.Start(ctx, deps)`'s doc comment does not say
what the ctx's lifetime is, and the two call sites disagree: `main.go` passes
the process-lifetime signal context, the API passes a per-request one.

**Suggested fix.** Decide the contract and write it into the interface. The
cheaper of the two options is to say "ctx bounds startup only; a module that
needs a lifetime context must make its own", document it, and have the API
keep passing the request ctx. The more robust option is to give `Manager` a
lifetime context at construction, pass *that* to `Module.Start`, and use the
caller's ctx only as a startup deadline.

### A-2 (Defect) Starting an already-running module orphans its goroutines

`Manager.Stop` guards on status:

```go
if status != StatusRunning {
    return nil   // no-op success
}
```

`Manager.Start` has no matching guard. `POST …/start` on a running module
calls `Module.Start` again. `echomodule.Start` then overwrites `m.cancel` and
`m.done` with no mutex, so the first goroutine — still subscribed to `"*"` —
can never be cancelled and runs for the life of the process.

Observed: after starting `echo` a second time and then stopping it, the API
reports `stopped` while the module is still consuming events and writing to
the store.

```
after 'stop', module reports: [{"name":"echo","status":"stopped"}]
one webhook produced 1 echo events (expected 0 once stopped)
```

There is also an unsynchronised write to `m.cancel`/`m.done` — a data race
that `go test -race` does not catch because nothing exercises concurrent
starts.

**Suggested fix.** Mirror `Stop`'s guard in `Manager.Start`: a module already
`running` is a no-op success (or a `409`). Independently, `echomodule` should
take a mutex and refuse a second `Start`, the way `modules/discord` already
does (`if s.session != nil { return errors.New("discord: already started") }`)
— that is the pattern to copy.

### A-3 (Defect, cosmetic) An oversized body is reported as invalid JSON

`admin.go` wraps the body in `http.MaxBytesReader`, so a 10 MB secret value
comes back as:

```
400 {"error":"invalid JSON body: expected {\"value\":\"...\"}"}
```

The body was valid JSON; it was too large. The cap works — this is only a
misleading message. `MaxBytesReader` returns a `*http.MaxBytesError`, so
`errors.As` can tell the two apart and say "request body too large".

---

## B. Risks

### B-1 (Risk) Nothing supervises a module after a successful start

`Manager` starts a module, records `running`, and never looks at it again.
There is no health poll, no restart, no liveness check — even though
`ModuleService.HealthCheck` exists and `modules/discord` implements it
faithfully against the live Gateway connection. Nothing calls it.

The practical consequence: kill the spawned `discord` process and Core still
reports it `running` forever. A Discord module whose Gateway drops reports
unhealthy to nobody.

This is the single largest gap between what the system is designed to do and
what it does. It is also the natural next plan rather than a patch: a poll
loop in `Manager`, a fifth status (`unhealthy`), and the dashboard's module
rail showing it.

### B-2 (Risk) The Discord module never re-subscribes after a stream break

`watchSendRequests` exits when `stream.Recv()` errors — including when Core
restarts or the connection drops — and nothing restarts it. The Gateway stays
open, so `HealthCheck` keeps reporting healthy while the outbound half is
silently dead. Inbound keeps working, which makes it harder to notice.

This is within the letter of the plan the module was built to (`HealthCheck`
was specified to reflect the Gateway, and the module was told not to retry
indefinitely inside `Start`), but it is a real robustness gap. A bounded
reconnect loop in the subscription goroutine — separate from `Start` — would
close it without touching the constraint.

### B-3 (Risk) Startup is serial and precedes the HTTP listener

`StartAll` starts modules one at a time and `main.go` only binds the HTTP port
afterwards. Each unreachable out-of-process module costs its full
`moduleDialTimeout` (15s) before Core answers `/healthz`. Two of them is 30
seconds of apparent hang.

Starting modules concurrently, or binding the listener first, would fix it.
Either is a behaviour change worth its own decision.

### B-4 (Risk) `store.Store` now carries two unrelated responsibilities

`Store` covers both events and module records. A backend that only needs one
must still implement both, and `pgstore` — a separate module with a
compile-time `var _ store.Store` assertion — breaks the build until it does.
Plan B's notes already flagged the cost of widening it; this is the interface
segregation principle stated concretely.

`EventStore` and `RecordStore` as separate interfaces, with `Store` as their
composition, would let callers depend only on what they use and would make the
next widening a new interface rather than a four-place lockstep edit.

### B-5 (Risk) The module id is a bare string with no validation anywhere

`ModuleSpec.Name`, `Config.Name`, `moduleID` constants in each module, secret
key prefixes and topic prefixes are all plain strings, related only by
convention. A typo between `NEXUSCORE_MODULES=discord` and the module's own
`moduleID = "discord"` produces a module whose secrets and topics are scoped
to a namespace it cannot use, and the failure surfaces as a confusing
permission error from Core rather than as "these two do not match".

Nothing checks that a module id is non-empty, has no dots, or matches the
identity the proxy assigned it. Cheap fix: validate in `config.loadModules`
and have `grpcmodule` assert the module's self-declared id at handshake.

---

## C. Duplication

### C-1 `freeAddr` exists four times

| Location | Form |
| --- | --- |
| `core/cmd/pingcheck/main.go` | `freeAddr() (string, error)` |
| `core/cmd/discordcheck/main.go` | `freeAddr() (string, error)` |
| `core/cmd/nexuscore/main.go` | `freeLoopbackAddr() (string, error)` |
| `core/internal/module/grpcmodule/proxy_test.go` | `freeAddr(t *testing.T) string` |

Character-for-character the same logic, including the same TOCTOU caveat in
the same words in three of the four comments. One exported helper — the
natural home is `grpcmodule`, since every caller is already using it — would
remove three copies.

### C-2 The two verification harnesses are the same program twice

`pingcheck` and `discordcheck` both: build `module.Deps` from a real bus, a
`memstore`, and a secrets backend; construct a `Manager`; pick a free address;
register one `grpcmodule.Proxy` with a spawn command; `StartAll`; assert; and
`StopAll`. Only the assertions differ.

`discordcheck` was written by copying that shape, which is exactly the
duplication that grows a third copy in Part E. Plan B's notes already proposed
promoting `pingcheck` into a build-tagged `go test`; doing both together, over
one shared "stand up Core and register one out-of-process module" helper, is
less work than doing either alone and removes the duplication as a side
effect.

### C-3 The wire contract is restated in `discordcheck`

`core/cmd/discordcheck/main.go` re-declares constants the module owns:

```go
moduleID       = "discord"
secretBotToken = moduleID + ".bot_token"
topicSend      = "module." + moduleID + ".send_request"
```

They are duplicated from `modules/discord`, which is a separate Go module and
therefore cannot be imported. So the duplication is *forced* by the module
boundary — but that means the harness silently stops testing the real contract
the moment the module changes a topic name, which is the one thing it exists
to check. Worth a comment at both ends pointing at each other, or a small
shared constants package under `proto/` (which both may import).

### C-4 The spawn environment variable names are declared three times

`grpcmodule` exports `EnvCoreAddr` / `EnvModuleAddr`; `modules/ping` and
`modules/discord` each re-declare the same two literals because they may not
import `core/internal/*`. Also forced by the boundary and correctly commented
in all three places, but it is precisely the kind of contract that belongs in
`proto/` — the one package both sides are allowed to share.

### C-5 The two module `main.go` files are the same file

`modules/ping/main.go` and `modules/discord/main.go` differ only in the log
prefix and the server type: read two env vars, fail if unset, listen, register,
serve. Every future module will paste it again. A tiny `proto/modulehost`
helper (`modulehost.Serve(moduleID, server)`) would make a new module's `main`
three lines, and would be the natural home for C-4's constants.

### C-6 Two event-ID generators with different formats

`api.newEventID()` produces a bare hex string (`cebd54402ae1f910…`);
`grpcmodule.newID("evt")` produces a prefixed one (`evt-691118051ff3…`). Both
are Core-assigned ids for the same `eventbus.Event.ID` field, so the format of
an id now depends on which door the event came in. Anything that ever pattern
matches on an id — a log filter, a support script — will be surprised. Pick
one.

### C-7 (Note) The web app is not duplicative

Checked and clean: one `src/api/client.js` holds every endpoint shape and the
single `Authorization` header helper; `src/lib/format.js` holds the formatters
(`formatEventPayload`, `formatTimestamp`, `shortId`) and the components import
them rather than re-implementing. No repeated fetch logic, no copy-pasted
status maps. Nothing to do.

---

## D. Design principles

### D-1 What the design gets right

Worth stating, because these are the parts to protect in later plans:

- **Dependency inversion, deliberately.** `module.Deps` hands infrastructure
  to modules rather than letting them reach for globals, and the comment says
  to extend the struct rather than the `Module` interface. That is the right
  instinct and it has held across four plans.
- **The `Module` interface is minimal** — `Name`, `Start`, `Stop`. Three
  methods, which is why `grpcmodule.Proxy` could make an out-of-process module
  indistinguishable from an in-process one with no interface change at all.
  `var _ module.Module = (*Proxy)(nil)` is the whole proof.
- **Interface segregation where it counts.** `modules/discord`'s `sender`
  interface narrows `*discordgo.Session` to the single method the retry path
  needs, which is why 429 handling is unit-testable with no network. This is
  the pattern the rest of the codebase should follow.
- **Trust is anchored, not asserted.** `coreService` binds one module identity
  per instance and validates every `module_id`, topic prefix and secret key
  against it rather than trusting the caller. A module cannot impersonate
  another module even if it tries.
- **Constant-time comparison in both auth paths**, with the reasoning written
  down at both sites.

### D-2 `modules/discord`'s `server` does four jobs

The `server` struct is simultaneously the gRPC service implementation, the
lifecycle state machine, the Discord session owner, and the Core client
holder. It works, and at ~330 lines it is still readable, but it is the
largest single-responsibility stretch in the codebase, and the Telegram
module will copy its shape.

Splitting the lifecycle state (session, cancel, `runState`, `gatewayOpen`)
into its own type, leaving the gRPC methods as a thin adapter over it, would
also make the lifecycle testable without a gRPC server.

### D-3 Status is derived from the wrong thing

`Manager` sets `running` when `Start` returns nil, and reports that forever.
A-1, A-2 and B-1 are three symptoms of the same root cause: **status is a
record of a past call, not an observation of the present.** `HealthCheck`
exists precisely to make it an observation, and is unused.

If one thing from this audit is worth a plan of its own, it is this.

### D-4 (Note) `package main` for modules is the right call

Each module being `package main` in its own Go module means nothing can import
it, which forces C-3, C-4 and C-5. That is a deliberate and correct trade: it
is what guarantees a module cannot reach into Core. The fix for the
duplication is a *shared* package both sides may import (under `proto/`), not
making modules importable.

---

## E. Test coverage gaps

Packages with **no test file at all**:

`core/internal/eventbus`, `core/internal/module` (the `Manager` itself),
`core/internal/secrets`, `core/internal/auth`, `core/internal/module/echomodule`.

That list is worth reading twice: the event bus (with its silent-drop
semantics), the module lifecycle state machine, the credential store, and the
authentication middleware are the four most consequential packages in the
Core, and none is directly tested. `auth` and `Manager` are exercised
indirectly — by `smoke-test.sh` and by `grpcmodule`'s tests respectively — but
`eventbus`'s drop-on-full behaviour, `secrets`' encryption round-trip, and
`echomodule`'s lifecycle are not covered anywhere.

Both defects in section A live in exactly these packages. That is not a
coincidence.

---

## F. Fixed during this review (not part of the audit)

Two defects were found by failure-injection testing and fixed, because both
broke the stated rule that a module failure must not take Core down:

1. **`grpcmodule.Proxy.Start` panicked and killed Core** when a module binary
   could not be spawned. The serve goroutine read `p.srv` rather than a local,
   and `Start`'s unwind set it to nil first, so it called `Serve` on a nil
   `*grpc.Server` — on a goroutine where no `recover` could contain it.
   Reproduced live with `NEXUSCORE_MODULE_DISCORD_COMMAND=/no/such/binary`.
   Fixed by capturing the server in a local. Regression test:
   `grpcmodule.TestStartWithUnspawnableCommandDoesNotPanic` — it loops the
   scenario 30 times because a single attempt reproduces the race only about
   one run in ten; verified to fail with the bug reintroduced at
   `GOMAXPROCS` 1, 2 and 4, and to pass with the fix.

2. **`main.go` treated `StartAll`'s error as fatal**, so one module failing to
   start exited Core — undoing the isolation `StartAll` documents in its own
   comment, and contradicting Plan D's constraint. Now logged with the failed
   module names; Core serves without it and the module is recoverable through
   `POST /api/v1/modules/{name}/start`. Regression tests:
   `grpcmodule.TestManagerIsolatesOneFailingModule` and
   `nexuscore.TestFailedModules`.
