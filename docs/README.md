# NexusCore documentation

Thirteen documents. **One question each** — if you cannot say which question a
document answers in one line, it does not belong here.

| Read | To answer |
| --- | --- |
| **[ORDER_OF_WORK.md](ORDER_OF_WORK.md)** | What do I do next, and which steps need me present? |
| [SETUP.md](SETUP.md) | How do I get it running and connect a module? |
| [OPERATIONS.md](OPERATIONS.md) | It is running — how do I restart, upgrade, roll back or inspect it? |
| [FIXING.md](FIXING.md) | How do I fix something without leaving it half-fixed? |
| [KNOWN_BUGS.md](KNOWN_BUGS.md) | What is broken now? |
| [FIXED_BUGS.md](FIXED_BUGS.md) | Has something that was fixed come back? |
| [TESTING.md](TESTING.md) | What does the automated suite run, and what does it miss? |
| [MANUAL_TESTS.md](MANUAL_TESTS.md) | How do I check the nine things no script can reach? |
| [ARCHITECTURE.md](ARCHITECTURE.md) | Why are the bus, secrets and webhooks shaped like this? |
| [SCENARIO_SPEC.md](SCENARIO_SPEC.md) | What exactly does a scenario note mean? |
| [SCENARIO_AUDIT.md](SCENARIO_AUDIT.md) | Why is the scenario language shaped like that? |
| [ROADMAP.md](ROADMAP.md) | What should be built next? |
| this file | Which document do I want? |

Per-module detail — payload shapes, what a `write_request` refuses, each
module's own limits — is in `modules/<name>/README.md`. Each check harness
explains what it asserts in its own package doc, `core/cmd/<name>check/main.go`.
Neither is repeated here.

## How this stays thirteen

A document is an **instruction** or it is a **record**. Instructions live here.
A record — a merge plan, a superseded draft, a cleanup that has been run — goes
to `docs/history/`, which is **not in the repository** (`.gitignore`) and not
maintained. Nothing in the tree may cite it: when a document is retired, any
reason the code depended on gets inlined into the code first.

That rule is what stops the pile-up. The test is the table above: a new document
needs a row, and a row needs a question no other row already answers.

## Where the project is

Feature-complete since Plan N, the workflow engine. Everything since has been
stabilisation. `./autotest.sh` is 21 steps — **run it from the repository
root**, because `defectcheck` opens source files by relative path.

**A green run covers less than it looks like**: nine register entries are
unreachable offline, three module harnesses skip their live half without
credentials, and replication is not exercised at all. That difference is exactly
the size of [MANUAL_TESTS.md](MANUAL_TESTS.md).

**Before trusting a workflow run:** a step against Discord, Telegram, Obsidian
or Notepad++ always reports success, because those four publish no result event
([KB-34](KNOWN_BUGS.md#kb-34)); only the AI module gives a real answer. Workflow
steps are not counted by the rule engine's spend limits
([KB-33](KNOWN_BUGS.md#kb-33)). A run interrupted by a restart is abandoned as
failed, not resumed.

## How the pieces fit

Core is an event bus with an HTTP admin API. Modules are separate processes
speaking gRPC. Every module has an **outbound** half that puts events on the bus
and most have an **inbound** half that acts on events from someone else.

- **The outbound halves all work.** Messages and folder changes become events,
  land in the store, and stream to the dashboard.
- **A rule reaches an inbound half.** It publishes into a module's namespace,
  which is what makes the system *send* a message or *write* a note. Off by
  default: `NEXUSCORE_RULES_ENABLED`.
- **A schedule starts one with no inbound event.** A stored cron expression
  fires `scheduler.<name>.fired`. There is no schedules API, so in practice this
  needs Postgres — a memstore Core boots with an empty schedule set.
- **A workflow chains several.** Steps in order, each conditional on the
  previous step's outcome. It is the first component that *waits*, which is why
  every step has a timeout. Read [KB-34](KNOWN_BUGS.md#kb-34) before trusting a
  run that says `done`.
- **A task is how a module says a job is still going** — the interval between
  two events, which an event cannot express. A module opts in by calling
  `CoreService.ReportTaskStatus`. No module does yet, and there is no route to
  read one back.
- **A scenario is a note that becomes behaviour.** Saved in the watched folder,
  it compiles to replies and captures with no restart and no rule.
  [SCENARIO_SPEC.md](SCENARIO_SPEC.md) is the contract.

## The defect register is two files on purpose

"What is broken now" and "what must not come back" are different questions, and
mixing them makes the first unreadable.

| File | Holds |
| --- | --- |
| [KNOWN_BUGS.md](KNOWN_BUGS.md) | The live entries — open, partly fixed, and properties that look like defects |
| [FIXED_BUGS.md](FIXED_BUGS.md) | The closed ones, each with a `defectcheck` case and a *Refuse* section |

**The index in `KNOWN_BUGS.md` lists every entry** and says which file holds the
body. Around twenty Go files cite `docs/KNOWN_BUGS.md KB-N`; the index is what
keeps those citations landing somewhere true. Do not delete a row from it.

Both are executable — `core/cmd/defectcheck` provokes each entry and asserts
what happens now. A **FIXED** entry whose check fails means a fix was undone. An
**OPEN** entry whose check fails means the defect was fixed and the register is
now wrong in the good direction, which misleads exactly as much as the bad one.

## Two documents the source code used to cite

Nine Go files, two migrations and the generated stubs referenced
`docs/NexusCore_Consolidated_Architecture.md` and `docs/architecture-review.md`.
Neither has ever been in this repository. The reasoning they carried was
load-bearing, so it was recovered into [ARCHITECTURE.md](ARCHITECTURE.md) from
the code's own comments, and every citation now points there. That file marks
each section *recovered* or *inferred*.
