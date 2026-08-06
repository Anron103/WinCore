# NexusCore documentation

Eleven documents, split by what you are trying to do. Start at the top.

**Where the project is.** Feature-complete since Plan N, the workflow engine.
Everything since has been stabilisation: a defect sweep, tests for four packages
that had none, and two capability defects that stopped the system doing what it
was built for.

*The two most recent, both things that were not possible before:*

- ***Two instances of one module template.*** Two Telegram bots with different
  commands and different tokens could not be configured at all — Core enforced a
  module's namespace from the configured name while every module answered "who
  am I" with a compile-time constant, so only the first instance ever worked.
  Core now passes `NEXUSCORE_MODULE_ID` at spawn. See **[SETUP.md](SETUP.md)**
  for how to run them, [FIXED_BUGS.md KB-45](FIXED_BUGS.md#kb-45) for what it
  cost and where it still falls short.
- ***A second copy of one Core is refused.*** Two Cores from one configuration
  did not fail — they *worked twice*: two bots sharing a token both answering
  every message, two AI modules both billing for every completion, and nothing
  in any log saying why. An instance lock now refuses at boot and names the
  process holding it. [KNOWN_BUGS.md KB-46](KNOWN_BUGS.md#kb-46).

*Before trusting a workflow run: **a step against Discord, Telegram, Obsidian or
Notepad++ always reports success**, because those four publish no result event
(KB-34) — only the AI module gives a real answer. **Workflow steps are not
counted by the rule engine's spend limits** (KB-33). And a run interrupted by a
restart is **abandoned as failed**, not resumed, with the step it reached
preserved.*

| If you want to… | Read |
| --- | --- |
| **Know what to do first, and which steps need you present** | **[ORDER_OF_WORK.md](ORDER_OF_WORK.md)** |
| Get it running and connect Discord, Telegram, Obsidian, Notepad++, AI or the dashboard | **[SETUP.md](SETUP.md)** |
| **Fix something without leaving it half-fixed** | **[FIXING.md](FIXING.md)** |
| Understand what is still broken and what actually fixes it | **[KNOWN_BUGS.md](KNOWN_BUGS.md)** |
| Check whether a defect that is closed has come back | **[FIXED_BUGS.md](FIXED_BUGS.md)** |
| Restart, upgrade, roll back, or work out what a running Core is doing | **[OPERATIONS.md](OPERATIONS.md)** |
| Verify a change — the automated suite and the manual guide | **[TESTING.md](TESTING.md)** |
| Verify the eight things the suite cannot reach | **[MANUAL_TESTS.md](MANUAL_TESTS.md)** |
| Run two bots from one module template, or two Cores | **[KNOWN_BUGS.md KB-46](KNOWN_BUGS.md#kb-46)** + `./scenario-test.sh` |
| Decide what to build next | **[ROADMAP.md](ROADMAP.md)** |
| Look up exactly what a merged plan added, and why | **[history/REFERENCE.md](history/REFERENCE.md)** — *not maintained* |
| Understand why the bus, secrets and webhooks are shaped as they are | **[ARCHITECTURE.md](ARCHITECTURE.md)** |
| Read the per-plan documents these were built from | **[history/](history/)** — *not maintained* |

## The project is feature-done; what is left is stabilisation

If you are picking work up today, start with
**[ORDER_OF_WORK.md](ORDER_OF_WORK.md)** — the sequence, and which steps need a
human, an account or a second machine. Then
[FIXING.md](FIXING.md) for the procedure → [KNOWN_BUGS.md](KNOWN_BUGS.md) for
the twenty-nine live entries → [MANUAL_TESTS.md](MANUAL_TESTS.md) for anything the
suite cannot reach.

`./autotest.sh` is 20 steps and currently passes all 20 — **run it from the
repository root**, because `defectcheck` opens source files by relative path and
reports a missing file as a regression from anywhere else.

A green run covers less than it looks like: nine register entries are declared
unreachable, three module harnesses skip their live half without credentials,
and replication is not exercised at all. That difference is exactly the size of
[MANUAL_TESTS.md](MANUAL_TESTS.md), and it is not a gap in the suite — it is a
gap in what any automated run on one Linux box with no database, no container
runtime and no API keys can observe.

## Read this before you start

Core is an event bus with an HTTP admin API. Modules are separate processes
speaking gRPC. Every module has an **outbound** half that puts events on the
bus, and most have an **inbound** half that acts on events published by someone
else.

**The outbound halves all work.** Discord and Telegram messages become events;
changes in a watched folder become events; everything lands in the store and
streams live to the dashboard. That is a working observability pipeline today.

**The inbound halves are reachable through a rule.** A rule published into a
module's namespace is what makes the system *send* a Discord message, *write* a
note, or *ask* the AI module for a completion — see
[`FIXED_BUGS.md` KB-1](FIXED_BUGS.md#kb-1) for what that closed and what it did
not. The rule engine is off by default (`NEXUSCORE_RULES_ENABLED`).

**And a schedule is what starts one without an inbound event.** With
`NEXUSCORE_SCHEDULER_ENABLED`, a stored cron expression fires
`scheduler.<name>.fired` on the bus and a rule turns that into a request. The
scheduler has no API yet, so in practice it needs Postgres — a `memstore` Core
starts with an empty schedule set at every boot.

**And a workflow is what chains several of those together.** A rule is one
condition and one action, evaluated and forgotten; there is no memory between
two rules and no way to say "…and only if that worked". With
`NEXUSCORE_WORKFLOWS_ENABLED`, a stored workflow does exactly that — steps in
order, each with a condition on the previous step's outcome, dispatched on the
same module request topics a rule would publish to. It is the first component
that *waits*, which is why every step has a timeout and why a run interrupted by
a restart is abandoned rather than resumed. Read
[`KNOWN_BUGS.md` KB-34](KNOWN_BUGS.md#kb-34) before trusting a run that says
`done`.

**And a task is how a module says a job is still going.** The three above are
all about events — facts about an instant. A task is the interval *between* two
of them, which is the one thing an event cannot express: a module that dies
mid-job publishes the first event and never the second, and without a task
record that looks exactly like a job that is merely slow. Task reporting needs
no configuration at all, because a module opts in by calling
`CoreService.ReportTaskStatus`; a module that never calls it has no tasks. No
module calls it yet, and there is no route to read a task back, so today
inspecting one means `psql` against a Postgres Core.

Knowing that before you configure anything saves an afternoon of thinking you
got the configuration wrong.

## How the defect register is split

One register, two files, because "what is broken now" and "what must not come
back" are different questions and mixing them makes the first one unreadable.

| File | Holds | Why it exists |
| --- | --- | --- |
| [KNOWN_BUGS.md](KNOWN_BUGS.md) | 29 live entries — open, partly fixed, and two properties that look like defects | The worklist |
| [FIXED_BUGS.md](FIXED_BUGS.md) | 19 closed entries | Each still has a `defectcheck` regression case and a *Refuse* section that stops it being reintroduced |

**The index in `KNOWN_BUGS.md` lists all 48** and says which file holds each
body. Around twenty Go files cite `docs/KNOWN_BUGS.md KB-N` in comments; the
index is what keeps every one of those citations landing somewhere true. Do not
delete a row from it.

Both are executable: `core/cmd/defectcheck` provokes each entry and asserts what
happens now. A **FIXED** entry whose check fails means a fix was undone. An
**OPEN** entry whose check fails means the defect was fixed somewhere and the
register is now wrong in the good direction — which misleads exactly as much as
being wrong in the bad one.

## Where these came from

[`history/`](history/) holds the twelve per-plan documents these were built
from — `AUDIT.md`, `RUNBOOK.md`, the old `TESTING.md`, `mention.md` and the
eight `PLAN_*_MERGE.md` files. They are kept as history and are **not**
maintained; [`history/README.md`](history/README.md) maps each one to its
successor.

`AUDIT.md` in particular is explicitly scoped "as of the Plan D merge" and its
counts are stale by design. `KNOWN_BUGS.md` and `FIXED_BUGS.md` carry the
current ones.

Source comments and module READMEs still cite several of those files by bare
filename, from when they sat at the repository root. Those names were left alone
rather than rewritten across thirty files — see
[`history/README.md`](history/README.md) for the citation map.

Per-module detail — event payload shapes, what a `write_request` refuses and
why, each module's own known limits — stays in that module's own README under
`modules/<name>/README.md`. Those are maintained.

## The two documents the source code used to cite

Nine Go files, two migrations and the generated stubs referenced
`docs/NexusCore_Consolidated_Architecture.md` and
`docs/architecture-review.md` — for the bus design, the secrets design, the
webhook timing-attack reasoning, and "what comes next". Neither file has ever
been in this repository.

The reasoning they carried was load-bearing, so it has been **recovered into
[ARCHITECTURE.md](ARCHITECTURE.md)** from the code's own comments, and every
citation now points there. That file marks each section as *recovered* (the
reason was written down somewhere) or *inferred* (it was not, and this is a
reconstruction). If the originals turn up they supersede it — see its closing
section for what is genuinely lost.
