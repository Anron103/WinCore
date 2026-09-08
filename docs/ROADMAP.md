# ROADMAP — what the next plan should act on

Forward-looking notes only: the decisions that are settled and must not be
re-litigated, and the work that is worth doing next. Nothing here is a
description of how the system behaves today — that is `OPERATIONS.md` — and
nothing here is a defect report, which is `KNOWN_BUGS.md`.

> **Where everything lives:** [README.md](README.md) has the index of all ten
> documents. It is the only copy — a nav table repeated in every file drifts,
> and these five had already stopped listing `FIXING.md`, `FIXED_BUGS.md` and
> `MANUAL_TESTS.md`.

> **Before you decide this file is bloated and cut it: that has been measured
> twice, and both assumptions were wrong.**
>
> The first was "ROADMAP duplicates `KNOWN_BUGS.md`'s worklist". It does not.
> Its "Act on these" sections cite **five** KB numbers in total — KB-1, KB-2,
> KB-3, KB-8, KB-9 — and three of those were already closed. The other ~875
> lines are forward-looking design work with **no register entry at all**.
> Deleting on the redundancy assumption would have destroyed the only copy.
>
> The second was "seven repeated headings should be collapsed". They are not
> repeated at the same level: each sits under its own `# Part N`, so the nesting
> was already right. What was actually wrong was that `## Act on these` carried
> no part name, which made an outline view useless — fixed by renaming, in 14
> lines.
>
> **This file is long because there are eight plans and eighty real items, not
> because it is badly structured.** Length was never the defect. If you are here
> to shorten it, measure what cites what first.

Merged from `PLAN_BDEFGH_MERGE.md` (the module/gRPC lineage: Plans B, D, E, F,
G, H), `PLAN_C_MERGE.md` (the web dashboard, which is independent of that
lineage), `PLAN_I_MERGE.md` (the rule engine), `PLAN_J_MERGE.md` (the
scheduler), `PLAN_K_MERGE.md` (the task manager), `PLAN_L_MERGE.md` (the
cluster manager scaffolding), `PLAN_M_MERGE.md` (the Sync Manager) and
`PLAN_N_MERGE.md` (the workflow engine). All eight are kept in
[`history/`](history/). The lineage file's live-defect table is
not repeated here — it is `KNOWN_BUGS.md`.

## Plan A – Plan N

A plan letter is load-bearing vocabulary: it is how the code comments, the
check harnesses, the shell suites and these documents all refer to a body of
work — 358 times across the tree. Half of the letters had no defining heading
anywhere, so a reader who hit "Plan H" in a comment had nowhere to resolve it.
This table is that place. The part column is where the plan's design notes live
in this file; Plan A predates the parts and has none.

| Plan | What it added | Design notes |
| --- | --- | --- |
| A | Core admin essentials — the admin HTTP surface and storage | — |
| B | gRPC module contract + `grpcmodule.Proxy` | Part 1 |
| C | Web admin dashboard | Part 2 |
| D | Discord module | Part 1 |
| E | Telegram module | Part 1 |
| F | AI module | Part 1 |
| G | Obsidian module | Part 1 |
| H | Notepad++ module | Part 1 |
| I | Rule engine | Part 3 |
| J | Scheduler | Part 4 |
| K | Task manager | Part 5 |
| L | Cluster manager scaffolding | Part 6 |
| M | Sync manager | Part 7 |
| N | Workflow engine | Part 8 |

> **Read `KNOWN_BUGS.md` first if you want the worklist.** That file is
> executable — `core/cmd/defectcheck` provokes every entry and asserts it still
> behaves as written, so it cannot rot. This file is the *reasoning* behind what
> each plan decided and what it left, which nothing can execute and which
> therefore needs reading with a date in mind. Where the two disagree,
> KNOWN_BUGS is right.

## Items below that are already done

Verified against the tree, not remembered. Do not start any of these:

| Part | Item | Why it is done |
| --- | --- | --- |
| 1 | "Three modules wait to be asked, and nothing can ask them" | The rule engine plus `GET/POST/PUT/DELETE /api/v1/rules` — [KB-1](FIXED_BUGS.md#kb-1) |
| 1 | "Make module status an observation, not a memory" | Health polling — [KB-3](FIXED_BUGS.md#kb-3) |
| 3 | "The engine has no CRUD surface" | The routes exist; `core/internal/api/rules.go` |
| 3 | "Spend controls are overdue" | Rate limit and total ceiling — [KB-2](FIXED_BUGS.md#kb-2) |

Two more have moved rather than closed:

- Part 1's **"four consequential packages have no tests at all: `eventbus`,
  `module`, `secrets`, `auth`"** is now one package. `eventbus`, `secrets` and
  `auth` have tests; **`module` (the `Manager`) still does not.**
- Part 1's **"a second Core on the same data has no coordination"** is half
  answered. Process-level coordination exists — a second Core running the same
  configuration is refused at boot ([KB-46](KNOWN_BUGS.md#kb-46)). *Resource*
  ownership is untouched: two Cores pointed at one synced folder still both
  publish for each other's writes.

## If you only do five things

In the order that gets the most working system soonest. Each links to its full
entry in `KNOWN_BUGS.md`, where the real fix, **where that fix fails**, and the
workaround-to-refuse are written out:

1. **Extract the shared module package** (**KB-20**). It is now the blocker for
   two other entries, not just a tidiness argument: KB-10 (resubscribe) and
   KB-11's module half both want to be written once in it, and writing them six
   times instead is how they drift.
2. **Supervised restart** (**KB-15**). Both its prerequisites are now in place —
   KB-3 makes "dead" answerable and KB-4's guard means automatic restart will
   no longer automate the wedge. It is a policy question and deserves a plan.
3. **Decide the webhook auth question** (**KB-12**). Deliberately left open: it
   is a security decision, and with KB-1 fixed it is now the difference between
   "an outside service can trigger automation" and "only an admin-token holder
   can".
4. **Settle folder ownership** (**KB-9**). The obsidian↔notepadpp loop is now
   *writable* through the rules API, and the engine's chain bound cannot catch
   it because the chain leaves the engine on every pass.
5. **Report token usage from the AI module** (**KB-28**). It is what turns
   KB-2's action limits into a budget denominated in money rather than in
   requests.

> **The prose documents have no test, and that is now a known failure mode
> rather than a theory.** `KNOWN_BUGS.md` is accurate because `defectcheck`
> executes it. `OPERATIONS.md` is not executed, and by the Plan K sweep it
> denied the existence of a rules API that had shipped three plans earlier,
> called `memstore` unbounded after **KB-5** bounded it, and described a boot
> failure that does not happen (**KB-30**). Nothing caught any of it, because
> nothing could. `defectcheck` now reads `OPERATIONS.md` and
> `core/internal/api/server.go` and fails if they disagree — that is one claim
> of many, and the pattern is the thing worth extending: **when a plan changes
> a behaviour a prose document asserts, the assertion belongs in
> `defectcheck`.** A merge step that greps the prose for what the plan changed
> is the cheap half; a check that fails the build is the half that lasts.

> **And one that is not a KB entry, because it is not a defect — it is the same
> omission three times.** Rules, schedules and tasks each ship without an admin
> surface; rules got one in Plan I, and the other two have none. Tasks are the
> worst of the three, because a task is *written by a module* and can only be
> read, so with `memstore` there is no way to see one at all. One plan closes
> both: `GET/POST/PUT/DELETE /api/v1/schedules` and
> `GET /api/v1/tasks?module_id=&status=`, sharing the same `Server` field, the
> same `Config` field, the same `main.go` wiring and the same
> 503-with-instructions pattern. Parts 4 and 5 have the details.

---

# Part 1 — the module and gRPC lineage (Plans B, D, E, F, G, H)

## Resolved — Part 1, do not re-litigate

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

## Act on these — Part 1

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
  three.** *(Part 3: Plan I built option 1 below — a rule can now publish into a
  module's namespace, and the scope check is untouched. What is left is that
  nothing can write a rule at runtime. Read this paragraph for the reasoning,
  then Part 3 and `KNOWN_BUGS.md` KB-1 for the current state.)*
  `coreservice.PublishEvent` enforces that a module may only publish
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

---

# Part 2 — the web dashboard (Plan C)

Plan C is independent of the module lineage: the dashboard is built against the
API contract, not against any module.

- **The dashboard is built against the API contract, not against any module.**
  Plans D, E, F, G and H all confirmed this: none of the Discord, Telegram, AI,
  Obsidian or Notepad++ modules needed a dashboard change at all — each appears
  in the module rail and its events in the stream, unmodified. Part H is done
  and cost the dashboard nothing; keep it that way for whatever comes next, and
  don't special-case modules in the UI.

- **The module rail is ready for a status the Core doesn't yet report.** It
  already handles all four statuses, but `failed` was effectively unreachable
  until Plan D's review made Core survive a module that fails to start. If a
  later plan adds health polling and a fifth "unhealthy" status
  (`PLAN_BDEFGH_MERGE.md` argues it should, now that five modules answer it and
  three of them — AI, Obsidian and Notepad++ — visibly flip while still
  running), the rail is where it surfaces — check `ModuleRail` renders an
  unknown status legibly rather than blank.

- **The event stream is where a request/result pair would be read.** Plan F's AI
  module publishes `module.ai.completion_result` events whose payload is JSON
  carrying a possibly long `completion` string. The stream view's best-effort
  base64 decode renders them, but nothing pretty-prints or wraps them. If the
  dashboard ever grows a per-topic renderer, that pair is the first useful case.

- **Keep the HTTP/SSE contract stable and additive.** `web/src/api/client.js` is
  the single place the shapes live. Adding fields is safe; renaming or removing a
  field breaks the dashboard silently. If a route's shape must change, change it
  there in the same commit.

- **Leave the widened CORS alone.** If a later deployment serves the static build
  from the Core's own origin, the Plan C CORS widening (Authorization +
  PUT/DELETE) becomes moot for that deployment but harms nothing — keep it so a
  separately-hosted dashboard still works.

- **Carry the keyring-list caveat forward.** The secrets list only shows keys
  written through the API; out-of-band keyring entries won't appear. It's
  documented in `web/README.md` — keep that note wherever secrets UI evolves so
  it isn't mistaken for a bug.

---

# Part 3 — the rule engine (Plan I)

Plan I is the first Core component that *acts* rather than observes. It blocks
Part N (the workflow engine), and most of what follows is addressed to it.

## Resolved — Part 3, do not re-litigate

- **The engine sits on top of the bus, and the bus was not changed to
  accommodate it.** One function was exported (`eventbus.Matches`, previously
  the private `matches`) so that rules match topics with the *same* matcher
  delivery uses instead of a second copy that can drift. `Bus`, `Event`,
  `Subscribe` and `Publish` are untouched. Keep it that way: if a later plan
  wants another topic condition, it belongs in `rules.Rule.Match`, not in the
  bus. There is one topic matcher in the Core and there should never be a
  second.

- **Not blocking `Publish` is structural, not a promise.** The engine is an
  ordinary subscriber draining its own channel on its own goroutine, so
  `Publish` drops for it exactly as it does for a slow SSE client, and the
  engine may safely do slow work inline. `rulescheck` holds the engine inside
  an action that never returns and then publishes 6096 events in ~4 ms. Do not
  "improve" this by having the engine evaluate inside `Publish`; that trades
  the whole design for a latency figure nobody asked for.

- **Rule persistence is its own interface, and that was the right call.**
  `rules.Store` (Create/List/Update/Delete) is separate from `store.Store`,
  satisfied by `memstore.Store` and `pgstore.Store` as a second interface on
  the same type. `store.Store` was not widened a third time. `KNOWN_BUGS.md`
  **KB-19** asks for exactly this shape; Plan I is the worked example to copy
  when splitting it.

- **The reload mechanism is settled: explicit `Reload()`, with an optional
  poll.** The plan left the choice open. `Engine.Reload(ctx)` re-reads and swaps
  the rule set atomically and is what a rules API should call after every
  write; `Config.ReloadInterval` (`NEXUSCORE_RULES_RELOAD_INTERVAL`) additionally
  polls, for deployments where rules are written straight into Postgres with
  nothing in-process to call it. Do not replace the explicit call with a poll —
  a poll alone gives every rule change a staleness window nobody can shorten.

- **Chaining is allowed and bounded at 3 hops.** A rule-produced event may
  match further rules; the engine tracks depth per published event id and
  ignores anything at the limit. It exists because the easiest rule to write
  (`*` → republish) is an infinite loop, and because chaining is the feature
  Part N is built on. The depth lives in the engine, not on `eventbus.Event` —
  putting a rules concern in the type every module and the HTTP API share would
  be a wire-visible change for a problem that is entirely internal.

- **A rule action carries the payload through unchanged.** The publish action
  changes the topic and the source, never the body, because the point is to put
  an existing payload in front of a different consumer and that consumer
  expects the shape its own topic documents. Any later action that *transforms*
  a payload is a new action kind, not a change to this one.

## Act on these — Part 3

- **The engine has no CRUD surface, and that is now the single highest-value
  change in the repo.** `KNOWN_BUGS.md` **KB-1** went from "nothing can trigger
  a module" to "a rule can, and nothing can write a rule". The only way to get
  a rule in front of a running Core is `INSERT` into the `rules` table, which
  also means `memstore` deployments can never have one. `GET/POST/PUT/DELETE
  /api/v1/rules` behind the admin token, calling `Engine.Reload()` after each
  write, closes it — the engine already exposes `Reload` for precisely this and
  nothing calls it. Three things to get right when you do it:
  - `main.go` currently constructs the engine and never keeps the handle
    (`defer engine.Close()` only). The API needs it, so it has to be passed to
    `api.New` — an additive parameter alongside the store and the manager.
  - Validation already exists (`Rule.Validate`, enforced by both stores). A
    `400` should be that error, not a second copy of the rules.
  - Rules are the first admin resource where the *body* is interesting. Keep it
    the JSON shape of `rules.Rule`, which already has tags.

- **Spend controls are overdue, not hypothetical (KB-2).** One row pointing
  `module.notepadpp.file_changed` at `module.ai.completion_request` is a working
  unbounded spend path, and a folder restore is thousands of events. The
  chain-depth bound does not help — those are distinct depth-0 events. The
  limit belongs on whatever gains the ability to publish requests, which is now
  a real component with a real name: a per-source rate limit and a spend
  ceiling on the rule engine, with a documented behaviour when it trips.
  **Do it in the same plan as the CRUD surface**, because that is the plan that
  makes the path reachable by anyone who is not editing SQL.

- **`NEXUSCORE_RULES_ENABLED` defaults to off, and should stay off until KB-2
  is done.** It is a speed bump, not a control — it says "an operator turned
  this on deliberately", nothing more. Once there is a rate limit and a spend
  ceiling, revisit whether the default should flip; before that, leaving it off
  is the only thing standing between a fresh install and an unbounded trigger
  path.

- **The two-watchers loop (KB-9) is now writable.** A rule answering
  `module.obsidian.note_changed` with a `module.notepadpp.write_request` and a
  rule doing the reverse is an unbounded write loop across two modules, and the
  engine's chain bound cannot stop it: the chain leaves the engine on every pass
  (engine → module → filesystem → module → engine), so each `note_changed`
  arrives as a fresh depth-0 event. This was a hypothetical in Plan H's notes.
  It is a thing someone can now do with two `INSERT`s. Settle folder ownership,
  or refuse overlapping roots at startup, before the rules API ships.

- **Decide what "who is allowed to ask" means before Part N.** KB-1 argued that
  an orchestration component is the only fix that answers that question rather
  than dodging it. Plan I answers half: a rule says *what* may be published, and
  an operator says which rules exist. It has no notion of an author, a tenant,
  a budget or a time window. Part N will want at least the last of those — the
  plan's own Scope named a time window as an example condition and the Expected
  result's "at minimum" list did not include it, so it was deliberately left
  out. Adding it is one field on `Rule`, one clause in `Match`, one column, and
  one line in each store; do it there rather than inventing a second condition
  mechanism.

- **Two rules matching one event both fire, in store order, and nothing says
  which won.** That is fine for routing and wrong for a workflow: Part N will
  need ordering, and probably a "stop after first match" mode. Both are
  additive (`Rule.Priority`, an engine-level flag) and neither should be
  retrofitted as a special case of the action.

- **There is no way to see what the engine did without reading logs.**
  `Engine.Stats()` returns two counters and nothing exposes them. Every
  rule-published event is in the store with `"source":"rules"`, which is the
  honest audit trail today, but "which rule fired" is only in a Debug log line.
  A `rule_id` on the follow-on event would make the trail complete — note it
  cannot go on `eventbus.Event` without widening the shared type, so it is a
  payload-envelope decision, and this package deliberately does not wrap
  payloads. Worth settling with the CRUD surface, when rules have ids anyone
  has seen.

- **The engine falls behind silently, like everything else on this bus
  (KB-8).** It does its `Store` write and its notify callback inline on the
  evaluation goroutine, so a slow store means dropped events — dropped by the
  bus, with no counter and no log line, exactly as documented for every other
  subscriber. That is deliberate (the alternative is blocking `Publish`) and it
  is one more reason KB-8's "make the drop observable" matters: the rule engine
  is the first subscriber whose dropped event means an action did not happen.

- **The `notify` action has no user.** It calls a `NotifyFunc` the Core does not
  configure, so today it logs a warning and does nothing. It exists because the
  plan named "which module name to notify" as an action, and it is the seam for
  routing to a module by *name* rather than by topic — which is what a workflow
  step is. Part N should either use it or delete it; leaving a documented action
  kind that does nothing is worse than either.

- **`memstore` loses rules, and rules are configuration, not history.** That is
  the memstore bargain and it should not be special-cased, but it does mean the
  rule engine is a Postgres feature in practice. Say so wherever rules get a UI.

- **Nothing has run a rule against a real Core in this repo's CI.**
  `rulescheck` proves the engine against the real bus and store in one process;
  `TESTING.md` §14 is the manual procedure for a real Core, and it needs
  Postgres. The missing link is the same one KB-1 describes: with an API, the
  whole path becomes testable in `smoke-test.sh` with no database at all
  (create a rule, POST a webhook, assert two events). Add that step in the same
  plan.

---

# Part 4 — the scheduler (Plan J)

Plan J is the one event source that is not downstream of something arriving: a
clock. It blocks nothing directly, but Part N (the chained
rule/schedule/workflow demo) wants it, and most of what follows is addressed to
it.

## Resolved — Part 4, do not re-litigate

- **Cron, not a fixed-interval ticker. The plan left this open; it is now
  closed.** The deciding argument is the plan's own Scope — *"publish a summary
  event every morning at a fixed time"* — which an interval cannot express: 24h
  from process start means 07:00 only until the first restart, after which the
  schedule silently moves to whenever the Core came back up. `@every 90m` gives
  the interval case back for free, so the choice was never symmetric. Do not
  "simplify" this back to a ticker; the wall-clock case is the one the feature
  exists for.

- **`robfig/cron/v3` is a deliberate dependency, and it is the right kind.** It
  has zero third-party dependencies of its own, so it adds one line to
  `core/go.mod` and nothing transitively. The invariant this repo actually
  holds is that **pgstore's driver** stays out of the base Core
  (`docs/ARCHITECTURE.md`, "About pgstore"), not that Core has no dependencies
  — it already carries gRPC and go-keyring. A hand-rolled parser was considered
  and rejected: DST and month-end are where cron parsers are subtly wrong, and
  being subtly wrong about "did the nightly job run" is the worst failure this
  component has.

- **Five fields, not six. No seconds column.** Adding one silently changes what
  every five-field expression means, and `@every 30s` covers sub-minute
  triggers without that ambiguity. If a later plan wants seconds, it is a new
  dialect and therefore a migration, not a parser flag.

- **The topic is derived from the name, not stored.** `scheduler.<name>.fired`
  is computed by `TopicFor`. The plan lists "a topic to publish on firing"
  among the minimum fields *and* states the convention; those are one
  requirement, and deriving it is what makes the convention a convention rather
  than a default someone can opt out of. The consequence is that the name is
  load-bearing and validated exactly the way a module id is (**KB-18**):
  lowercase letters, digits and hyphens. Do not add a free-form topic column
  later — two schedules able to contend for one topic is the thing this
  prevents.

- **A schedule has no action, no condition and no operator-supplied payload.**
  Its entire effect is one event; what happens next is a rule's business or a
  module's own subscription. That is the plan's constraint and it is also what
  keeps the scheduler from becoming a second, weaker orchestrator beside the
  rule engine. A trigger that could also carry arbitrary content is two
  features, and the second belongs to whatever reacts to the event.

- **Persistence is its own interface, copied from `rules.Store` deliberately.**
  `scheduler.Store` (`Create/List/Update/DeleteSchedule`) is separate from both
  `store.Store` and `rules.Store`, satisfied by `memstore.Store` and
  `pgstore.Store` as a third interface on the same type. `store.Store` was not
  widened a fourth time. **KB-19** asks for this shape; Plan I was the worked
  example and Plan J is the confirmation that it composes.

- **Reload restarts one timer, not all of them.** `Reload` diffs the stored set
  against the running one on (name, expression) and leaves an unchanged
  schedule's cron entry alone. Rebuilding everything would be *correct* and
  would also reset every schedule's phase — a daily schedule reloaded at 06:59
  waits another 24 hours, and a Core that reloads on every write would have
  daily schedules that never fire at all. `schedulercheck`'s `reload` check
  asserts the untouched schedule's exact next firing time survives.

- **An `@every` below one second is refused, not rounded.** The cron library
  silently rounds sub-second intervals up, so `@every 100ms` would parse
  cleanly and then fire ten times slower than it reads. Refusing it is the same
  call this system makes for `NEXUSCORE_RULES_ENABLED=yes`.

- **Off by default, but not for the rule engine's reason.** A schedule can only
  publish into `scheduler.<its name>.fired`, which nothing acts on until a rule
  says so — the capability is not what needs an operator's consent.
  `NEXUSCORE_SCHEDULER_ENABLED` is off because switching it on against a
  database without `0004_schedules.sql` is a boot failure, and an upgrade
  should not break a running Core by default. When migrations stop being manual
  (**KB-16**), revisit the default — the argument for keeping it off goes away
  with the reason.

## Act on these — Part 4

- **The scheduler has no CRUD surface, and it is now the *second* component
  with a `Reload` nothing calls.** With `memstore` there is no way to get a
  schedule in front of a running Core at all; with `pgstore` it is an `INSERT`.
  This is KB-1's shape repeating, and the fix is the one Plan I already worked
  out — `GET/POST/PUT/DELETE /api/v1/schedules` behind the admin token, calling
  `Scheduler.Reload()` after each write. Two things that differ from the rules
  API:
  - `main.go` constructs the Scheduler and keeps no handle (`defer
    sched.Stop()` only), exactly as it did for the engine before the rules API.
    The handle has to reach `api.New`.
  - **`GET` should return `Scheduler.Entries()`, not just the stored rows.**
    Rules have no equivalent: "when does this next fire" is derived state that
    only the running process knows, and it is the first question anyone asks. A
    schedules API that returns rows and not next-firing times answers the less
    useful half. `Entries()` exists and nothing calls it.

- **Decide the misfire policy before anyone depends on a schedule.** A Core
  that is down at 07:00 simply misses that day's firing — there is no catch-up,
  no "run it late", and no record that it was missed. That is a defensible v1
  and it is also a decision nobody has made explicitly, which is the dangerous
  kind. The options are the usual three (skip, run-once-on-startup, run-every-
  missed) and they are not equivalent for a summary job versus a cleanup job.
  Whatever is chosen, it belongs on the `Schedule`, not in the Scheduler.

- **A schedule plus a rule is an unattended recurring spend path (KB-2's next
  chapter).** `scheduler.nightly.fired` → `module.ai.completion_request` is two
  rows and costs money every night with nobody watching. The rule engine's
  limits *do* apply — the fired event goes through the engine like any other —
  which is worth knowing, but note the interaction: `MaxActionsTotal` is a
  **process-lifetime** ceiling, so a long-running Core with a daily schedule
  will hit it eventually and then stop firing with only a log line to say so.
  A ceiling that is correct for a burst is wrong for a heartbeat. Either make
  it a rolling window or exempt scheduler-sourced events and bound them
  separately.

- **Nothing bounds overlapping firings, and the Scheduler is the wrong place to
  fix it.** cron starts each job on its own goroutine and does not skip a
  firing because the previous one is still running. For the Scheduler itself
  that is fine — publishing is microseconds — but the *consumer* has no such
  guarantee: `@every 1m` pointed at a five-minute AI completion is five
  overlapping requests by minute five. The bound belongs on whatever does the
  work, which today means the rule engine's rate limit, and it should be stated
  wherever schedules get a UI.

- **DST is handled by the library, and nobody has decided whether that is what
  this system wants.** With `Config.Location` set to a zone that observes
  daylight saving, a schedule at 02:30 does not fire on the spring-forward day
  and fires once on the fall-back day. That is `robfig/cron`'s behaviour, not a
  choice made here. It is almost certainly right for a summary and wrong for a
  billing job. Write it down before someone finds out in March.

- **The timezone is process-wide, with `CRON_TZ=` as the per-schedule escape
  hatch.** `NEXUSCORE_SCHEDULER_TIMEZONE` sets one zone for the whole Core and a
  single schedule overrides it inline. That is right for one operator and wrong
  the moment schedules have owners: a zone belongs on the row, not in the
  expression, once "whose morning is this" has more than one answer. It is one
  column and one `cron.WithLocation` per entry when that day comes.

- **`memstore` loses schedules, and that is sharper than losing rules.** A rule
  that vanishes on restart means automation stops; a schedule that vanishes on
  restart means a Core running `memstore` can never fire anything, ever,
  because the store is empty at every boot and there is no API to fill it. Say
  so wherever schedules get a UI, and treat "schedules are a Postgres feature"
  as the honest description rather than a caveat.

- **Part N gets the composition for free, and should not reinvent it.**
  `schedulercheck`'s `rule-answers` check drives schedule → rule → module
  request end to end on the real bus. A time trigger is a workflow trigger, and
  the seam is already the topic convention: a workflow that wants to start at
  07:00 subscribes to `scheduler.<name>.fired` rather than growing its own
  clock. The open question Plan I raised — *who is allowed to ask* — is
  unchanged and now has a second asker.

- **Neither the dashboard nor `smoke-test.sh` knows schedules exist.** The web
  UI has no schedules view, and the HTTP smoke test cannot reach a schedule
  because there is no route. Both close in the same plan as the CRUD surface,
  and the smoke test is the cheaper win: create a schedule on `@every 1s`,
  assert an event on `scheduler.<name>.fired` appears in `GET /api/v1/events`
  within two seconds, with no database at all. That is the first end-to-end
  proof of Plan J against a *running* Core, which is the gap `schedulercheck`
  cannot close on its own.

---

# Part 5 — the task manager (Plan K)

Plan K is the record of work *in progress*: the interval between the event that
starts a slow job and the event that finishes it, which no other record here can
express. It blocks nothing. What it changes for everyone else is that
`proto/module.proto` has now taken its first additive change with five real
consumers already built against it.

## Resolved — Part 5, do not re-litigate

- **One RPC, and an empty `task_id` means "open".** The plan asks for a single
  `ReportTaskStatus` *and* a Store with both `CreateTask` and
  `UpdateTaskStatus`, so the module needs some way to get an id; Core assigning
  it on the first report and returning it is the only shape that satisfies
  both. Do not add a `CreateTask` RPC beside it — the second RPC exists to let a
  module choose its own id, and a caller-chosen id is what `rules`, `schedules`
  and `module_records` all already refuse, for the reason `api/rules.go` states:
  two callers that both pick `"job-1"` produce one record that disagrees with
  itself.

- **`TASK_STATUS_UNSPECIFIED` is refused, not defaulted.** It is proto3's zero
  value, so it is precisely what a caller sends by forgetting the field.
  Defaulting it to `pending` would turn an omission into a claim about the job.
  Same call the scheduler makes for a sub-second `@every`, and `config` for
  `NEXUSCORE_RULES_ENABLED=yes`.

- **A task-scope violation is `NotFound`, not `PermissionDenied`.** A
  `PermissionDenied` would confirm the id exists and belongs to someone else,
  which is itself a fact about tasks outside the caller's namespace. From the
  module's side "someone else's" and "nobody's" are the same answer, and the
  handler gives the same answer to both. The vagueness is the feature.

- **The four statuses are a closed set, and terminal is not locked.** A module
  that could invent a status makes "how many jobs are stuck" unanswerable
  without knowing every module's private vocabulary. But a task that reached
  `failed` may go back to `running`: a module retrying in place is describing
  something real, and refusing it would only push the module into inventing a
  second task — the same loss by another route.

- **No payload, no result, no progress percentage.** A result belongs on the bus
  or in `module_records`; a percentage is a second reporting vocabulary that only
  some jobs can supply. This is the plan's constraint and the only thing keeping
  `tasks` from becoming a second, weaker record store. `0005_tasks.sql` says so
  too, because the boundary is cheaper to hold in the schema than in review.

- **There is no `NEXUSCORE_TASKS_ENABLED`, and not for the rule engine's or the
  scheduler's reason.** The engine is off because it can publish anywhere; the
  scheduler is off because enabling it against a database missing
  `0004_schedules.sql` fails at boot. Neither applies: a task record causes
  nothing to happen, and nothing loads tasks at startup, so a Core without
  `0005_tasks.sql` boots and serves and the missing table surfaces on the first
  module that reports, to that module only. Opt-in is the *module's*. Adding an
  operator switch later would make a module's own opt-in contingent on someone
  else's, which is not what the plan means by opt-in.

- **`tasks.Store` is a fourth interface on one type, not a fifth method on
  `store.Store`.** KB-19 asks for this shape; Plan I was the worked example,
  Plan J the confirmation, this is the third instance. Do not widen
  `store.Store`.

- **`ListTasks` returns newest first; `ListRules` and `ListSchedules` return
  oldest first.** Not an inconsistency. Those list configuration, read whole;
  this lists history, where the recent end is what anybody is asking about. It
  sorts by `updated_at` rather than `created_at` for the same reason: a task
  changes after it is written, which is exactly what distinguishes it from an
  event.

## Act on these — Part 5

- **`modules/ai` should be the first real caller, and it is a small change.**
  The AI module already has the two moments a task needs — it receives
  `module.ai.completion_request` and publishes `module.ai.completion_result` —
  so reporting is `running` at the first and `done`/`failed` at the second, with
  the provider's error text going into the field that already exists for it.
  Until something does this, `taskcheck`'s caller is the only thing that has
  ever exercised the RPC, and "a module reports task status from its own
  process" remains unproven. Do this before building anything on top of tasks.

- **This is now the *third* component with no admin surface, and the argument
  has stopped being about any one of them.** Rules got theirs in Plan I only
  after KB-1; schedules still have none; tasks have none and are worse off than
  either — a rule and a schedule are at least *writable* by `INSERT`, whereas a
  task is written by a module and can only be read, so with `memstore` there is
  no way to see one at all. `GET /api/v1/tasks?module_id=&status=` behind the
  admin token is the whole fix, and `tasks.Filter` already has exactly the
  parameters it needs. Doing it in the same plan as the schedules API is less
  work than doing either alone: same `Server` field, same `Config` field, same
  `main.go` wiring, same 503-with-instructions pattern `rulesUnavailable`
  established.

- **Nothing reaps a task, and a task nobody reaps is a lie with a timestamp.** A
  module that dies mid-job leaves its task `running` for ever. That is
  defensible as a v1 — it is also the exact failure the feature was built to
  make visible, arriving through the back door. The three usual answers (a
  per-task deadline, a sweeper marking anything stale after N minutes, or tying
  task liveness to the owning module's health) are not equivalent: the third is
  the only one that can tell "the module died" from "the job is slow", and Core
  already polls module health (KB-3), so the information is there. Whatever is
  chosen, `updated_at` is the column it hangs off, which is why the index is on
  it.

- **A task transition publishes nothing, so nothing can react to one.** Every
  other state change in this system reaches the bus; this one does not. Right
  for now — an event per status change is four events per job on a chatty
  module, and the bus drops for a slow subscriber (KB-8) — but it means a rule
  cannot say "when an AI job fails, tell me on Telegram", which is the first
  thing anyone will want. If it is added, publish on the *terminal* transitions
  only (`tasks.<module>.failed` is the one worth having), and note that this
  makes the task manager a second event source beside the scheduler, with §4b's
  namespace question attached: `tasks.*` would be a Core-owned topic space and
  should be named as one.

- **The memstore cap can grow without bound, on purpose, and somebody should be
  told when it does.** `DefaultMaxTasks` evicts finished tasks only, because a
  bound that dropped a running task would discard the one record worth keeping.
  The consequence is that 10,000 stuck jobs is unbounded memory that looks like
  a leak. It is the honest symptom of a module that stopped reporting
  completion — but nothing surfaces it. `memstore.Evicted()` is the precedent: a
  counter, and a log line the first time the live set exceeds the cap. This
  closes at the same time as reaping, and the two together are one plan.

- **The proto's additive-only rule has now been exercised, and what it proved is
  narrower than it looks.** One new RPC, one enum and three messages went in
  with no change to any existing field, and all five modules kept working
  untouched — the compatibility claim `proto/module.proto` and
  `proto/README.md` make, now demonstrated rather than asserted. What it did
  *not* prove is that adding a **field to an existing message** is safe in
  practice, because nothing did that. Expect the next contract change to be that
  shape, and note it is the one where a stale generated stub in a module's own
  module graph stops being theoretical.

- **Regenerating the stubs is still a manual step with an unpinned toolchain.**
  `proto/README.md` names the versions and nothing enforces them: this
  regeneration produced a one-line diff in the version header purely because
  protoc reports the same release two ways. Harmless here, and the shape of a
  real problem — a regeneration by someone with a different `protoc-gen-go`
  would produce a large diff that reviews as noise and hides a real change
  inside it. A `make proto` target pinning both plugins with `go run`, or a CI
  check that regeneration is a no-op, closes it.

- **A task is operational metadata Core understands, which makes it the first
  thing the Sync Manager should probably *not* replicate.** `module_records` and
  events are node-scoped data with a design for syncing (§7); a task is a
  statement about work happening on *this* node's process right now, and a
  replicated `running` task from a node that is down is worse than no record.
  Write this down before the Sync Manager exists, not after — it is one sentence
  now and an argument later.

---

# Part 6 — the cluster manager scaffolding (Plan L)

Plan L blocks Part M (the Sync Manager), and Part M is the plan every line of
this part is addressed to. Plan L depends on nothing and deliberately *does*
nothing: no node behaves differently for having a role. That is why it merged on
its own — the membership vocabulary exists, with tests, before the first thing
that has to agree with it across a network.

## Resolved — Part 6, do not re-litigate

- **Three roles, and "unknown" is not a fourth.** `client-only`, `server`,
  `server+aggregate` are a closed set for the reason `tasks.Status` is: a node
  that could invent a role makes "which machine holds the shared state"
  answerable only by someone who knows every node's private vocabulary. A peer
  whose role has not been learned carries the **zero value**, which `Valid()`
  rejects — that is "nobody has asked", not a role. `RoleUnknown` would make the
  not-yet-known case indistinguishable from a configured one, which is the
  confusion the zero value avoids.

- **A role changes by restart, and there is no mechanism to change one at
  runtime — not now and not later.** This is the project's decision that
  multi-node behaviour is config-driven rather than negotiated, and the
  consequences are why it is worth keeping: no renegotiation to race with, no
  split brain, no state machine that can disagree with the operator. `Manager`
  is immutable after `New` and carries no mutator at all; `clustercheck` asserts
  that on the method set, so a later "small" convenience cannot arrive without
  this argument being had first.

- **The default is `client-only`, the least privileged of the three.** A wrong
  default that silently believes it is a server is one whose absence other nodes
  notice much later, as data nobody kept. A machine that should serve says so.

- **Case and surrounding whitespace are tolerated; synonyms are not.**
  `NEXUSCORE_ROLE=" Server "` is typing, not meaning. `aggregate` and `primary`
  are refused, because a second name for a role is a second vocabulary.

- **An unrecognized role is a boot failure naming the variable and listing the
  three values — never a fallback to the default.** The failure that prevents is
  quieter than a bad time zone: a typo that demotes a server to a client
  produces a Core that works perfectly and keeps nothing. The role is resolved
  to a typed `cluster.Role` inside `config.Load`, the same place and for the
  same reason `NEXUSCORE_SCHEDULER_TIMEZONE` is resolved to a `*time.Location`.

- **`NEXUSCORE_PEERS` splits like `NEXUSCORE_CORS_ORIGINS` but refuses a
  repeated address, like `NEXUSCORE_MODULES` does.** Not inconsistent: trimming
  and dropping blanks makes `"a, b,"` and `"a,b"` the same list, while a
  duplicate is always a typo or a bad paste — deduplicating hides the mistake,
  keeping both has Part M open two connections to one node and count it twice.

- **A peer address is not validated for shape.** Whether it is `host:port` for
  gRPC, a URL, or something else is the transport question Part M answers;
  validating now would presume that answer. What is validated is what is
  knowable today: non-empty, unique.

- **`Node.ID` exists beside `Node.Addr` although they are equal in every record
  this part can produce, and `Node.LastSeen` exists before anything can set it.**
  Identity comes out of a handshake and there is none yet, so the address is the
  only identity there is — but a node that moves address is the same node, and a
  list keyed by address cannot say so. The peer record's shape is what Part M
  gets written against; a field that appears together with the networking is a
  field nothing written earlier can mean.

- **The peer list is static and has no reload.** Changing peers is a restart,
  for the same reason changing a role is. The engine and the scheduler poll
  their stores because rules and schedules are *data*; membership is
  configuration.

## Act on these — Part 6

- **Nothing distinguishes `server` from `server+aggregate`, and Part M must
  either give that difference behaviour or delete the third role.** Today the
  two differ only in spelling — the aggregate node is defined as "the one that
  holds the merged view", and nothing merges anything. A role naming a
  capability the system does not have is documentation pretending to be
  configuration, and it will be quoted back as if load-bearing. The first
  assertion in M's harness should be that a `server+aggregate` node does
  something a `server` node does not.

- **No node knows its own identity or address, and Part M needs both.**
  `Manager` holds a role and peers, not "who am I". A peer that dials in has to
  be told who it reached, and an aggregate node reconciling two copies has to
  record which node each came from. The three usual sources are not equivalent:
  configured (`NEXUSCORE_NODE_ID`) survives a rebuild, hostname-derived collides
  on two clones of one image, generated-and-persisted needs a store that exists
  before the first sync. Pick before writing the handshake — the id ends up in
  every synced record.

- **A node cannot tell that a peer address is its own, and the ordinary
  deployment makes that likely.** One `NEXUSCORE_PEERS` value pasted into all
  three nodes gives every node itself as a peer. Nothing can detect it — the
  local listen address is `cfg.ListenAddr`, frequently `:8080`, matching no peer
  string — so it costs nothing today and becomes a node syncing with itself the
  moment M dials. The fix then is the handshake: a node that recognises its own
  id hangs up. String comparison on addresses will not work and should not be
  attempted.

- **`GET /api/v1/config` should report the role and the peers, and it is now
  about four lines.** The endpoint already reports `listen_addr`,
  `cors_origins`, `database` and `secrets_backend` — how this Core is
  configured, never a secret — and the role is the most useful thing on that
  list once there is more than one node. `Manager.Role()` and `Manager.Peers()`
  are read-only and exist for this; the plan left the wiring out because it was
  not required, not because it is unwanted. It lands in the same plan as the
  schedules and tasks admin surface (parts 4 and 5).

- **The role gates nothing, so today it is a label.** A `client-only` Core
  serves every route a `server` does. Correct for this part — there is no sync
  surface to refuse — but it means the first thing M adds is also the first
  thing that can be misconfigured into uselessness: if the sync endpoint does
  not check the local role before answering, a client-only node serves as a
  server and the configuration becomes advisory. Check the role at the point of
  service, not at startup, so the answer cannot drift from the value being
  logged.

- **Decide what a role means for `module_records` before writing the first
  replication, and write the tasks exclusion down beside it.** Part 5 already
  argues a task must **not** be replicated. The role vocabulary now gives that a
  place to live: `server+aggregate` holds merged `module_records` and events
  (`ARCHITECTURE.md` §7, which also puts secrets permanently out of scope), and
  no role holds another node's tasks.

- **`clustercheck` proves a negative, and negatives rot quietly.** The
  no-networking constraint is checked by giving a Core a peer address the
  harness owns and asserting nothing connects within two seconds of a fully
  started Core. It is the only thing standing between "we chose not to dial" and
  "we forgot we said we would not". When M makes dialling correct, do not delete
  the check — invert it: the same harness, asserting the connection now happens
  and carries the handshake. A negative check deleted rather than replaced is
  how a constraint becomes folklore.

---

# Part 7 — the sync manager (Plan M)

Plan M is the first part in this repo that could not be verified alone, which
the plan said in advance rather than this discovering. It needed two real
Postgres-backed Cores, and it got them: `synccheck`'s two-node half starts two
Core processes against two databases and watches what crosses. Three of the
decisions below were **changed by that harness failing**, not by review. That
is the argument for the harness, and it is why nothing here should be trusted
back to a reading of the code.

## Resolved — Part 7, do not re-litigate

- **The module-match decision is made by the subscriber, by choosing
  publication names.** A publisher offers `nexuscore_sync_global`,
  `nexuscore_sync_all`, and one `nexuscore_sync_module_<id>` per module it
  runs, and knows nothing about who reads them. A subscriber names global plus
  one per module *it* runs. That is the whole reason this works with no
  handshake, no node identity and no negotiation — the two nodes never have to
  agree on anything except the naming convention, and the convention is in one
  constant.

- **A subscriber must never name a publication the publisher does not have, and
  the check that it does not is not defensive.** `CREATE SUBSCRIPTION` naming a
  missing publication succeeds with only a **WARNING**, and then the apply
  worker dies on its first `START_REPLICATION` with `publication ... does not
  exist` and retries forever. One module the peer happens not to run would stop
  that peer's *entire* stream, including the modules it does run. This is why
  `Applier.PeerPublications` exists and why the subscriber reads the peer's
  catalog before subscribing. The warning at creation time reads like the
  system tolerating it; it does not.

- **`server+aggregate` now has behaviour, and it is exactly one thing:** it
  subscribes to `nexuscore_sync_all` instead of global-plus-its-own-modules, so
  it receives rows for modules it does not run. Part 6 asked for the difference
  to be real or for the role to be deleted. It is real, it is the first
  assertion in `synccheck`, and it is a unit test as well.

- **`local-only` is enforced by absence, not by a filter.** No publication
  selects it — not even the aggregate one, which is written as
  `sync_scope IN ('module-match', 'global')` rather than
  `sync_scope <> 'local-only'`. That was a deliberate change: under the
  negation, a scope this build does not know about is *not* local-only, so it
  matches, and an aggregate node ships a value nothing can interpret. Enumerate,
  so the unknown case fails closed. `synccheck` asserts no publication so much
  as mentions `local-only`.

- **A peer address is a PostgreSQL connection string.** Part L left the shape
  unvalidated saying it was the transport question M would answer; the
  transport is logical replication, so the endpoint that must be reachable is
  the peer's *database*. One list, one meaning. `host:port` — the form Part L's
  own examples used — is refused at boot, naming the variable, because
  otherwise it fails much later inside PostgreSQL as a message about a database
  name.

- **Core still dials no peer, and Part L's `clustercheck` no-dial check was
  therefore *not* inverted.** Part 6 said to invert it when dialling became
  correct. Dialling did not become correct: the replication connection is made
  by the local PostgreSQL server to the peer's, and the one connection Core
  opens is a single catalog read at startup, on the same connection string.
  With sync off — the default — Core opens nothing at all, which is what
  `clustercheck` still asserts and what `synccheck`'s `sync-off` check asserts
  from the other side. A negative check kept because it is still true is not
  folklore.

- **Sync is forward-only: `copy_data = false`, always.** A subscription
  replicates from the moment it exists and never back-fills. With no conflict
  resolution — which this part deliberately does not have — a copy into a table
  already holding the same primary keys ends as a duplicate-key error that
  stops the apply worker permanently. Widening a node's scope does not retrieve
  what it missed; that is an operator's explicit act.

- **A subscription is replaced only when its publication list actually
  changes.** Comparison is by set, because PostgreSQL returns the list in its
  own order and comparing sequences would re-create a correct subscription on
  every restart — which, with `copy_data = false`, silently loses everything
  that happened in the gap. `synccheck` restarts a node and requires
  `action=unchanged`.

- **The row filter columns are in the replica identity, via a unique index
  rather than `REPLICA IDENTITY FULL`.** A publication row filter naming a
  column PostgreSQL cannot see in an UPDATE is refused *at write time* —
  `cannot update table ... Column used in the publication WHERE expression is
  not part of the replica identity` — so without this, every UPDATE on
  `module_records` would start failing the moment a publication existed, on a
  node that may not even be the one syncing. `FULL` also fixes it and costs
  full-row WAL plus a sequential scan on apply.

- **`NEXUSCORE_SYNC_ENABLED` defaults to off, for the scheduler's reason rather
  than the rule engine's.** What needs consent is not a capability — a
  replicated row causes nothing to happen — it is that switching it on issues
  DDL against the operator's database, and against a schema that needs
  migration 0006 first. Every way it cannot work is a boot failure naming what
  is wrong: client-only role, memstore, `wal_level != logical`, missing
  `sync_scope` column, `host:port` peer.

- **Peer addresses are redacted in the startup log.** They were not, and
  `synccheck` caught it: Part L logs the peer list, which was right when a peer
  address was a host and a port, and became a way to write a database password
  into every collected log the moment a peer address became a connection
  string. Anything logging a peer from here on wants `sync.RedactPeerAddr`, or
  better, `sync.SubscriptionName`, which is derived and carries nothing.

- **Tasks are not replicated and never will be**, and secrets are permanently
  out of scope. Part 5 already argued the first: a task is a statement about
  work in *this* node's process, and a replicated `running` task from a node
  that is down is worse than no record. That is now written down beside the
  code that would have to do it.

## Act on these — Part 7

- **A module cannot choose its own `sync_scope`, so `local-only` is currently
  reachable only by writing SQL.** `store.Record` carries the field and both
  stores round-trip it, but `CoreService.SaveRecord` has no scope on the
  request, so every module-written row is `module-match`. This is the obvious
  next increment and it is additive-only — one optional field on
  `SaveRecordRequest`, the shape Plan K demonstrated. Until it exists, the
  feature's most important value is the one nothing can use. Decide at the same
  time whether an *absent* field means "module-match" (agreeing with the
  column's DEFAULT) or "whatever the module said last time"; the first is the
  only one that survives a module being restarted by a different operator.

- **Nothing reconciles two nodes that write the same primary key**, and with
  ids being `gen_random_uuid()` nothing will collide by accident — which means
  the failure mode is not corruption but the *absence* of a failure mode
  anybody has thought about. Before any plan lets two nodes write the same
  logical row, decide whether that is single-primary-per-record (a node owns
  its module's rows, which is what the current design implies) or something
  else. The constraint says no multi-master; what it does not say is what
  happens when someone does it anyway.

- **A subscriber only receives a module's rows if the publisher publishes that
  module, and a publisher only publishes modules it runs.** So a node holding
  rows for a module it does not run — an aggregate node, most obviously —
  cannot pass them on to a plain server that does run it. `Manager.Missing`
  reports the gap and the startup log warns about it, which is the honest
  minimum; closing it means either publishing per-module for every module *seen
  in the table* rather than every module configured, or deciding that an
  aggregate node is a sink and never a source. The second is simpler and is
  probably right, but it is currently true by accident rather than by decision.
  `TestFiltersAgreeWithReplicates` documents the gap as the exact place where
  the Go rule and the SQL filters are allowed to disagree.

- **Nothing reports replication health.** `pg_stat_subscription` knows whether a
  subscription is streaming, how far behind it is, and whether its worker keeps
  dying; Core reads none of it after startup. The failure this leaves open is
  the one this whole design is otherwise careful about: a node that looks
  configured and is not replicating. `GET /api/v1/config` should report the
  role, the peers and each subscription's state — part 6 already asked for the
  first two and it is now about six lines, with `Manager.Role()`,
  `Manager.Peers()` and one query behind it.

- **An orphaned replication slot pins the publisher's WAL forever, and nothing
  here notices.** Dropping a subscription drops its slot on the peer, which
  needs the peer to be reachable; a node decommissioned while its publisher was
  down leaves a slot that grows the publisher's disk until it fills.
  `DropSubscription`'s error explains the manual recovery, which is better than
  nothing and is not a monitor. If a later plan adds any operational surface at
  all, this belongs on it — it is the one failure in this part that takes a
  server down rather than making data late.

- **A node still does not know its own identity, and this part did not need
  it.** Part 6 said to pick a source before writing the handshake. There is no
  handshake — subscription names are derived from a hash of the peer's
  connection string, which is stable, order-independent and needs no identity —
  so the decision is genuinely deferred rather than dodged. It comes back the
  moment a row needs to record *which node wrote it*, which is the first thing
  any conflict story, any audit trail, and any "why is this here" question
  needs. `NEXUSCORE_NODE_ID` remains the right answer for the stated reason: it
  survives a rebuild, and a hostname collides on two containers from one image,
  which is this project's own deployment.

- **Replication is between databases, so a node with a peer it cannot reach
  fails only that peer — but a node whose *own* PostgreSQL is misconfigured
  fails at boot.** That asymmetry is deliberate and it is worth keeping in mind
  when adding anything: local misconfiguration is the operator's mistake and
  should stop the process; a remote node being down is Tuesday, and PostgreSQL
  already retries it. Do not "improve" the second into the first.

- **`autotest.sh` step 15 skips its two-node half by default, and a skipped
  check protects nothing.** It needs two databases with `wal_level = logical`;
  bringing up two is four lines of compose and nobody has written them.
  `deploy/docker-compose.dev.yml` defines one Postgres. A second service — and
  the two `NEXUSCORE_SYNC_TEST_DB_*` values pointing at them — would move the
  only real proof of this part from "possible" to "on by default", which is the
  difference between the pgstore tests running and the pgstore tests existing.

---

# Part 8 — the workflow engine (Plan N)

Plan N is the first component that *waits*. A rule fires and forgets; a workflow
dispatches a request and holds a subscription open until the answer arrives or
its timeout expires. Almost everything below follows from that one difference.

It blocks nothing that is planned. What it does is turn several of Part 3's open
items from "worth doing" into "now load-bearing".

## Resolved — Part 8, do not re-litigate

- **A step is an event on the topic the module already listens to, and there is
  no second control path.** `module.<id>.<action>_request`, composed by
  `workflows.RequestTopic`, never stored. The package has no gRPC client, no
  module handle, and does not import `core/internal/module`. This was the
  plan's first constraint and it is what keeps a module's inbound contract one
  contract. If a later part wants a workflow to reach a module some other way,
  the answer is that the module should publish that capability on a topic, not
  that this package should learn to dial.

- **The result topic is optional, and the reason is a fact about this repo, not
  a preference.** Only the AI module publishes a result; Discord, Telegram,
  Obsidian and Notepad++ publish nothing back (part 1, "A `write_request` is
  still not acknowledged"). A step with no `result_topic` is fire-and-forget
  and succeeds on publish. Do not "fix" this by making the field required —
  that removes four of five modules from every workflow. Fix it by giving those
  modules result topics, which is part 1's item and stays part 1's item.

- **"Succeeded" means two different things and the distinction is deliberate.**
  For a confirmed step it means the module said so; for a fire-and-forget step
  it means the request reached the bus. Anything reporting on runs must not
  flatten those into one word without saying which it had.

- **Correlation is by the request event's id, in `event_id`.** Two runs waiting
  on one module's result topic would otherwise take each other's answers.
  `CorrelateAny` is the opt-out and is spelled as a sentinel so the unsafe
  choice is deliberate. Any module that grows a result topic must echo
  `event_id` — that is now load-bearing rather than a nicety, and it is another
  reason part 1's "write the correlation rule down in `proto/README.md`" is
  worth doing.

- **Branching is a list with per-step conditions, not a graph.** It cannot
  cycle, which is what makes `MaxSteps` × `MaxStepTimeout` a real bound on a
  run rather than a hope. A general graph needs node ids, edges, a cycle check
  and a join semantics, and no workflow this exists for is anything but a line
  with the occasional alternative.

- **A skipped step is not an outcome.** `on_failure` after a skipped
  `on_success` still sees the failure. Treating a skip as a success would
  silently disarm every branch after the first, which is the kind of bug nobody
  reports because the workflow simply does less than it says.

- **A run that executed a failing step reads `failed`, even if a later
  compensating step succeeded.** The compensation happened; the failure still
  did. The stored error is the *first* one for the same reason.

- **Interrupted runs are abandoned, not resumed, and this is the plan's step 5
  decision.** The engine cannot know whether the step it was waiting on
  happened, no module here is idempotent, and nothing carries a deduplication
  key, so resuming would re-apply an unknowable fraction of the side effects
  that already landed. `workflows.AbandonedReason` is a constant so the query
  is an equality. **The way to reopen this is not to argue about it — it is to
  give a step a declared idempotency**, at which point resume becomes reachable
  for the steps that claim it and stays refused for the rest.

- **The engine ignores its own events, and that one line is the whole loop
  guard.** A rule needs a chain-depth counter because a rule's output is meant
  to feed other rules; a workflow step's output is meant for a module. Chaining
  through a module's result, a rule's output or a schedule firing still works,
  because none of those carry this `Source`.

- **A run executes on its own goroutine and `dispatch` never blocks.** The
  plan's second constraint is therefore structural, not a promise:
  `workflowcheck` wedges a run inside a ten-minute step and then publishes 5000
  events in a few milliseconds. Do not "improve" this by executing steps on the
  subscription goroutine.

- **`Close` cancels in-flight runs rather than waiting them out**, and writes
  them failed. A Core that took `MaxStepTimeout` to stop is a Core that gets
  killed instead, and a killed Core leaves rows the next boot has to sweep.

- **Persistence is two interfaces composed, not one interface widened.**
  `Definitions` and `Runs`, joined as `Store` — the shape `store.go` argues for
  and KB-19 asks for. This part is the first whose persistence is genuinely two
  concerns (configuration read whole; history written constantly), which is why
  it is the first to compose.

- **The API shipped with the engine.** The rule engine shipped without one and
  had to be retrofitted (KB-1); doing that twice would have been a decision.
  Runs are read-only over HTTP: the engine is the only thing that may say a run
  happened.

## Act on these — Part 8

- **A workflow bypasses the rule engine's spend controls completely, and this
  is the sharpest thing this part leaves open.** KB-2's rate limit and total
  ceiling are counters inside `rules.Engine`; nothing consults them when a
  workflow step publishes into `module.ai.completion_request`.
  `NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` bounds *concurrency*, not spend — 16
  runs of a 5-step workflow is 80 requests, repeatedly, for as long as the
  trigger keeps matching. The limit was always argued to belong "on whatever
  gains the ability to publish requests"; there are now two such components and
  the limit is on one of them. The fix is to lift the limiter out of
  `rules.Engine` into something both engines hold — which is a small change now
  and a much larger one after a third publisher exists.

- **`rules.ActionNotify` still has no user.** Part 3 said Part N should either
  use it or delete it, and Part N did neither: a workflow step routes to a
  module by name, which is exactly what `notify` was the seam for, but it does
  so by composing a topic rather than by calling a `NotifyFunc`. That was the
  right call for this part — the seam has no Core-configured callback and a
  topic is what the modules actually listen to — but it means a documented
  action kind still does nothing. Delete it, or wire it to the workflow
  engine's dispatch and make `notify` mean "hand this to the component that
  knows how to reach modules".

- **Two rules matching one event still both fire with no ordering, and now
  something depends on it.** Part 3 said Part N would want `Rule.Priority` and
  a stop-after-first-match. It turned out not to need them — a workflow's steps
  are ordered inside the workflow — but a workflow *triggered by* a rule
  inherits the ambiguity, and two workflows matching one event both start,
  concurrently, with no defined order. If ordering matters to anything, decide
  it once and apply it to both engines.

- **Nothing links a run to the events its steps produced, except by reading the
  log.** The run stores `trigger_event_id`, and each step's request event is in
  the event store with `"source":"workflows"` — but there is no `run_id`
  anywhere on the event, so "show me what run X actually published" is a
  timestamp-range guess. This is the same gap part 3 records for rules
  (`rule_id` on the follow-on event) and it has the same shape: it cannot go on
  `eventbus.Event` without widening the type every module and the HTTP API
  share, so it is a payload-envelope decision. Settle it once, for both.

- **A step's payload is the trigger's, unchanged, and the second step usually
  wants the first step's answer.** "Summarise this, then write *the summary*"
  cannot be expressed: the Obsidian step receives the webhook body, not the
  completion. This is the most likely next request from anyone who uses this,
  and it is deliberately not built, because the moment a step can construct a
  payload there is an expression language to specify, validate and version.
  When it is built, the smallest honest version is "the previous step's result
  payload becomes this step's payload", as one boolean per step — not a
  template.

- **`memstore` loses workflows, and a workflow is configuration.** That is the
  memstore bargain and should not be special-cased. But note it is *sharper*
  here than for rules: memstore also loses the runs, which are the record plan
  N step 5 exists to preserve, so on memstore the restart guarantee degrades to
  "within one process's life". Say so wherever workflows get a UI.

- **The concurrency limit refuses silently after the first log line.** A run
  refused because 16 were in flight is counted in `Stats().Refused` and logged
  once per hundred; there is no event, no run row and nothing a dashboard would
  notice. It is the same shape as the rule engine's refused actions and should
  get the same answer, whatever that turns out to be.

- **Nothing has run a workflow against a real module process.** `workflowcheck`
  plays the module half in-process on the real bus, which proves the engine and
  the topic convention but not that a real module answers on the topic the step
  composed. The pieces already exist — `aicheck` drives a real AI module over
  gRPC — and joining them would close the one gap between "the convention is
  implemented twice" and "the two implementations agree".

- **A run holds no record of *which* steps were skipped.** `Run.Step` is the
  last step executed, so a run that skipped steps 2 and 3 and executed step 4
  reads "step 4 of 5" with no way to tell that from one that ran all four. For
  a linear workflow this is fine; for a branching one it is the first question
  anybody asks. A per-step outcome list is the answer and was deliberately left
  out; if it is added, decide at the same time how long it is kept.

---

## Act on these — Part 9: one executable, configured from a web page

> **Built, 2026-08-10.** All three steps. `nexuscore` is one binary that serves
> the dashboard, runs any module as `nexuscore module <id>`, and reads a
> `nexuscore.json` beside itself that a browser writes over
> `PUT /api/v1/settings`. `core/cmd/onecheck` is autotest step 21 and asserts
> the whole of it against the shipping configuration. What is left is the
> settings *page* — the API half is done, the UI half is not, so today the file
> is written with curl or by hand.
>
> Two things changed from the plan below. Modules became subcommands of one
> binary rather than staying separate executables, which made the build simpler
> rather than harder: five `go build`s became one, and the shared gRPC and
> protobuf code is linked once instead of five times — 86 MB of binaries became
> 23 MB. And the settings file is applied by exporting what it names into the
> environment before `config.Load`, so environment variables still win and no
> existing deployment or harness changed behaviour.

**The original plan, as agreed.** Asked for as: *one executable for core with hooks to
execute modules from CLI or from web*, and *all configuration done on a web
page* except the secrets-at-rest key. Three steps, each shippable alone.

## 1. Where it stands today

| Thing | Today | Wanted |
| --- | --- | --- |
| Binaries on disk | `nexuscore.exe` + one `.exe` per module, 5 files, ~86 MB | one `.exe` |
| Dashboard | a Vite dev server on another port, proxying to Core | served by Core on its own port |
| Configuration | ~40 `NEXUSCORE_*` environment variables, read once at boot | a page, with the env still winning |
| Starting a module | `NEXUSCORE_MODULE_<X>_COMMAND` names a binary Core spawns | a name Core already knows, startable from CLI or the page |

Three separate problems that look like one. They are worth doing in this order,
because each is useful on its own and the last is the only one that touches the
security boundary.

### Step one — Core serves the dashboard

`go:embed web/dist` and one `http.FileServer` fallback on the existing mux,
after the `/api/` routes. `web/dist` is already built and already in the tree.

- **Smallest real progress, and independently shippable.** It deletes a whole
  section of MANUAL_TESTS §5 — the port trap, the proxy, the `connecting…`
  badge that was KB-54 — because there is no second origin any more.
- The widened CORS that ROADMAP part 3 left alone can then be narrowed, since
  same-origin is the normal case rather than the deployment case.
- **Check it needs:** the existing §5 checklist, run against Core instead of
  the mock, plus one assertion that `GET /` returns the dashboard and
  `GET /api/v1/modules` still returns JSON. A file server mounted at `/` that
  shadows an API route is the one way this goes wrong.

### Step two — modules as subcommands of the same binary

`nexuscore module <name>` runs what `modules/<name>` runs today. `main()` looks
at `os.Args[1]`; everything else is unchanged, because a module already talks to
Core over gRPC and does not care that the process it is in was started by a
different argv.

- The module launcher already spawns a **command line**. It gains a default:
  a module with no `NEXUSCORE_MODULE_<X>_COMMAND` runs `os.Executable()` with
  `module <name>` appended. The variable stays and still wins, so an
  out-of-tree module is exactly as supported as it is now.
- **This is what makes "from CLI or from web" one mechanism rather than two.**
  The web page's start button is already `POST /api/v1/modules/{name}/start`,
  which already exists and already works; the CLI is the same subcommand the
  launcher uses. Neither is a new path.
- **Do not** fold the modules into Core's process. The job object that reaps
  them (KB-7) and the folder-claim marker (KB-9) both assume a process per
  module, and §3 of MANUAL_TESTS is the check that they hold. One binary, still
  several processes.
- **Check it needs:** `scenario-test.sh` unchanged but built as one binary —
  if the whole suite passes with `NEXUSCORE_MODULE_*_COMMAND` unset, the
  default resolved correctly.

### Step three — configuration from the page

A `config.json` beside the binary, read at boot, **under** the environment:

```
environment variable  >  config.json  >  built-in default
```

That order is the whole design. Every existing deployment, every check harness
and all nine MANUAL_TESTS sections set environment variables, and they must go
on winning or this change breaks all of them at once. `scenario-test.sh`
unsets every `NEXUSCORE_*` before it starts precisely so it is hermetic; with
the file below the environment, it stays hermetic.

- `GET /api/v1/config` exists and is read-only. Add `PUT`, admin-token scoped,
  which writes `config.json` and reports **what needs a restart** rather than
  pretending to apply it. Most of Core's configuration is read once at boot and
  a page that implies otherwise is worse than one that says "restart to apply".
- **The secrets key stays out**, and so does anything that would let the page
  read a value back: `GET` returns key names and non-secret values only, which
  is the shape `GET /api/v1/secrets` already has. A UI that can show you the key
  that decrypts your bot tokens has undone the reason the tokens are encrypted.
- `NEXUSCORE_ADMIN_TOKEN` is the awkward one: it authenticates the very route
  that would change it. Let the page set it, and make Core refuse to start with
  an empty one — never let a `PUT` that clears it lock the operator out of the
  API that would put it back.
- **Check it needs:** one that writes a setting through `PUT`, restarts Core,
  and asserts the setting survived **and** that an environment variable naming
  the same setting still overrides it. The second half is the one that would
  otherwise rot.

### What this does not solve, stated now

- **PostgreSQL is still a separate thing to install.** One binary that needs a
  database is still two things to run. `NEXUSCORE_DATABASE_URL` unset already
  means memstore, which is a fine default for a single-node install and loses
  everything on restart. If "one executable" is meant to include the database,
  that is an embedded-store decision (SQLite) and it belongs in its own plan —
  it touches `pgstore`, the migrations and the whole of Plan M's sync.
- **The dashboard has no settings page yet.** Step three is the API half; the
  page is the other half and is the larger of the two.
