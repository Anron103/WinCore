# Plans B + D + E + F + G — guidance for the next plan

Forward-looking notes from the module lineage: Plan B (the gRPC module contract
and proxy), Plan D (the Discord module, the first real consumer of it), Plan E
(the Telegram module, the second), Plan F (the AI module, the third — and the
first that is not a chat connector) and Plan G (the Obsidian module, the fourth
— and the first whose outside dependency is not a network service at all). They
are one file for the reason B, D, E and F already were: each plan resolved or
superseded most of the previous one's open items, and keeping them apart meant
reading five files to learn one thing. This file replaces `PLAN_BDEF_MERGE.md`.

The factual record for all five — what they added, file disposition, wiring
commands, payload shapes, how to regenerate stubs, verification performed —
lives in `mention.md`. Design and duplication findings live in `AUDIT.md`.
This file is only the things worth acting on in a later plan.

Plan C (the web dashboard) is independent of this lineage; its notes stay in
`PLAN_C_MERGE.md`.

## Resolved — do not re-litigate

- **The `main.go` module-registration seam exists and has now carried four
  modules.** `NEXUSCORE_MODULES` plus `NEXUSCORE_MODULE_<NAME>_COMMAND` /
  `_ADDR` is how a module is registered. Plans E, F and G each needed **no
  change to `core/` at all** beyond adding their own check harness. Part H
  should need no edit to `core/cmd/nexuscore` either; the only remaining reason
  to touch it is adding an *in-process* module to `inProcessModules`, which no
  remaining part should need.
- **The proto contract has now survived four real consumers unchanged**, across
  three genuinely different shapes. Discord and Telegram are the same shape as
  each other, so their agreement proved less than it looked; the AI module is a
  request/response service with no connection; the Obsidian module is a local
  resource watcher with no network, no credential and an event source it does
  not control. None needed a field, an RPC or a renumbering. Keep it
  additive-only; the rule is stated in `proto/module.proto` and
  `proto/README.md`.
- **A module with no credential at all is a supported shape.** Every module
  before Plan G read exactly one secret at `Start`, closely enough that it
  looked like part of the lifecycle. `modules/obsidian` calls `GetSecret` never
  — a vault path is configuration, not a credential — and nothing in Core
  minded. `obsidiancheck` counts the reads and requires zero, so this stays
  true. Do not add a "read your secret" step to a module that has no secret.
- **Non-secret configuration over the spawn environment works, and now has two
  real users that agree.** The contract has said since Plan B that settings like
  API base URLs and folder paths go to a module at spawn time rather than over
  gRPC. `modules/ai` reads `NEXUSCORE_AI_BASE_URL`/`NEXUSCORE_AI_MODEL` and
  `modules/obsidian` reads `NEXUSCORE_OBSIDIAN_VAULT_PATH`; both work with no
  plumbing at all because `grpcmodule` spawns with `os.Environ()`. Do not add a
  config RPC; this is the mechanism. (What is still *unwritten* is the naming
  rule the two of them happen to share — see below.)
- **`go work sync` + per-module `go mod tidy` have been run** on a networked
  machine, so the indirect versions and `go.sum` files are settled.
  `modules/obsidian` adds exactly one third-party dependency, `fsnotify`, which
  is unavoidable: filesystem notification is an OS API (inotify,
  ReadDirectoryChangesW) with no standard-library equivalent.
- **What `Start`'s long-running work derives its context from is settled in
  practice.** All four real modules ignore the RPC's context for anything
  long-lived and derive from `context.Background()`, cancelling it in `Stop`.
  Four independent implementations read the contract that way, so the open
  question below is now only about *writing it down*, not about choosing.
- **The workspace's Go version now bounds dependency choices, and that is
  fine.** `fsnotify` v1.10 requires Go 1.23; the workspace is Go 1.22, so Plan G
  pinned v1.9.0 rather than raising the floor for six modules to get a release
  it did not need. Expect this again. Raising the workspace to a newer Go is a
  decision on its own, not a side effect of picking a library.

## Act on these

- **Nothing in a running system can trigger *either* of the two modules that
  wait to be asked. This is now the single highest-value Core change, because
  one fix unblocks both.** `coreservice.PublishEvent` enforces that a module may
  only publish into its *own* `module.<its id>.` namespace, and the only HTTP
  publish route is `POST /api/v1/webhooks/{source}`, hard-wired to
  `webhook.<source>`. So no out-of-process module and no API caller can put a
  `module.ai.completion_request` or a `module.obsidian.write_request` on the
  bus — only in-process Core code can, which is exactly what `aicheck` and
  `obsidiancheck` do, and why both loops are provable but neither is usable.
  Consuming is not restricted the same way: `SubscribeEvents` is deliberately
  unscoped, so any module *can* read `module.obsidian.note_changed`. The
  asymmetry is the gap, and Plan G makes it concrete: "a note changed → ask for
  a summary → write it back" is three events, two of which nothing is allowed to
  publish. Three options, in rough order of preference: a rule/orchestration
  component inside Core that publishes on behalf of triggers; a narrow
  relaxation letting a module publish a request into another module's namespace
  (`*_request` topics and nothing else — note this weakens the impersonation
  guarantee the scope check exists for); or an authenticated admin route that
  publishes an arbitrary topic. Whichever is chosen, it is a Core change and it
  is the prerequisite for Plans F and G being more than proven loops. Pair it
  with the spend controls below.

- **A completion costs money and nothing bounds how many get asked for — and a
  vault is now an unbounded source of triggers.** The AI module answers every
  request it sees, four at a time, with no quota, no budget cap and no idea who
  asked. Today that is harmless because nothing can ask. It stops being harmless
  the moment the trigger path exists, and Plan G supplies the most tempting
  trigger there is: a folder that emits an event every time anyone saves a file,
  including a sync client replaying a thousand notes after a restore. Decide
  where the limit lives *before* wiring those together: it belongs above the
  modules, with whatever gains the ability to publish requests, not inside a
  module that cannot know the policy.

- **A `write_request` is not acknowledged, and the next plan is the one that
  will want it to be.** Plan G's module writes the note and publishes nothing:
  no result topic, and deliberately no `note_changed` for its own write (that
  would be an echo loop). So a publisher that asked for a note has no event
  telling it the write happened, or why it did not — only the module's log. That
  was the right call for a first version, but "a message arrives → write a note
  → tell the sender it landed" needs it. If a `module.obsidian.write_result` is
  added, it should carry Plan F's correlation rule verbatim (`request_id` when
  the publisher supplied one, otherwise the request event's id, and always
  `event_id`), which is a second argument for writing that rule down in
  `proto/README.md` rather than in one module's README.

- **Give the module boundary a shared package — the cost is now five copies.**
  `modules/ping`, `discord`, `telegram`, `ai` and `obsidian` each re-declare the
  spawn env-var names, and their `main.go` files are the same file five times;
  `runState`, the teardown ordering and the refuse-then-drain lifecycle are the
  same code four times. Plan G copied all of it verbatim again, because a module
  may not import `core/internal/*` and there is nowhere else to put it. A small
  helper under `proto/` (the one place both sides may import) holding the
  env-var constants, a `Serve(ModuleServiceServer)` entry point, and the
  lifecycle would make the next module's `main` three lines and give the next
  module author a correct `Stop` for free. This is still the highest-value
  cleanup in the lineage, and it gets more expensive every plan. `AUDIT.md` C-4
  and C-5.

- **Make module status an observation, not a memory. Still the big one, and Plan
  G sharpened it again.** `Manager` records `running` when `Start` returns nil
  and never looks again. Four modules now implement `HealthCheck` against real
  state — Discord against the live Gateway, Telegram against its poll loop, AI
  against the subscription plus the provider, Obsidian against the watch loop
  plus a live `stat` of the vault — and `obsidiancheck` shows the flip
  unambiguously: delete the vault folder under a running module and health goes
  false with nothing else changing. Nothing in Core calls any of them. A poll
  loop in `Manager`, a fifth status for "running but unhealthy", and the
  dashboard's module rail showing it would close the largest gap between what
  this system is designed to do and what it does. `AUDIT.md` B-1 and D-3.

- **`SubscribeEvents` has no readiness signal, and two harnesses now work around
  it the same way.** A module's `SubscribeEvents` call returns a stream as soon
  as the RPC is *sent*; Core's handler — which is what actually calls
  `Bus.Subscribe` — may not have run when the module's `Start` returns. An event
  published in that window is delivered to nobody. `aicheck` hit it
  intermittently and `obsidiancheck` republishes for the same reason, which is
  what any real publisher would have to do. Two additive fixes are available,
  either of which closes it for every module at once: have Core's
  `SubscribeEvents` handler call `grpc.SendHeader` once the bus subscription
  exists (the module then blocks on `stream.Header()`), or send one sentinel
  `Event` as the first message on the stream. The first is invisible to any
  module that does not opt in, so it is the safer of the two. Whichever is
  chosen, say so in `proto/module.proto` next to the RPC.

- **Fix the outbound-subscription drop once, for every module — and note that
  Plan G made the symptom worse, not better.** If Core restarts or the
  `SubscribeEvents` stream ends, all four modules' watch goroutines exit and
  nothing restarts them. The AI module at least reports it, because its health
  includes its subscription. The Obsidian module does not: its health covers the
  *watch*, so a dropped `write_request` stream leaves it reporting healthy while
  half its contract is silently dead — the same shape as Discord and Telegram.
  Making health cover the subscription in every module is a band-aid;
  resubscribe-with-backoff in the shared module-side helper above is the fix.
  `AUDIT.md` B-2, and each module's README under Known limits.

- **Fold `pingcheck`, `discordcheck`, `telegramcheck`, `aicheck` and
  `obsidiancheck` into build-tagged `go test` integration tests, together.**
  Plan B proposed this for `pingcheck` alone; there are now five harnesses that
  are largely the same program five times (`AUDIT.md` C-2) — `harness`,
  `freeAddr`, `healthAt` and `coreStillWorks` are near-copies four times over.
  One shared "stand up real Core infrastructure and register one out-of-process
  module" helper serves all five and gets the cross-process gRPC loop running in
  CI. Keep the offline-by-default / opt-in-live split when doing it — and note
  what Plan G demonstrates: a module whose outside dependency is *local* has no
  live half at all. `obsidiancheck` never skips anything, which is what every
  one of these should aspire to.

- **Decide the payload conventions across modules, now that there are three
  families.** Three things are unresolved and they interact:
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
    pair on the bus: the result carries `request_id` (the publisher's own key
    when it supplied one, otherwise the request event's Core-assigned id) and
    always also `event_id`. Plan G's `write_request` has neither, because it has
    no result to correlate with. Any future module that answers requests should
    use exactly Plan F's rule, so a caller writes the matching logic once.
  - *Paths and identifiers.* Plan G established that a path on the bus is
    vault-relative and always forward-slash, whatever the host OS, so a Windows
    Core and a Linux Core watching the same folder publish the same string. Any
    later module that names a file should do the same rather than inventing a
    second spelling.

- **Write down what the ctx passed to `Module.Start` means.** The choice is
  settled (see above); the interface's doc comment still does not say it, and
  `main.go` passes a process-lifetime context while the admin API passes the
  HTTP request's, so an in-process module that derives long-running work from it
  still dies when the response is written — `echomodule` does exactly that.
  `AUDIT.md` A-1 has the reproduction. Put the rule in the doc comment, because
  the next module author will read that and nothing else.

- **Name the per-module configuration variables by a rule — two modules now
  agree and nothing says so.** `modules/ai` chose `NEXUSCORE_AI_BASE_URL` /
  `NEXUSCORE_AI_MODEL` and `modules/obsidian` chose
  `NEXUSCORE_OBSIDIAN_VAULT_PATH`, i.e. `NEXUSCORE_<MODULE_ID>_<SETTING>`, which
  reads well and does not collide with `NEXUSCORE_MODULE_<NAME>_COMMAND`/`_ADDR`
  (Core's own registration variables, which are about a module rather than *for*
  it). It is now a convention with two users and no documentation, which is
  exactly the state in which the third module picks something else. One sentence
  in `proto/README.md` next to the spawn-time-configuration rule settles it.

- **Nothing restarts a module whose Start failed, and nothing notices one that
  dies later.** `StartAll` isolates the failure and Core keeps serving, but
  recovery is a manual `POST /api/v1/modules/{name}/start`. Plan G adds a case
  that will actually happen: a vault on a removable drive or a network share
  goes away, health goes false, and the module never recovers on its own even
  after the folder comes back — its watch is gone. A supervised-restart policy
  deserves a plan of its own; do not bolt retry loops into individual modules,
  which is what Plans D, E, F and G were all explicitly told not to do. Keep the
  AI module's distinction when writing it: a failed completion is deliberately
  not retried, because it costs money and may not be idempotent for the caller.

- **Pick the right module to copy — there are three shapes now, not two.**
  - A *connector* (long-lived connection, inbound `message_received` and
    outbound `send_request`): copy `modules/telegram` for a polling integration
    or `modules/discord` for a push/socket one.
  - A *service* (something on the bus asks, the module answers): copy
    `modules/ai`. It is the pattern for request/result topics, the correlation
    rule, bounded concurrency over slow work, failure-as-an-event, and putting
    the outside dependency behind a one-method interface so the whole loop is
    testable offline.
  - A *local resource* (the module watches something on the machine and acts on
    it): copy `modules/obsidian`. It is the pattern for an event source the
    module does not control — coalescing a burst into one event, guarding
    against reacting to its own writes, validating a path or identifier that
    arrived in a payload before touching anything, writing through a temp file
    and a rename so a reader never sees half a change, and a health check that
    *looks* rather than remembers because the thing it depends on is local. It
    is also the only module with no credential.
  - `modules/ping` proves the contract and nothing else. Do not start from it.

- **A second Core on the same data has no coordination, and Plan G is the first
  place that bites.** The self-write guard is per-process: it stops a module
  from reacting to its *own* writes. Two Cores — the Windows one and the Linux
  one, which is a stated goal — pointed at the same synced vault would each
  publish `note_changed` for the other's writes, and a rule that answers those
  would ping-pong across machines. Nothing in the design says which Core owns a
  resource. Worth settling before a second module watches shared state.

- **Nothing has used `SaveRecord`/`ListRecords` yet.** Four real modules in, the
  record half of `CoreService` is still exercised only by unit tests. Plan G had
  the most plausible use so far — remembering which notes it has seen across a
  restart, so a vault that changed while Core was down could be reconciled — and
  deliberately did not, because reconciliation was not in its scope. So
  `module_records` remains unproven against a real consumer, and the first plan
  that needs durable module state will be the one that discovers whatever is
  wrong with it. Worth being the plan that checks it on purpose.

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
  section A reports live in exactly those packages, and all four module plans so
  far added tests only under their own module and their own check harness.
  `eventbus` is the most exposed of the four and Plan G raised its exposure
  again: every module depends on its delivery and its documented 64-event
  per-subscriber drop, the AI module is the first whose work is slow enough for
  that buffer to matter, and the Obsidian module is the first that can *produce*
  a burst larger than it — restoring a vault from backup rewrites thousands of
  files. The module coalesces per path, which does not help when the paths are
  all different.

- **Nothing has run the Obsidian module against real Obsidian.**
  `obsidiancheck` proves the filesystem contract, which is the part that can be
  automated; it does not prove the editor's behaviour. Two things are worth ten
  minutes with a real vault before anything depends on this: that Obsidian
  notices a note replaced by rename (it should — that is how its own sync
  writes), and that Obsidian's own save produces one sensible `note_changed`
  rather than a burst the debounce did not catch. Neither is a code change if
  they hold, and both are cheap to check.

- **Binary attachments cannot be written, only observed.** `write_request`
  carries `content` as a JSON string, so a note is text. Changes to attachments
  already in the vault *are* published, because `note_changed` carries a path.
  If a later plan needs to put an image in a vault, the additive answer is a
  `content_base64` field alongside `content` — decide it there rather than
  widening `content`'s meaning.

- **If webhook mode is ever wanted for Telegram, it is a poll-loop swap, not a
  redesign.** `bot.StartWebhook` plus an HTTP handler replaces `bot.Start`;
  everything else — secret handling, payloads, throttle, teardown — is
  unchanged. It buys latency and drops the long-poll traffic, and it costs a
  public HTTPS endpoint, which is exactly why v1 polls. Note that a token may
  have only one consumer: a registered webhook and a `getUpdates` poller
  conflict (Telegram answers `409`), so the two modes are mutually exclusive
  per bot.
