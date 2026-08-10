# SCENARIO_AUDIT — can this project do the thing it is for?

Audited 2026-08-06 against the tree at `dac2732`. The target is the end-to-end
scenario in [SCENARIO_SPEC.md](SCENARIO_SPEC.md): Notepad++ → Obsidian → Discord
/ Telegram, driven by five directives written in a note.

**I could not run the suite.** No Go toolchain was available in the environment
this audit was written in. Every claim below is read from the source, the
migrations and the harnesses; none of it is "the tests passed". Where a claim
needs a run to confirm, it says so.

---

## Verdict

**The architecture is real and it is not flawed by design.** The parts that
exist do what their documents say, the reasoning in `ARCHITECTURE.md` is
load-bearing rather than decorative, and `scenario-test.sh` already proves the
one property the target deployment depends on most — two instances of one module
template with separate identities, secrets and topics.

**The scenario is not expressible on it today, and not because of a bug.** Three
deliberate design boundaries stand in the way, and the tempting fix for each one
would damage something the architecture is right to protect. The resolutions are
in §3 and the spec; none of them requires reversing a decision.

**The roadmap and ORDER_OF_WORK are honest and well-maintained, and they do not
contain this goal.** 29 open defects and 80 design items, and the scenario's
critical path is in neither list. Following Phase 4 in its stated order gets a
more stable system, not a working scenario. §4 re-cuts it.

---

## 1. What holds

Verified by reading, not remembered:

- **Out-of-process modules over one gRPC contract.** Five real modules, no
  `core/internal/*` import, no proto change needed for four of the five plans.
  The isolation claim is structural.
- **Identity is configuration (§9, KB-45).** `NEXUSCORE_MODULE_ID` at spawn, the
  `CoreService` bound per module. This is what makes "Discord bot and Telegram
  bot on the server, two folder watchers on the PC" a configuration exercise
  rather than a code fork.
- **One Core per configuration (§9a, KB-46).** Pid + liveness, taken before any
  port, database or module. The failure it prevents — two Cores both answering
  every Discord message — is precisely the failure a PC+server split invites.
- **`scenario-test.sh` tests the right thing.** Eight whole-system checks
  including two instances side by side, per-instance secrets, per-instance
  topics, and stale-lock recovery. Most projects this size have nothing like it.
- **`module_records` is already JSONB** (`0002_module_records.sql`), typed by
  `(module_id, record_type)`. Your instinct that "this is better done with a json
  addon for postgresql" is right, and it shipped three plans ago. §3.4.
- **`KNOWN_BUGS.md` is executable.** `defectcheck` provokes each entry. A defect
  register that cannot rot is rare and it is the reason this audit could trust
  the register over the prose.

## 2. What the scenario needs and does not have

Each of these is a *design* gap. None is a bug report.

### 2.1 Nothing carries file content on the bus — the first hop is broken
### — FIXED 2026-08-06, and the check that proves it is `scenario-test.sh` step 9

`module.notepadpp.file_changed` publishes `{path, op, size, hash}`
(`modules/notepadpp/payload.go`). `module.obsidian.write_request` consumes
`{path, content}` (`modules/obsidian/payload.go`). There is no read topic and no
read RPC anywhere.

A rule wired from one to the other passes the payload through unchanged (§4a,
and `rules/engine.go:publish` states it), so `parseWriteRequest` finds `path`,
finds no `content`, defaults it to `""` — and **Obsidian creates an empty note**.
No error, no log, no failed step. The most obvious wiring of step one of the
scenario silently produces blank files.

This was invisible to every existing test because each module's tests assert its
own payloads, and `scenario-test.sh` check 5 proves "a rule drives a module"
using the **ping** module — which proves routing, not payload adequacy.

**Fixed.** Two changes, both additive, no proto change and no migration:

- `read_request` / `read_result` on both folder modules, so contents can be
  asked for. `read_result` deliberately spells its fields the way
  `write_request` reads them, which makes the whole copy hop **two plain
  pass-through rules with no payload building anywhere** — the escape from §2.2
  for this case, found by naming a field rather than by adding a feature.
- `write_request` now refuses a payload with **no `content` field**. An empty
  `content` is still honoured. This is the half that made the bug silent, and it
  is fixed in both modules because they are still two copies (KB-20).

Verified: the check was written first and watched fail (the rule published
`module.notepadpp.read_request` and nothing consumed it, so the vault stayed
empty); the fix turns it green; both unit checks were re-run against a
reintroduced bug and both failed as they should. Suite after: `autotest.sh`
24/1 — the one failure is `npm run build`, a Linux/Windows `rollup` native
binary mismatch in `web/node_modules`, untouched by this change.

### 2.2 No component in the system can build a payload

Stated deliberately in two places:

- `rules/engine.go`: "The payload is carried through **unchanged**. That is the
  whole value of the action."
- `workflows/workflow.go`, `Step`: "There is no payload template, no field
  mapping and no expression language, and that boundary is deliberate… the
  moment it exists, every workflow is a program."

The scenario needs payload construction at **every** hop: file→note, message→
`"bar"`, message→record, record→reply. So it cannot be built from rules and
workflows, at any level of cleverness.

The tempting violation is a template language on `rules.Action`. Do not. The
refusal is correct — it protects a component that every event in the system
passes through. The third option is §3.1.

### 2.3 Rules match by equality; the scenario needs substring

`Rule.Field`/`Equals` is a dotted path and a **textual equality** compare
(`rules/rules.go`, `payloadField`). `input "foo"` against "man go to foobir" is
`strings.Contains`. There is no operator, and adding one is the same slope as
2.2.

Second-order problem even if it existed: the engine subscribes to `"*"` and
evaluates every loaded rule against every event. One rule per `input` pair, with
the pair count coming from a note a user types, is an O(events × user-typed-N)
scan on the hot path — and the note author has no idea they are writing into it.

### 2.4 `store "x"` as a real table contradicts §7 and would not replicate

Creating a table per `store` directive means:

- **user-controlled DDL** from a text file, with a name to escape;
- a schema change on every note save, against a `pgstore` that deliberately does
  not run migrations (`pgstore.Open`, KB-16);
- and it **breaks sync**: replication is by publication row filters over
  `module_records`, with publications named `nexuscore_sync_module_<id>`
  (`core/internal/sync`). An ad-hoc table is in no publication, so on the PC +
  server split the PC's stored data would never reach the server. Silently.

`module_records(module_id, record_type, payload JSONB)` exists for exactly this
case — "it keeps a new module from needing a new table every time one ships"
(§7). Resolution in §3.4.

### 2.5 `give` has no reader, and a module could not be the reader

Records are readable only over gRPC `ListRecords`, and §9 scopes a module to its
**own** `module_id`. There is no HTTP records route
(`core/internal/api/server.go` — 24 routes, none for records). So the Discord
module cannot read what a scenario stored, under any module id, by design.

That is the correct design and it also happens to give you the security property
you asked for free: if the only reader is inside Core and is hard-wired to one
`module_id`, then **no string a user can type in a note can name secrets, tasks,
events or another module's data.** There is no name to escape because there is
no name. §3.5.

### 2.6 There is no injection surface

`/api/v1/config` is read-only. There is no upload route. The web UI has five
components — Config, Events, Modules, Secrets, TokenGate — and **no rules or
workflows panel at all**, though both APIs shipped. So "processed through web
interface to core" is currently false in both halves.

The good news: the note arrives through a watched folder, which is a working
injection path that already exists. The web route is the *second* path, not the
first. Build it second.

### 2.7 The one hop that "works" is a trap

`discord.message_received` is `{channel_id, content, …}`; `discord.send_request`
is `{channel_id, content}`. Same field names. A pass-through rule between them
validates and runs — and makes the bot **echo every human message in the
channel**. It will look like the scenario working. It is field-name coincidence.

### 2.8 The scenario is KB-9's loop, stated as a feature

KB-9 (folder ownership): "the obsidian↔notepadpp loop is now *writable* through
the rules API, and the engine's chain bound cannot catch it because the chain
leaves the engine on every pass." Writing the captured `{ … }` back into the
note — which the scenario requires — is that loop. KB-9 stops being "settle it
sometime" and becomes a prerequisite.

## 3. Resolutions — what to build instead

### 3.1 A scenario engine, in Core, with a closed grammar

Not a template language on rules. A fourth Core component beside `rules`,
`scheduler` and `workflows`, justified by the *same* sentence §4a already uses:

> It is Core code rather than a module because a module may only publish into
> its own namespace (§9). Something has to be able to route one module's output
> into another's inbound topic, and that something cannot itself be a module.

What keeps 2.2's boundary intact: the scenario engine's grammar is **fixed and
five directives wide**, with no user-supplied expressions, no arithmetic, no
conditionals. Rules stay dumb. A scenario is data, not a program — which is the
distinction the workflow comment was defending, not "nothing may ever build a
payload".

Off by default: `NEXUSCORE_SCENARIO_ENABLED`, matching the existing four flags.

### 3.2 Content transport: two new topics, zero proto change

`module.<id>.read_request {path}` → `module.<id>.read_result {path, content,
event_id}` on both folder modules. These are **events**, not RPCs — they ride
the `PublishEvent`/`SubscribeEvents` path every module already uses. No proto
change, no regenerated stubs, no migration, ~40 lines per module beside the
existing `watchWriteRequests`.

Rejected alternative: putting `content` on `file_changed`. Every saved file's
bytes would go to every subscriber *and into the persisted event store* — a
storage cost, a KB-8 drop amplifier, and any file with a credential in it now
lives in the database forever.

### 3.3 Substring matching lives in the scenario engine, not in rules

`Rule.Field`/`Equals` stays exactly as it is. The scenario engine holds its own
compiled input table and does the `Contains` itself, over `content` only.

### 3.4 `store` and `give` are `record_type`, not tables

`store "quotes"` → `module_records` rows with `module_id = "scenario"`,
`record_type = "scenario.quotes"`, `payload` the JSONB. No DDL, no migration, no
new table, and it replicates through the existing publication because it is in
`module_records`.

### 3.5 `give` resolves inside Core, against one namespace, at reply time

Reader hard-wired to `module_id = "scenario"` and the `scenario.` record_type
prefix. Not a filter that could be wrong — a namespace the user has no syntax to
leave. Resolution happens when the reply is built, not at compile time, so a
`give` reflects what is in the database now.

## 4. The order of work, re-cut for this goal

`ORDER_OF_WORK.md` is a good document and its Phase 0–3 (accounts, build, setup,
manual verification) stand unchanged — do them first, exactly as written. Phase 2
gains one hard requirement: **PostgreSQL is mandatory, not optional**, because
the scenario's `store`/`give` half *is* a database, and `memstore` starts empty
every boot.

Phase 4's ordering is the part that does not serve this goal. Its item 1 is
KB-20 (extract the shared module package) — correct for long-term health, not on
this critical path. In dependency order for the scenario:

| # | Work | Why here | Size |
| --- | --- | --- | --- |
| ~~1~~ | ~~`read_request`/`read_result` on notepadpp + obsidian (§3.2)~~ | **Done 2026-08-06.** `scenario-test.sh` step 9 holds it | ~90 lines ×2, no proto, no migration |
| 2 | `core/internal/scenario`: parse → compile → subscribe → publish | The only component that may build a payload | The real work |
| 3 | `store`/`give` on `module_records` (§3.4, §3.5) | Needs 2; needs Postgres | Small — the store method already exists |
| 4 | KB-9 loop guard | Before any scenario writes back into a watched folder | Already scoped in the register |
| 5 | `POST/GET /api/v1/scenarios` + one web panel | The second injection path. The folder is the first | Mirrors `api/rules.go` |
| 6 | KB-20, then the rest of Phase 4 as written | Resume the stabilisation order | — |

Do **not** start the PC+server split until 1–4 run on one node. §6.

## 5. Tests

Strong where it is strong: 56 test files, per-package and honest about what they
prove; `autotest.sh` (21 steps); `smoke-test.sh` (HTTP surface); `scenario-test.sh`
(8 whole-system checks); `defectcheck` executing the defect register. The comment
block at the top of `scenario-test.sh` — "all of it passes while the system as a
whole cannot do the thing it is for" — diagnosed this exact class of gap before I
did.

Gaps that matter for this goal:

- **`core/internal/module` (the `Manager`) has zero tests.** Confirmed: no
  `*_test.go` in the package. The roadmap admits it. It is the process
  supervisor for every module in the scenario.
- **No test asserts content moving between two modules.** That is why 2.1 is
  invisible. The check to add with item 1: write a file into the notepad folder,
  assert the *bytes* arrive in the obsidian vault. It must fail today — verify
  that it does before believing it.
- **Nine register entries, both live-API halves and all of replication are only
  reachable from Phase 3.** Stated plainly in the docs; repeated here because the
  PC+server split lives entirely in the untested half.

## 6. Deployment: use one Core on Windows

The question you left open. From the code, not from preference:

- **§6 roles do nothing yet.** "No route, no store and no module behaves
  differently for it." A two-node split buys you no enforcement today.
- **Sync needs PG15+, `wal_level = logical`, two databases and publication row
  filters**, and is verified only by MANUAL_TESTS §6, which has not been run.
- **`store`/`give` sit inside a reply path.** Split across two nodes, a `give`
  on the server reads a record the PC wrote, through logical replication, with
  `copy_data = false` and no back-fill. Replication lag inside a bot's reply is a
  bad first experience of a correct feature.
- **WSL is the worst of the three options for the folder modules.** The watchers
  are `fsnotify`; filesystem notifications for Windows files seen through
  `/mnt/c` are not reliably delivered to Linux inotify. Verify before relying on
  it — but plan for one Core on Windows, with the bots as modules of that Core.

The two-node split is a later migration and the architecture already supports it
cleanly. It is not a step-one decision.

## 7. Repo hygiene — small, tracked, worth one commit

These are **committed to git**, not stray working files:

```
core/cmd/schedulercheck/main.go.7180201889864981545
core/internal/rules/engine_test.go.2074424045975247909
core/internal/sync/manager.go.6350934098874004579
core/internal/sync/manager_test.go.4541697262787734592
modules/discord/module.go.2818951641180475179
modules/discord/discord               (built binary)
modules/discord/discord-go-tmp-umask  (build temp)
tmp-watch/mail.txt
bin/*.exe                             (four built binaries)
```

The `.go.<digits>` files are Go's failed-atomic-write leftovers. They do not
compile — the toolchain ignores the extension — but they are full stale copies of
five real source files, they answer every `grep`, and a reader who opens
`manager.go.63509…` is reading code that is not running. Delete all of the above
and add `*.go.[0-9]*`, `/bin/`, `/tmp-watch/` to `.gitignore`. `web/node_modules`
is present in the tree; confirm it is ignored before committing anything else.

## 8. Answering the question you actually asked

> is the architecture real, can it be used, is it flawed by design?

Real, yes. Usable, yes. Flawed by design, no — but **incomplete in exactly one
dimension**, and it is the dimension your scenario lives in: this system can
observe, route and store, and it cannot *transform*. Every component is a
deliberate refusal to transform: the bus routes, the rule engine republishes
unchanged, the workflow engine sequences unchanged, the scheduler emits nothing
at all. That was the right call four times in a row and it is why the system is
comprehensible.

Your scenario is the first requirement that needs a transformer. Build exactly
one, with a grammar small enough that it cannot become a programming language,
and the four refusals stay intact.
