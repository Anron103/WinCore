# Plans B + D + E + F + G + H — guidance for the next plan

> **Superseded.** Its forward-looking notes are now `docs/ROADMAP.md` part 1; its live-defect table is now `docs/KNOWN_BUGS.md`. Kept for history; not maintained.

Forward-looking notes from the module lineage: Plan B (the gRPC module contract
and proxy), Plan D (the Discord module, the first real consumer of it), Plan E
(the Telegram module, the second), Plan F (the AI module, the third — and the
first that is not a chat connector), Plan G (the Obsidian module, the fourth —
and the first whose outside dependency is not a network service at all) and
Plan H (the Notepad++ module, the fifth — and the first that is a second copy
of an existing one). They are one file for the reason B, D, E, F and G already
were: each plan resolved or superseded most of the previous one's open items,
and keeping them apart meant reading six files to learn one thing. This file
replaces `PLAN_BDEFG_MERGE.md`.

The factual record for all six — what they added, file disposition, wiring
commands, payload shapes, how to regenerate stubs, verification performed —
lives in `mention.md`. Design and duplication findings live in `AUDIT.md`;
operational behaviour lives in `RUNBOOK.md`. This file is only the things worth
acting on in a later plan.

Plan C (the web dashboard) is independent of this lineage; its notes stay in
`PLAN_C_MERGE.md`.

## Resolved — do not re-litigate

- **The `main.go` module-registration seam has now carried five modules.**
  `NEXUSCORE_MODULES` plus `NEXUSCORE_MODULE_<NAME>_COMMAND` / `_ADDR` is how a
  module is registered. Plans E, F, G and H each needed **no change to `core/`
  at all** beyond adding their own check harness — Plan H was predicted to need
  none and needed none. The only remaining reason to touch
  `core/cmd/nexuscore` is adding an *in-process* module to `inProcessModules`,
  which no remaining part should need.
- **The proto contract has survived five real consumers unchanged.** Be honest
  about what that proves: Discord and Telegram are the same shape as each other,
  and Notepad++ is the same shape as Obsidian, so the *distinct* shapes are
  three — a connector, a request/response service, and a local resource
  watcher. None needed a field, an RPC or a renumbering. Keep it additive-only;
  the rule is stated in `proto/module.proto` and `proto/README.md`.
- **A module with no credential at all is a supported shape, and now has two
  users.** `modules/obsidian` and `modules/notepadpp` call `GetSecret` never — a
  folder path is configuration, not a credential — and nothing in Core minds.
  Both check harnesses count the reads and require zero, so this stays true. Do
  not add a "read your secret" step to a module that has no secret.
- **Non-secret configuration over the spawn environment works, with three real
  users that agree.** `modules/ai` reads `NEXUSCORE_AI_BASE_URL`/`_MODEL`,
  `modules/obsidian` reads `NEXUSCORE_OBSIDIAN_VAULT_PATH`, `modules/notepadpp`
  reads `NEXUSCORE_NOTEPADPP_FOLDER_PATH`; all work with no plumbing at all
  because `grpcmodule` spawns with `os.Environ()`. Do not add a config RPC; this
  is the mechanism. (The naming rule the three of them share is still
  *unwritten* — see below, and note it is now the item most likely to be broken
  by the next author, because three silent agreements look like a coincidence.)
- **What `Start`'s long-running work derives its context from is settled in
  practice.** All five real modules ignore the RPC's context for anything
  long-lived and derive from `context.Background()`, cancelling it in `Stop`.
  The open question below is only about *writing it down*, not about choosing.
- **The workspace's Go version bounds dependency choices, and that is fine.**
  `fsnotify` v1.10 requires Go 1.23; the workspace is Go 1.22, so Plans G and H
  both pin v1.9.0 rather than raising the floor for seven modules to get a
  release neither needed. Expect this again. Raising the workspace to a newer Go
  is a decision on its own, not a side effect of picking a library.
- **A Windows-only module does not need a Windows-only build.** Plan H targets
  Windows because Notepad++ only runs there, and its code is nevertheless
  portable, because at the v1 tier it is a plain folder watcher. So it compiles
  and its unit tests and check harness run on any host, and `autotest.sh` claims
  only the `GOOS=windows` cross-compile for it (`XC_LINUX` / `XC_WINDOWS`).
  That is the pattern to copy: constrain the *claim*, not the code, for as long
  as the code has nothing platform-specific in it. See below for what changes
  when that stops being true.

## Act on these

- **`modules/notepadpp` is `modules/obsidian` with different nouns, and that is
  now the strongest argument in this file for the shared package.** Plan H was
  told to copy Plan G and did; the result is six near-identical `main.go` files,
  six copies of `runState` and the teardown ordering, and — new with Plan H —
  two complete copies of a folder watcher, a self-write guard, a path-containment
  validator and an atomic write. The two differ in the module id, the topic
  names, the env-var name and the prose in the comments. Nothing else. A small
  helper under `proto/` (the one place both sides may import) holding the
  env-var constants, a `Serve(ModuleServiceServer)` entry point and the
  lifecycle would make the next module's `main` three lines; a second helper for
  "watch a folder, write into it safely, do not echo yourself" would have made
  Plan H a payload file and a README. **Do this before a third folder-watching
  module exists**, because the merge gets harder with each copy and the two
  copies will drift the moment one of them is fixed. `AUDIT.md` C-4 and C-5.
  Note the one real constraint on the design: a module may not import
  `core/internal/*`, so `proto/` is where it has to live, and `proto/` currently
  contains only generated code — putting hand-written code there is a decision
  to make deliberately, not to slide into.

- **Three modules now wait to be asked, and nothing in a running system can ask
  any of them. Still the single highest-value Core change; one fix unblocks all
  three.** `coreservice.PublishEvent` enforces that a module may only publish
  into its *own* `module.<its id>.` namespace, and the only HTTP publish route
  is `POST /api/v1/webhooks/{source}`, hard-wired to `webhook.<source>`. So no
  out-of-process module and no API caller can put a
  `module.ai.completion_request`, a `module.obsidian.write_request` or a
  `module.notepadpp.write_request` on the bus — only in-process Core code can,
  which is exactly what `aicheck`, `obsidiancheck` and `notepadppcheck` do, and
  why all three loops are provable but none is usable. Consuming is not
  restricted the same way: `SubscribeEvents` is deliberately unscoped, so any
  module *can* read `module.notepadpp.file_changed`. The asymmetry is the gap.
  Three options, in rough order of preference: a rule/orchestration component
  inside Core that publishes on behalf of triggers; a narrow relaxation letting
  a module publish a request into another module's namespace (`*_request` topics
  and nothing else — note this weakens the impersonation guarantee the scope
  check exists for); or an authenticated admin route that publishes an arbitrary
  topic. Whichever is chosen, it is a Core change and it is the prerequisite for
  Plans F, G and H being more than proven loops. Pair it with the spend controls
  below. `RUNBOOK.md` §5 documents the symptom for an operator.

- **A completion costs money and nothing bounds how many get asked for — and
  there are now two unbounded sources of triggers on one machine.** The AI
  module answers every request it sees, four at a time, with no quota, no budget
  cap and no idea who asked. Today that is harmless because nothing can ask. It
  stops being harmless the moment the trigger path exists, and Plans G and H
  each supply a folder that emits an event every time anyone saves a file —
  including a sync client replaying a thousand files after a restore, or a build
  writing into a watched source folder. Decide where the limit lives *before*
  wiring those together: it belongs above the modules, with whatever gains the
  ability to publish requests, not inside a module that cannot know the policy.

- **A `write_request` is still not acknowledged, and there are now two modules
  that would want it to be.** Both folder modules write the file and publish
  nothing: no result topic, and deliberately no change event for their own write
  (that would be an echo loop). So a publisher that asked for a file has no
  event telling it the write happened, or why it did not — only the module's
  log. That was the right call for a first version, but "a message arrives →
  write a file → tell the sender it landed" needs it. If a `write_result` is
  added, add it to **both** modules in the same change and give it Plan F's
  correlation rule verbatim (`request_id` when the publisher supplied one,
  otherwise the request event's id, and always `event_id`) — which is a second
  argument for writing that rule down in `proto/README.md` rather than in one
  module's README.

- **Make module status an observation, not a memory. Still the big one.**
  `Manager` records `running` when `Start` returns nil and never looks again.
  Five modules now implement `HealthCheck` against real state — Discord against
  the live Gateway, Telegram against its poll loop, AI against the subscription
  plus the provider, Obsidian and Notepad++ against the watch loop plus a live
  `stat` of the folder — and both folder harnesses show the flip unambiguously:
  delete the watched folder under a running module and health goes false with
  nothing else changing. Nothing in Core calls any of them, and no route exposes
  it. A poll loop in `Manager`, a fifth status for "running but unhealthy", and
  the dashboard's module rail showing it would close the largest gap between
  what this system is designed to do and what it does. `AUDIT.md` B-1 and D-3,
  `RUNBOOK.md` §3.

- **`SubscribeEvents` has no readiness signal, and three harnesses now work
  around it the same way.** A module's `SubscribeEvents` call returns a stream as
  soon as the RPC is *sent*; Core's handler — which is what actually calls
  `Bus.Subscribe` — may not have run when the module's `Start` returns. An event
  published in that window is delivered to nobody. `aicheck` hit it
  intermittently; `obsidiancheck` and `notepadppcheck` republish for the same
  reason, which is what any real publisher would have to do. Two additive fixes
  are available, either of which closes it for every module at once: have Core's
  `SubscribeEvents` handler call `grpc.SendHeader` once the bus subscription
  exists (the module then blocks on `stream.Header()`), or send one sentinel
  `Event` as the first message on the stream. The first is invisible to any
  module that does not opt in, so it is the safer of the two. Whichever is
  chosen, say so in `proto/module.proto` next to the RPC.

- **Fix the outbound-subscription drop once, for every module.** If Core
  restarts or the `SubscribeEvents` stream ends, all five modules' watch
  goroutines exit and nothing restarts them. The AI module at least reports it,
  because its health includes its subscription. Obsidian and Notepad++ do not:
  their health covers the *watch*, so a dropped `write_request` stream leaves
  each reporting healthy while half its contract is silently dead — the same
  shape as Discord and Telegram. Making health cover the subscription in every
  module is a band-aid; resubscribe-with-backoff in the shared module-side
  helper above is the fix. `AUDIT.md` B-2, and each module's README under Known
  limits.

- **Fold the six check harnesses into build-tagged `go test` integration tests,
  together.** Plan B proposed this for `pingcheck` alone; there are now six
  harnesses that are largely the same program six times (`AUDIT.md` C-2) —
  `harness`, `freeAddr`, `healthAt` and `coreStillWorks` are near-copies five
  times over, and `notepadppcheck` is `obsidiancheck` with the nouns changed.
  One shared "stand up real Core infrastructure and register one out-of-process
  module" helper serves all six and gets the cross-process gRPC loop running in
  CI. Keep the offline-by-default / opt-in-live split when doing it — and note
  what Plans G and H demonstrate: a module whose outside dependency is *local*
  has no live half at all. Neither of those two skips anything, which is what
  every one of these should aspire to.

- **Two modules now watch folders, and nothing stops them watching the same
  one.** Point `NEXUSCORE_OBSIDIAN_VAULT_PATH` and
  `NEXUSCORE_NOTEPADPP_FOLDER_PATH` at overlapping trees and every save produces
  two events on two topics, and a `write_request` to one is announced by the
  other — each module's self-write guard is per-process and knows nothing about
  the other's writes. That is a genuine loop, not a cosmetic one: a rule that
  answered `module.obsidian.note_changed` with a `module.notepadpp.write_request`
  and vice versa would run forever. Nothing in the design says which module owns
  a folder. This is the same problem as the two-Cores one below, arriving a plan
  earlier and inside a single process tree, and it is worth settling before a
  third watcher exists. The cheap partial answer is a startup check that refuses
  overlapping roots; the real answer is ownership stated somewhere Core can see.

- **Decide the payload conventions across modules, now that there are three
  families and two members of one of them.** Four things are unresolved and they
  interact:
  - *Send-request field names.* `module.discord.send_request` is
    `{channel_id, content, reply_to_message_id}` and
    `module.telegram.send_request` is
    `{chat_id, text, reply_to_message_id, thread_id}`, with `content` accepted
    as an alias for `text`. Pick one canonical pair of names, teach both modules
    the alias in both directions, and document it once. The one real obstacle to
    a shared typed message: Discord ids are snowflake **strings**, Telegram chat
    ids are **int64** (and may instead be an `@username`), so a shared field has
    to be a string or an opaque scalar, not a number.
  - *Change-event topic names.* Obsidian publishes `note_changed`, Notepad++
    publishes `file_changed`, and the payloads are identical
    (`{path, op, size?, hash?}`). Plan H's own text named `file_changed`, so it
    was right to use it, but a consumer that wants "any watched file changed"
    must now subscribe to two spellings of one idea. If a third watcher appears,
    settle on one noun and alias the other.
  - *Request/response correlation.* Plan F introduced the first request→result
    pair on the bus: the result carries `request_id` (the publisher's own key
    when it supplied one, otherwise the request event's Core-assigned id) and
    always also `event_id`. Neither `write_request` has either, because neither
    has a result to correlate with. Any future module that answers requests
    should use exactly Plan F's rule, so a caller writes the matching logic once.
  - *Paths and identifiers.* A path on the bus is folder-relative and always
    forward-slash, whatever the host OS. Plan H kept this even though it targets
    Windows, where a backslash would have read naturally — which is the point:
    one spelling on the bus for every module. Any later module that names a file
    should do the same rather than inventing a second spelling.

- **Write down what the ctx passed to `Module.Start` means.** The choice is
  settled (see above); the interface's doc comment still does not say it, and
  `main.go` passes a process-lifetime context while the admin API passes the
  HTTP request's, so an in-process module that derives long-running work from it
  still dies when the response is written — `echomodule` does exactly that.
  `AUDIT.md` A-1 has the reproduction. Put the rule in the doc comment, because
  the next module author will read that and nothing else.

- **Name the per-module configuration variables by a rule — three modules now
  agree and nothing says so.** `modules/ai` chose `NEXUSCORE_AI_BASE_URL` /
  `NEXUSCORE_AI_MODEL`, `modules/obsidian` chose
  `NEXUSCORE_OBSIDIAN_VAULT_PATH` and `modules/notepadpp` chose
  `NEXUSCORE_NOTEPADPP_FOLDER_PATH`, i.e. `NEXUSCORE_<MODULE_ID>_<SETTING>`,
  which reads well and does not collide with `NEXUSCORE_MODULE_<NAME>_COMMAND`/
  `_ADDR` (Core's own registration variables, which are about a module rather
  than *for* it). It is now a convention with three users and no documentation,
  which is exactly the state in which the fourth module picks something else.
  One sentence in `proto/README.md` next to the spawn-time-configuration rule
  settles it.

- **Nothing restarts a module whose Start failed, and nothing notices one that
  dies later.** `StartAll` isolates the failure and Core keeps serving, but
  recovery is a manual `POST /api/v1/modules/{name}/start` — and per
  `RUNBOOK.md` §4.1 that call is itself a trap while the module is running. Both
  folder modules add a case that will actually happen: a folder on a removable
  drive or a network share goes away, health goes false, and the module never
  recovers on its own even after the folder comes back — its watch is gone. A
  supervised-restart policy deserves a plan of its own; do not bolt retry loops
  into individual modules, which is what Plans D, E, F, G and H were all
  explicitly told not to do. Keep the AI module's distinction when writing it: a
  failed completion is deliberately not retried, because it costs money and may
  not be idempotent for the caller. **Fix `AUDIT.md` A-2 in the same plan** —
  supervised restart that calls the same unguarded `Start` would wedge modules
  automatically instead of manually.

- **Pick the right module to copy — three shapes, and one of them now has two
  members.**
  - A *connector* (long-lived connection, inbound `message_received` and
    outbound `send_request`): copy `modules/telegram` for a polling integration
    or `modules/discord` for a push/socket one.
  - A *service* (something on the bus asks, the module answers): copy
    `modules/ai`. It is the pattern for request/result topics, the correlation
    rule, bounded concurrency over slow work, failure-as-an-event, and putting
    the outside dependency behind a one-method interface so the whole loop is
    testable offline.
  - A *local resource* (the module watches something on the machine and acts on
    it): copy `modules/obsidian` **or** `modules/notepadpp` — they are the same
    module, so copy whichever's nouns are closer and expect to change only
    names. It is the pattern for an event source the module does not control:
    coalescing a burst into one event, guarding against reacting to its own
    writes, validating a path that arrived in a payload before touching
    anything, writing through a temp file and a rename so a reader never sees
    half a change, and a health check that *looks* rather than remembers because
    the thing it depends on is local. And then read the first item in this
    section, because a third copy is the wrong answer.
  - `modules/ping` proves the contract and nothing else. Do not start from it.

- **What a real Notepad++ integration would take, if anyone wants tier 2.**
  Plan H deliberately stopped at a folder watcher, so the module cannot see open
  tabs, unsaved edits or the cursor. Notepad++ has no inbound network control
  API: its plugin system is DLLs communicating over Win32
  `SendMessage`/`WM_NOTIFY`. Two routes, both out of scope until someone plans
  them: a plugin DLL, which can still be written in Go via
  `go build -buildmode=c-shared`, forwarding Scintilla notifications to Core over
  gRPC or a named pipe; or external control via the same Win32 messages without
  a plugin, which is how AutoHotkey does it. Whichever is chosen, it is the
  first thing in this repo that would genuinely require `GOOS=windows` code —
  which is when the "constrain the claim, not the code" pattern above stops
  working and the module needs real build tags, a `_windows.go` file, and an
  `autotest.sh` step that self-skips off Windows. Decide that there, not before.

- **Nothing has run either folder module against its real editor.**
  `obsidiancheck` and `notepadppcheck` prove the filesystem contract, which is
  the part that can be automated; neither proves an editor's behaviour. Worth
  ten minutes each before anything depends on them: that the editor notices a
  file replaced by rename, and that its own save produces one sensible change
  event rather than a burst the debounce did not catch. For Notepad++
  specifically, check it with **simple backup enabled and disabled** — the
  backup setting changes how it saves (it renames the old file aside), which is
  exactly the sequence `mergeOp` has to fold correctly. Neither is a code change
  if they hold, and both are cheap to check.

- **A second Core on the same data has no coordination.** The self-write guard
  is per-process: it stops a module from reacting to its *own* writes. Two Cores
  — the Windows one and the Linux one, which is a stated goal — pointed at the
  same synced folder would each publish a change for the other's writes, and a
  rule that answers those would ping-pong across machines. Nothing in the design
  says which Core owns a resource. Note that Plan H narrows the *stated* scope
  of this — a Notepad++ folder is a Windows folder — without narrowing the
  problem, because a synced folder is exactly what people point editors at.

- **Nothing has used `SaveRecord`/`ListRecords` yet.** Five real modules in, the
  record half of `CoreService` is still exercised only by unit tests. Both
  folder modules had the most plausible use so far — remembering which files
  they have seen across a restart, so a folder that changed while Core was down
  could be reconciled — and deliberately did not, because reconciliation was in
  neither scope. So `module_records` remains unproven against a real consumer,
  and the first plan that needs durable module state will be the one that
  discovers whatever is wrong with it. Worth being the plan that checks it on
  purpose.

- **Split `store.Store` before widening it again.** It now carries events and
  module records, so a backend needing one must implement both, and `pgstore`'s
  compile-time assertion breaks the build until it does. `EventStore` +
  `RecordStore` composed into `Store` would make the next addition a new
  interface rather than a four-place lockstep edit. Prefer additive migrations
  and struct fields over interface changes regardless. `AUDIT.md` B-4. Note also
  that `pgstore` does not run its own migrations (`RUNBOOK.md` §8), so any new
  table is an operator step until that changes.

- **Land `module_records`' full shape with the Sync Manager.** §7 also wants
  `sync_scope` and `updated_at`, omitted so far because nothing reads them.
  Adding them later is an additive migration plus additive struct fields, so
  the `Store` interface should not need to change again — keep it that way.

- **Four consequential packages still have no tests at all:** `eventbus`,
  `module` (the `Manager`), `secrets` and `auth`. Both defects `AUDIT.md`
  section A reports live in exactly those packages, and all five module plans so
  far added tests only under their own module and their own check harness.
  `eventbus` is the most exposed of the four and Plan H raised its exposure
  again: every module depends on its delivery and its documented 64-event
  per-subscriber drop, and there are now *two* modules that can produce a burst
  larger than it — restoring a folder from backup, or a checkout, rewrites
  thousands of files. Each module coalesces per path, which does not help when
  the paths are all different. `RUNBOOK.md` §4.5 has the operator-visible shape
  of that drop; it is silent.

- **If webhook mode is ever wanted for Telegram, it is a poll-loop swap, not a
  redesign.** `bot.StartWebhook` plus an HTTP handler replaces `bot.Start`;
  everything else — secret handling, payloads, throttle, teardown — is
  unchanged. It buys latency and drops the long-poll traffic, and it costs a
  public HTTPS endpoint, which is exactly why v1 polls. Note that a token may
  have only one consumer: a registered webhook and a `getUpdates` poller
  conflict (Telegram answers `409`), so the two modes are mutually exclusive
  per bot.

## Live defects this lineage keeps stepping around

Reviewed against `RUNBOOK.md` §8 and `AUDIT.md` while merging Plan H. These are
the ones a module plan collides with; each entry says what the *actual* fix is,
because in every case there is a tempting workaround that removes a feature or
hides the symptom instead.

| Ref | What bites a module plan | The real fix | The workaround to refuse |
| --- | --- | --- | --- |
| `AUDIT.md` A-2 / `RUNBOOK.md` §4.1 | `Manager.Start` has no guard, so starting an already-running module spawns a second process, fails, marks it `failed` — while the original keeps working — and `stop` then no-ops because the status is not `running`. Only a Core restart clears it. Every module added to a live deployment meets this. | A guard in `Manager.Start` that refuses when the module is already `running`, plus making `Stop` act on the proxy's real state rather than on the recorded status. Both are small and belong in `Manager`. | Documenting "check `/api/v1/modules` first" and leaving it. That is what `RUNBOOK.md` §4.1 has to do today, and it is a manual precondition on a routine operation. |
| `AUDIT.md` B-1 / D-3 | `status: running` only means `Start` returned nil. Five modules answer `HealthCheck` truthfully and nothing asks. | Poll `HealthCheck` in `Manager`, add an `unhealthy` status, surface it in the module rail (`PLAN_C_MERGE.md` says the rail is ready). | Deleting or ignoring the `HealthCheck` RPC because "nothing uses it". It is the only thing in the system that knows the truth. |
| `AUDIT.md` B-2 | A dropped `SubscribeEvents` stream is never re-established; the inbound half of a module dies silently while health stays green. | Resubscribe-with-backoff in the shared module-side helper, so it is fixed once. | Widening each module's `HealthCheck` to cover its subscription. That converts a silent failure into a visible one without fixing it, and multiplies by the number of modules. |
| Contract gap | `SubscribeEvents` has no readiness signal; an event published just after `Start` reaches nobody. | `grpc.SendHeader` from Core's handler once the bus subscription exists, documented in `proto/module.proto`. | Sleeping after `Start`, or making every publisher republish forever. Three harnesses already republish; that is a harness affordance, not a design. |
| `RUNBOOK.md` §4.4 | `echo` is still in the default module list and republishes every event as `echo.<topic>`, doubling `memstore`'s unbounded growth — and both folder modules are event sources that can burst. | Drop `echo` from the default `NEXUSCORE_MODULES`, and bound `memstore` (a cap or a TTL). | Leaving `echo` in because it is a useful demo. It is a demo with a per-event cost in every deployment. |
| `RUNBOOK.md` §4.3 | One open dashboard tab holds `httpServer.Shutdown` for the full 10s budget, so `StopAll` runs with an expired context and modules get SIGINT instead of a graceful stop. | Shut the SSE subscribers down explicitly before/alongside `httpServer.Shutdown`, or give `StopAll` its own budget rather than the remainder of one. | Raising the shutdown timeout. It moves the cliff; it does not remove it. |
| `RUNBOOK.md` §4.2 | Module processes are orphaned on `kill -9` and on a failed HTTP bind (that path returns before `StopAll`). On Windows there is no SIGTERM, so anything but Ctrl+C is that case. | Make the bind-failure path run `StopAll` before returning, and give spawned modules a job object on Windows / process group on Linux so the OS reaps them. | Telling operators to `pgrep` and kill leftovers, which `RUNBOOK.md` §10 currently has to. |
| `AUDIT.md` B-3 | Startup is serial and precedes the listener, so several slow modules delay the port opening by 15s each. Adding modules makes this worse, and this lineage keeps adding modules. | Start modules concurrently, or open the listener first and let `StartAll` run behind it. | Trimming the dial timeout. It trades one failure mode for another. |
| Doc bug | `config.Config.DatabaseURL`'s comment still claims Core refuses to start when it is set. `pgstore` has been wired in since Plan B. | Delete the sentence. | — |
