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

| Document | Holds |
| --- | --- |
| `SETUP.md` | getting it running and connected |
| `KNOWN_BUGS.md` | what is broken, how to reproduce it, and the real fix |
| `OPERATIONS.md` | running it day to day |
| `TESTING.md` | the automated suite and the manual test guide |
| `ROADMAP.md` | what the next plan should act on |
| `REFERENCE.md` | what each merged plan added, in detail |
| `ARCHITECTURE.md` (this file) | why the design is the shape it is |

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

## §6 — Node roles

**[inferred]** — from `core/internal/secrets/secrets.go`, which names a
"server role node" with no desktop session.

Core is designed to run on more than one kind of machine: a Windows desktop
with a logged-in user, and a headless Linux server. The difference that reaches
the code is credential storage — a desktop has an OS keyring, a headless server
does not — which is why the secrets package probes rather than assumes.

## §7 — Typed data, and the Sync Manager

**[recovered]** — `core/internal/store/store.go` and
`deploy/migrations/0002_module_records.sql`.

Module data is stored in **one flexible table**, `module_records`, "typed" by
the `(module_id, record_type)` pair rather than by a physical table per module.
The reason is stated plainly: it keeps a new module from needing a new table —
or a new `Store` method — every time one ships.

The **Sync Manager** is the planned component that replicates module-scoped
data between nodes. It is not built. Two things exist because of it: the
`sync_scope` and `updated_at` columns are deliberately *omitted* from
`module_records` until something reads them (adding them later is an additive
migration), and `pgstore.SaveEvent` is idempotent on event id, because a module
and a re-sync could both try to write the same event.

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

**[inferred]** — from the plan sequence in `REFERENCE.md`.

The order the system was built in: the admin surface and storage (Plan A), the
gRPC module contract and proxy (B), the dashboard (C), then real modules
(D–H), then the rule engine (I), the scheduler (J), and the task manager (K).
What the citations in `main.go` meant by "what comes after this" is the module
set and the orchestration layer — most of which now exists. `ROADMAP.md` is the
live version of that list.

Plan K is also the first change to `proto/module.proto` since five modules were
built against it. It went in additive-only — one RPC, one enum, three messages,
no existing field touched — which is the compatibility rule the contract states,
now demonstrated rather than asserted. Note what that does *not* prove: nothing
has yet added a field to an existing message, which is the shape where a stale
generated stub in a module's own module graph stops being theoretical.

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
