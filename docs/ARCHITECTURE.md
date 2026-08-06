# ARCHITECTURE — the reasoning the code depends on

> **Recovered, not original.** Nine Go files, one migration and one proto file
> cited `docs/NexusCore_Consolidated_Architecture.md` and
> `docs/architecture-review.md`. Neither has ever been in this repository. The
> reasoning they carried is load-bearing — it is *why* the bus drops rather
> than blocks and *why* the signature comparison is constant-time — so this
> file reconstructs it from the code's own comments, the tests, and the
> observable behaviour, and the citations now point here.
>
> Every section says which it is:
> **[recovered]** — restated from a comment or test that spells out the reason.
> **[inferred]** — the reason is not written down anywhere; this is the best
> reconstruction from the code, and a later author who finds the originals
> should correct it.
>
> The section numbers (§4, §7, §10, §11) are kept because the code cites them
> by number. They are the numbers the citations use, not a claim about the
> original document's structure.

> **Where everything lives:** [README.md](README.md) has the index of all ten
> documents. It is the only copy — a nav table repeated in every file drifts,
> and these five had already stopped listing `FIXING.md`, `FIXED_BUGS.md` and
> `MANUAL_TESTS.md`.

---

## §4 — The event bus, and why Publish never blocks

**[recovered]** — `core/internal/eventbus/eventbus.go` states this at length.

Every module and the HTTP API publish to and subscribe from one in-process
`*Bus`. A subscriber gets a buffered channel; a publisher hands the event to
every matching channel and returns.

**When a subscriber's buffer is full, the event is dropped for that subscriber
and nobody else.** Publish does not wait, and does not return an error.

The reason is the one the whole system is built around: a slow subscriber must
not become everyone's problem. If Publish blocked, a webhook handler could
stall because one module fell behind — turning a single module's problem into a
Core-wide outage. That is precisely the failure the out-of-process module
design exists to prevent at the process level, and this is the same principle
applied inside the bus.

The cost is real and is tracked as **KB-8**: events go missing. What changed is
that the drop is now *counted and logged* (`Bus.Stats`,
`Subscription.Dropped`) rather than silent. Raising the buffer is not a fix —
it is a bigger cliff. Blocking is not a fix — it is this reasoning reversed.

**Topic matching** is deliberately smaller than MQTT: `*` matches everything, a
trailing `.*` matches a prefix and everything under it, anything else is exact.
It covers the actual need ("give me everything under this prefix") without the
edge cases a general glob matcher brings. There is exactly one matcher —
`eventbus.Matches` — and the rule engine uses it rather than carrying a second
copy that could drift.

## §4a — The rule engine sits on top of the bus

**[recovered]** — `core/internal/rules`.

The bus routes by topic. What it cannot express is a condition on the payload,
or an action. The rule engine adds exactly those two and nothing else, as an
ordinary subscriber — which is why it inherits the drop-rather-than-block
bargain and cannot stall a publisher.

It is Core code rather than a module because a module may only publish into its
own namespace (§9). Something has to be able to route one module's output into
another's inbound topic, and that something cannot itself be a module.

## §4b — The scheduler is a publisher and nothing else

**[recovered]** — `core/internal/scheduler`.

Every other event in this system exists because something arrived: a webhook, a
module's observation, a rule matching one of those. A schedule is the one
source that starts on its own, which is what makes a wall-clock trigger —
"every morning at seven" — expressible at all.

It is Core code for §4a's reason: a module may publish only into its own
namespace (§9), so no module could own a topic other components are meant to
react to. It is deliberately *less* capable than the rule engine. A schedule has
no condition, no action and no operator-supplied payload; its whole effect is
one event on `scheduler.<name>.fired`, and what happens next is a rule's
business or a module's own subscription. That asymmetry is the point: a time
trigger that could also act would be a second, weaker orchestrator beside the
one that already exists.

The topic is *derived* from the schedule's name rather than stored beside it,
which is why the name is validated the way a module id is (§9): it is
interpolated into a topic, so a dot in it would redraw the namespace. The same
reasoning, one layer up.

Cron rather than a fixed interval, because an interval cannot express a
wall-clock time — `24h` from process start means 07:00 only until the first
restart. `@every 90m` gives the interval case back, so the choice was never
symmetric. `core/internal/scheduler/README.md` has that decision in full.

## §4c — The workflow engine is the one component that waits

`core/internal/workflows`.

A rule is one condition and one action, evaluated and forgotten. There is no
memory between two rules and no way to say "…and only if that worked". A
workflow is exactly that missing thing: a trigger matched the same way a rule's
is, then steps that run in order, each deciding from the previous step's outcome
whether to proceed.

**It reaches a module the only way anything in Core reaches a module: by
publishing an event.** A step names a module id and an action, and the engine
publishes on `module.<id>.<action>_request` — composed, never stored, so a step
cannot address something that is not a module request. There is no gRPC client
in this package and no import of `core/internal/module`. A workflow that could
dial would be a second control path to keep in step with the first, and §9's
identity rules would have to be restated in it.

Waiting is what makes it different from §4a and §4b, and everything unusual
about it follows from that:

- **A run executes on its own goroutine**, not on the subscription goroutine.
  The dispatcher matches and returns. A step that waits thirty seconds would
  otherwise stall every other workflow and, through the bus's buffer, start
  dropping events — which is the failure §4 exists to prevent, reintroduced one
  layer up.
- **Every wait has a ceiling.** A module that is stopped publishes nothing, and
  a wait without a timeout is a goroutine and a run record pinned forever. There
  is no way to configure an unbounded one.
- **A run is persisted before each step, not after it.** The record's whole
  value is answering "where did this get to" after a crash, and a row written
  afterwards is one step behind the truth at exactly the moment it is read.
- **An interrupted run is abandoned, not resumed.** The engine cannot know
  whether the step it was waiting on happened; no module here is idempotent and
  nothing carries a deduplication key, so resuming would re-apply an unknowable
  fraction of side effects that already landed. Failing the run states the only
  true thing — nobody knows how far this got.

The loop guard is one line: the engine ignores events carrying its own source.
§4a needs a chain-depth counter because a rule's output is *meant* to feed other
rules; a workflow step's output is meant for a module, so refusing the
self-trigger outright costs nothing. Chaining through a module's result, a
rule's output or a schedule firing still works.

What it deliberately cannot do is **build a payload**. Every step publishes the
triggering event's payload unchanged, which is §4a's bargain applied to a
sequence. A step that could construct one needs an expression language, and the
moment that exists every workflow is a program — with a syntax to version, a
sandbox to argue about, and failure modes that belong to the language rather
than to this system.

## §6 — Node roles

**[recovered]** — `core/internal/cluster`; previously inferred from
`core/internal/secrets/secrets.go`, which names a "server role node" with no
desktop session.

Core is designed to run on more than one kind of machine: a Windows desktop
with a logged-in user, and a headless Linux server. The difference that reaches
the code first is credential storage — a desktop has an OS keyring, a headless
server does not — which is why the secrets package probes rather than assumes.

A node's role is now a declared value rather than a property of its hardware.
`cluster.Role` has three: `client-only` (runs modules for the person at this
machine, keeps nothing on anyone else's behalf), `server` (a Core other nodes
are expected to reach), and `server+aggregate` (a server that also holds the
merged view of what the others have). It is read from `NEXUSCORE_ROLE` at
startup and defaults to `client-only` — the least privileged of the three,
because a node that silently believed it was a server would be one whose
absence is noticed much later, as data nobody kept. An unrecognized value stops
the Core at boot with the variable named.

**Membership is configuration, not negotiation.** Changing a role means
restarting the node, and so does changing the peer list (`NEXUSCORE_PEERS`, a
comma-separated list of addresses). That is the deliberate shape of this
system's multi-node design: there is no live renegotiation to race with, no
split brain to resolve, and no state machine that can disagree with the person
who configured it. `cluster.Manager` is immutable after construction and has no
mutator, which is that decision written where it cannot rot.

What the role does *not* do yet is anything. No route, no store and no module
behaves differently for it — the role vocabulary exists so that the Sync
Manager (§7) has something to be written against, and the first thing that
consumes a role must also be the first thing that enforces one, at the point of
service rather than at startup. Peers are likewise inert: nothing dials them,
so a peer's role and last-seen are recorded as *unknown* rather than guessed
from configuration, and a peer's identity is its address until a handshake
exists to ask it for a better one.

## §7 — Typed data, and the Sync Manager

**[recovered]** — `core/internal/store/store.go` and
`deploy/migrations/0002_module_records.sql`.

Module data is stored in **one flexible table**, `module_records`, "typed" by
the `(module_id, record_type)` pair rather than by a physical table per module.
The reason is stated plainly: it keeps a new module from needing a new table —
or a new `Store` method — every time one ships.

The **Sync Manager** (`core/internal/sync`, Plan M) is the component that
replicates module-scoped data between nodes. It is built. The `sync_scope` and
`updated_at` columns it needed arrived as the additive migration this section
predicted (`0006_module_records_sync.sql`), and `pgstore.SaveEvent`'s
idempotency on event id — written for exactly this — is still waiting for the
event half, which does not exist because events have no `sync_scope` to filter
by.

**It does not move a row itself.** Replication is PostgreSQL logical
replication, and the filtering is done by **publication row filters**
(PostgreSQL 15+). A node publishes `nexuscore_sync_global` (rows scoped
`global`), `nexuscore_sync_all` (everything that may leave), and one
`nexuscore_sync_module_<id>` per module it runs; a subscriber names the ones it
wants — global plus its own modules for a `server`, the single `all` for a
`server+aggregate`. The module-match decision is therefore made by the
subscriber choosing publication *names*, which is what lets the whole thing work
with no handshake and no node identity: the two nodes never have to agree on
anything but the naming convention.

The consequence worth understanding is what `local-only` buys. A `local-only`
row appears in no publication at all, so it is not in the WAL stream any
subscriber can ask for. It is not filtered out on arrival by code that could be
wrong; there is nothing to arrive. No role, no misconfiguration and no bug in
`core/internal/sync` can carry one off the node that wrote it.

`core/internal/cluster` (§6) holds the membership this reads. Two things
changed there in the doing: a peer address is now a **PostgreSQL connection
string**, because the endpoint that has to be reachable is the peer's database
rather than its HTTP port — and because that string can carry a password, the
membership log line redacts it. Core itself still dials no peer: the
replication connection is made by the local PostgreSQL server, and Core's only
outbound call is one catalog read at startup to find out which publications the
peer has.

There is no multi-master and no conflict resolution: one primary per table,
explicit row filters, and forward-only replication (`copy_data = false`), so a
new subscription starts from the moment it exists and never back-fills.

A task is the one record that should **not** be replicated: `module_records`
and events are node-scoped data with a design for syncing, but a task is a
statement about work happening in *this* node's process right now, and a
replicated `running` task from a node that is down is worse than no record.

Secrets are explicitly *out* of anything synced: the whole point of the secrets
package is that credentials never sit in a config file that might be
replicated to a device that should not have them.

## §7a — Tasks are the interval an event cannot express

**[recovered]** — `core/internal/tasks`.

Every other record in this system is a fact about an instant. An event says a
completion was requested, or that one came back; a module record says what the
result was. Neither says anything about the time *between* them — which means a
module that dies mid-job publishes the first event and never the second, and
nothing in the Core can tell that from a job that is merely slow.

A `Task` is exactly that missing interval: an owner, a status that moves
(`pending` → `running` → `done`/`failed`), and when it last moved.

It is deliberately **not** a `record_type`. Module records are typed by the
`(module_id, record_type)` pair and are opaque to Core by design (§7); a task is
operational metadata Core itself interprets, which is why the four statuses are
a closed set and why it has its own table. The boundary is load-bearing in one
direction: a Task carries no payload, no result and no progress percentage,
because the moment it does it is a second, weaker record store with a status
column. A result belongs on the bus or in `module_records`.

Reporting is **opt-in per module**, and the opt-in is the module's rather than
the operator's — a module that never calls `CoreService.ReportTaskStatus` has no
tasks and is unaffected, and there is no environment variable that changes that
either way. This is the one component here with no enabling switch, and the
asymmetry is deliberate: the rule engine is off because it can publish anywhere
and that capability needs consent, and the scheduler is off because enabling it
against a database without its migration fails at boot. Neither applies to a
record that causes nothing to happen and is loaded at no point during startup.

The scoping is §9's, applied one layer down. Because each module talks to its
own `CoreService` bound to its own identity, there is no `module_id` on the
request to forge — so the check that has to exist is on the *update* path, where
a task id alone would otherwise be enough to march another module's job to
`failed`. A mismatch is answered `NotFound` rather than `PermissionDenied`,
because confirming that an id exists and belongs to someone else is itself a
fact about tasks outside the caller's namespace.

## §9 — Module identity and scoping

**[recovered]** — `core/internal/module/grpcmodule/coreservice.go`.

Each module talks to its **own** `CoreService` instance, bound to that module's
id at construction. The caller never asserts who it is; the binding is the
trust anchor. From it follow three enforced rules:

- a module may publish only into `module.<its id>.` — so it cannot impersonate
  another module or forge a `webhook.*` event;
- a module may read and write records only under its own `module_id`;
- a module may read and write secrets only under `<its id>.`.

Consuming is deliberately *not* scoped: `SubscribeEvents` takes any pattern,
because reacting to other modules is the point of a shared bus. That asymmetry
is intentional, and it is why the rule engine had to exist for anything to
trigger a module (**KB-1**).

The module id is therefore not a label — it is interpolated into topic
prefixes, secret prefixes and environment variable names, which is why it is
now validated (**KB-18**).

### Where a module learns its id

**[recovered]** — `core/internal/module/grpcmodule/proxy.go`, `spawnEnv`.

The paragraphs above describe Core's half: the binding is made at construction
from the name in the configuration, and every check follows from it. The
module's half was missing, and the gap was invisible because for a long time
nothing exercised it.

Core spawns a module with three environment variables — where to reach Core,
where to listen, and **which id it was registered under**
(`NEXUSCORE_MODULE_ID`). The third one is recent. Before it, each module
answered "who am I" with a compile-time constant:

```go
const moduleID = "telegram"
```

which agreed with Core's binding only while the configured name happened to
equal the constant. One fact, kept in two places that could not see each other.
The consequence was not a subtle bug: **a second instance of any module could
not start at all**, so one module template could never serve two bots. That is
**KB-45**.

The rule that follows, and it is the load-bearing one:

> **A module's identity is configuration, never code.** Anything derived from
> the id — topic prefixes, secret keys, log fields — is resolved at startup
> from `NEXUSCORE_MODULE_ID`, with the historical constant as a fallback for a
> process nobody named. A `const` that participates in a namespace Core
> enforces is a second source of truth for something that must have one.

## §9a — One Core per configuration

**[inferred]** — `core/internal/instance`, added with **KB-46**. No original
document described this, because nothing enforced it.

Single-instance was assumed everywhere and written down nowhere. It held while
there was one Core, one machine and one of each module, and it stopped holding
the moment §9's fix let one template serve several instances.

The failure it guards is not a crash. Two Cores started from one configuration
both register the same modules, spawn the same binaries and read the same
credentials, and **neither notices**: two bots sharing a token both answer every
message, two AI modules both bill for every completion, two folder watchers race
to write the same file. Nothing errors. The system simply does everything twice.

So a Core takes a lock at boot — after configuration is validated, and before a
database is opened, a port is bound or a module is spawned, because each of
those is a side effect a second copy should not be having. A live holder is
refused by name; a holder whose process is gone is reclaimed.

Two design points worth keeping:

- **A pid and a liveness check, not an OS advisory lock.** `flock` releases
  itself when the holder dies, which is the better guarantee and the worse
  error: it cannot say *who*. The message a refused Core prints is the entire
  user experience of this feature — someone needs to know which process to
  stop — so the weaker guarantee buys the thing that matters more.
- **Reclaiming a dead holder is as important as refusing a live one.** A lock
  needing manual cleanup after a crash teaches people to delete lock files
  reflexively, and that habit defeats the protection permanently.

What this does **not** cover is a second Core on another machine sharing one
database. A file cannot see it. The design for that half — a `core_instances`
table with a heartbeat — is recorded in KB-46 and is not built, because it
cannot be verified without PostgreSQL and a guard nobody has watched refuse
anything is a guard that gets trusted without evidence.

## §10 — Webhook verification

**[recovered]** — `core/internal/api/webhooks.go`.

An inbound webhook is verified by HMAC-SHA256 over the raw body against
`NEXUSCORE_WEBHOOK_SECRET`, compared with `hmac.Equal` — a **constant-time**
comparison. The reason a timing-safe comparison matters here specifically: a
byte-by-byte comparison leaks how much of a candidate signature was correct,
which turns forging a signature from infeasible into a few thousand requests.

The signature exists so an untrusted third party can prove a payload without
holding an admin credential. That intent is currently contradicted by the
bearer-token middleware wrapping the route as well (**KB-12**) — an unresolved
decision, not a settled design.

## §11 — What comes after the base Core

**[inferred]** — from the plan sequence in `history/REFERENCE.md`.

The order the system was built in: the admin surface and storage (Plan A), the
gRPC module contract and proxy (B), the dashboard (C), then real modules
(D–H), then the rule engine (I), the scheduler (J), the task manager (K), and
the cluster manager scaffolding (L). What the citations in `main.go` meant by
"what comes after this" is the module set and the orchestration layer — most of
which now exists. `ROADMAP.md` is the live version of that list.

Plan L was the first part built for something that did not exist yet: the
membership vocabulary the Sync Manager (Part M, §7) was written against, merged
on its own so the types and the configuration were settled and tested before the
first behaviour had to agree with them across a network. **M and N have since
shipped**, so that bet has been settled — the vocabulary held.

Plan K was also the first change to `proto/module.proto` since five modules were
built against it. It went in additive-only — one RPC, one enum, three messages,
no existing field touched — which is the compatibility rule the contract states,
now demonstrated rather than asserted. Note what that does *not* prove: nothing
has yet added a field to an existing message, which is the shape where a stale
generated stub in a module's own module graph stops being theoretical.

**After Plan N the work stopped being features.** What has happened since is
stabilisation, and two entries in it changed the architecture rather than
merely repairing it: §9's rule that identity is configuration (KB-45), and §9a's
one-Core-per-configuration (KB-46). Both existed as unwritten assumptions for
the whole life of the project and only became visible when something finally
tried to violate them. `ROADMAP.md` is the live list of what is left.

## About pgstore

**[recovered]** — `core/internal/store/pgstore/pgstore.go` and this repo's
README.

`pgstore` is a **separate Go module**. The base Core has no third-party
dependency for storage and needs no network access to build; a real Postgres
driver is the only thing that would change that, so it lives outside. `main.go`
imports it only when `NEXUSCORE_DATABASE_URL` is set.

It uses `database/sql` with `lib/pq` rather than `pgx`, for a reason specific
to the sandbox it was built in: `pgx` pulls a test-only dependency chain
through several `gopkg.in` hosts that a restricted egress allowlist did not
include. `lib/pq` has zero third-party dependencies. Swapping the driver later
touches only that package.

`pgstore.Open` does **not** run migrations. Schema changes stay a deliberate,
reviewable step rather than something that happens implicitly on every restart
(**KB-16** covers the operational cost of that choice).

## Why modules are separate processes

**[recovered]** — `core/internal/module/grpcmodule/proxy.go`.

A module runs in its own process, with its own `go.mod`, potentially in another
language, importing only the generated stubs — never `core/internal/*`. Core
never links a module's code. The only thing crossing the boundary is gRPC on
the contract in `proto/module.proto`.

The payoff is isolation: a module that panics, leaks, or blocks takes only
itself down. The import ban is what keeps that real — shared code that both
sides may use has to live in `proto/`, which is the one constraint on the
shared-module-package work (**KB-20**).

Non-secret configuration reaches a spawned module through the **environment at
spawn time**, never over gRPC. Live calls — publish, records, secrets — go over
the wire. Three modules independently agreed on `NEXUSCORE_<MODULE_ID>_<SETTING>`
for their own settings, which is now the written convention.

## What is genuinely lost

Whatever the two original documents said that is *not* reconstructable from the
code: the numbered problem list in `architecture-review.md` (the code cites
"problem #1" and "problem #7"; only their subjects are recoverable, from the
sentences that cite them), and any design decision that was considered and
rejected without leaving a trace in a comment. If the originals turn up, they
supersede this file — keep the citations pointing at whichever is real.
