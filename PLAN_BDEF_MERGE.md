# Plans B + D + E + F — guidance for the next plan

Forward-looking notes from the module lineage: Plan B (the gRPC module contract
and proxy), Plan D (the Discord module, the first real consumer of it), Plan E
(the Telegram module, the second) and Plan F (the AI module, the third — and the
first that is not a chat connector). They are one file for the reason B, D and E
already were: each plan resolved or superseded most of the previous one's open
items, and keeping them apart meant reading four files to learn one thing. This
file replaces `PLAN_BDE_MERGE.md`.

The factual record for all four — what they added, file disposition, wiring
commands, payload shapes, how to regenerate stubs, verification performed —
lives in `mention.md`. Design and duplication findings live in `AUDIT.md`.
This file is only the things worth acting on in a later plan.

Plan C (the web dashboard) is independent of this lineage; its notes stay in
`PLAN_C_MERGE.md`.

## Resolved — do not re-litigate

- **The `main.go` module-registration seam exists and has now carried three
  modules.** `NEXUSCORE_MODULES` plus `NEXUSCORE_MODULE_<NAME>_COMMAND` /
  `_ADDR` is how a module is registered. Plans E and F each needed **no change
  to `core/` at all** beyond adding their own check harness. Parts G–H should
  need no edit to `core/cmd/nexuscore` either; the only remaining reason to
  touch it is adding an *in-process* module to `inProcessModules`, which no
  remaining part should need.
- **The proto contract has now survived three real consumers unchanged**, and
  Plan F is the one that tested it properly. Discord and Telegram are the same
  shape as each other — a long-lived connection with an inbound and an outbound
  topic — so their agreement proved less than it looked. The AI module is a
  request/response service with no connection at all, and it still needed no
  field, no RPC and no renumbering. Keep it additive-only; the rule is stated in
  `proto/module.proto` and `proto/README.md`.
- **Non-secret configuration over the spawn environment works, and now has a
  real user.** The contract has said since Plan B that settings like API base
  URLs go to a module at spawn time rather than over gRPC, but until Plan F
  every module needed only the two addresses `grpcmodule` already passes.
  `modules/ai` reads `NEXUSCORE_AI_BASE_URL` and `NEXUSCORE_AI_MODEL`, and it
  works with no plumbing at all because `grpcmodule` spawns with `os.Environ()`:
  setting them on Core is enough. Do not add a config RPC; this is the
  mechanism. (What is *not* settled is how the variables should be named — see
  below.)
- **`go work sync` + per-module `go mod tidy` have been run** on a networked
  machine, so the indirect versions and `go.sum` files are settled. `modules/ai`
  adds no third-party dependency at all — its provider client is `net/http` —
  so it changed nothing outside its own `go.mod`/`go.sum`.
- **What `Start`'s long-running work derives its context from is settled in
  practice.** All three real modules ignore the RPC's context for anything
  long-lived and derive from `context.Background()`, cancelling it in `Stop`.
  Three independent implementations read the contract that way, so the open
  question below is now only about *writing it down*, not about choosing.

## Act on these

- **Give the module boundary a shared package — the cost is now four copies.**
  `modules/ping`, `modules/discord`, `modules/telegram` and `modules/ai` each
  re-declare the spawn env-var names, and their `main.go` files are the same
  file four times; `runState`, the teardown ordering, and `scrub` are the same
  code three times. Plan F copied all three verbatim again, because a module may
  not import `core/internal/*` and there is nowhere else to put them. A small
  helper under `proto/` (the one place both sides may import) holding the
  env-var constants, a `Serve(ModuleServiceServer)` entry point, and the
  refuse-new-work-then-drain lifecycle would make the next module's `main` three
  lines and give the next module author a correct `Stop` for free. This is now
  the highest-value cleanup in the lineage. `AUDIT.md` C-4 and C-5.

- **Make module status an observation, not a memory. This is still the big one,
  and Plan F strengthened it further.** `Manager` records `running` when `Start`
  returns nil and never looks again. Three modules now implement `HealthCheck`
  against real state — Discord against the live Gateway, Telegram against "the
  poll loop is running *and* its last `getUpdates` succeeded", AI against "the
  subscription is live *and* the provider is answering" — and `aicheck` proves
  the distinction is real twice over: unhealthy before `Start` with no Core at
  all, and healthy→unhealthy when the provider starts returning `500` while the
  module keeps serving and keeps answering requests with failures. Nothing in
  Core calls any of them. A poll loop in `Manager`, a fifth status for "running
  but unhealthy", and the dashboard's module rail showing it would close the
  largest gap between what this system is designed to do and what it does.
  `AUDIT.md` B-1 and D-3.

- **`SubscribeEvents` has no readiness signal, and Plan F found it the hard
  way.** A module's `SubscribeEvents` call returns a stream as soon as the RPC
  is *sent*; Core's handler — which is what actually calls `Bus.Subscribe` — may
  not have run when the module's `Start` returns. An event published in that
  window is delivered to nobody. It is microseconds wide, so Discord and
  Telegram never noticed (nothing publishes to them the instant they start), but
  `aicheck` publishes a completion request immediately after `StartAll` and hit
  it intermittently; the harness now republishes to work around it, which is
  what any real publisher would have to do too. Two additive fixes are
  available, either of which closes it for every module at once: have Core's
  `SubscribeEvents` handler call `grpc.SendHeader` once the bus subscription
  exists (the module then blocks on `stream.Header()`), or send one sentinel
  `Event` as the first message on the stream. The first is invisible to any
  module that does not opt in, so it is the safer of the two. Whichever is
  chosen, say so in `proto/module.proto` next to the RPC.

- **Fix the outbound-subscription drop once, for every module.** If Core
  restarts or the `SubscribeEvents` stream ends, all three modules' watch
  goroutines exit and nothing restarts them. Plan F narrowed the damage rather
  than fixing it: because the AI module's health includes its subscription, a
  dropped stream at least shows up as unhealthy, where Discord and Telegram keep
  reporting healthy with their outbound half silently dead. Recorded in
  `AUDIT.md` B-2 and in each module's README under Known limits, because it is
  the same defect copied. Resubscribe-with-backoff belongs in the shared
  module-side helper above, not in three (soon more) hand-written loops.

- **Fold `pingcheck`, `discordcheck`, `telegramcheck` and `aicheck` into
  build-tagged `go test` integration tests, together.** Plan B proposed this for
  `pingcheck` alone; there are now four harnesses that are largely the same
  program four times (`AUDIT.md` C-2) — `aicheck`'s `harness`, `freeAddr`,
  `healthAt` and `coreStillWorks` are near-copies of `telegramcheck`'s, which
  were near-copies of `discordcheck`'s. One shared "stand up real Core
  infrastructure and register one out-of-process module" helper serves all four
  and gets the cross-process gRPC loop running in CI. Keep the
  offline-by-default / opt-in-live split when doing it — and note what `aicheck`
  demonstrates: with a fake endpoint standing in for the outside service, the
  *entire* loop runs offline, not just the failure paths. That is the pattern to
  generalise, and it is available to any module whose outside service is HTTP.

- **Decide the payload conventions across modules, now that there are two
  families.** Two things are unresolved and they interact:
  - *Send-request field names.* `module.discord.send_request` is
    `{channel_id, content, reply_to_message_id}` and
    `module.telegram.send_request` is
    `{chat_id, text, reply_to_message_id, thread_id}`, with `content` accepted
    as an alias for `text`. Pick one canonical pair of names, teach both modules
    the alias in both directions, and document it once. The one real obstacle to
    a shared typed message: Discord ids are snowflake **strings**, Telegram chat
    ids are **int64** (and may instead be an `@username`), so a shared field has
    to be a string or an opaque scalar, not a number.
  - *Request/response correlation.* Plan F introduced the first request→result
    pair on the bus, and its rule is: the result carries `request_id` (the
    publisher's own key when it supplied one, otherwise the request event's
    Core-assigned id) and always also `event_id`. It is documented in
    `modules/ai/README.md` and enforced by `aicheck`. Any future module that
    answers requests should use exactly this, so a caller writes the matching
    logic once — which is an argument for writing it down in `proto/README.md`
    rather than in one module's README.

- **Write down what the ctx passed to `Module.Start` means.** The choice is
  settled (see above); the interface's doc comment still does not say it, and
  `main.go` passes a process-lifetime context while the admin API passes the
  HTTP request's, so an in-process module that derives long-running work from it
  still dies when the response is written — `echomodule` does exactly that.
  `AUDIT.md` A-1 has the reproduction. Put the rule in the doc comment, because
  the next module author will read that and nothing else.

- **Name the per-module configuration variables by a rule, before there are
  several.** `modules/ai` chose `NEXUSCORE_AI_BASE_URL` / `NEXUSCORE_AI_MODEL`,
  i.e. `NEXUSCORE_<MODULE_ID>_<SETTING>`, which reads well and does not collide
  with `NEXUSCORE_MODULE_<NAME>_COMMAND`/`_ADDR` (Core's own registration
  variables, which are about a module rather than *for* it). Nothing states
  that, so the next module may well pick something else. One sentence in
  `proto/README.md` next to the spawn-time-configuration rule settles it.

- **Nothing restarts a module whose Start failed, and nothing notices one that
  dies later.** `StartAll` isolates the failure and Core keeps serving, but
  recovery is a manual `POST /api/v1/modules/{name}/start`. A supervised-restart
  policy deserves a plan of its own; do not bolt retry loops into individual
  modules, which is what Plans D, E and F were all explicitly told not to do.
  Note that the AI module deliberately does not retry a failed completion
  either, for a second reason: a completion costs money and may not be
  idempotent for the caller, so the decision belongs to whoever published the
  request. A supervision plan should keep that distinction.

- **Pick the right module to copy — there are two shapes now, not one.**
  - A *connector* (long-lived connection, inbound `message_received` and
    outbound `send_request`): copy `modules/telegram` for a polling integration
    or `modules/discord` for a push/socket one. Keep the payload field names
    parallel so a consumer can treat "a chat message arrived" uniformly.
  - A *service* (something on the bus asks, the module answers): copy
    `modules/ai`. It is the pattern for request/result topics, the correlation
    rule, bounded concurrency over slow work, failure-as-an-event, and putting
    the outside dependency behind a one-method interface so the whole loop is
    testable offline.
  - `modules/ping` proves the contract and nothing else. Do not start from it.

- **Nothing has used `SaveRecord`/`ListRecords` yet.** Three real modules in, the
  record half of `CoreService` is still exercised only by unit tests — Discord
  and Telegram publish events, and the AI module deliberately publishes its
  results rather than storing them. So `module_records` is unproven against a
  real consumer, and the first plan that needs durable module state will be the
  one that discovers whatever is wrong with it. Worth being the plan that checks
  it on purpose rather than by accident.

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

- **Four consequential packages still have no tests at all:** `eventbus`,
  `module` (the `Manager`), `secrets` and `auth`. Both defects `AUDIT.md`
  section A reports live in exactly those packages, and all three module plans
  so far added tests only under their own module and their own check harness.
  Whatever the next plan is, it is worth carrying a test for the part of that
  list it touches. `eventbus` is the most exposed of the four: every module
  depends on its delivery and its documented 64-event per-subscriber drop, and
  the AI module is the first whose work is slow enough for that buffer to
  matter.

- **If webhook mode is ever wanted for Telegram, it is a poll-loop swap, not a
  redesign.** `bot.StartWebhook` plus an HTTP handler replaces `bot.Start`;
  everything else — secret handling, payloads, throttle, teardown — is
  unchanged. It buys latency and drops the long-poll traffic, and it costs a
  public HTTPS endpoint, which is exactly why v1 polls. Note that a token may
  have only one consumer: a registered webhook and a `getUpdates` poller
  conflict (Telegram answers `409`), so the two modes are mutually exclusive
  per bot.
