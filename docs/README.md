# NexusCore documentation

Six documents, split by what you are trying to do. Start at the top.

*Latest merge: Plan K, the task manager — a module can now tell Core that a
slow job is `pending`, `running`, `done` or `failed`, so "is it still going?"
has an answer between the event that started the work and the event that
finished it. Unlike the rule engine and the scheduler it needs **no switch**:
opting in is the module's, done by calling `CoreService.ReportTaskStatus` at
all. Two caveats — no module reports yet, and there is no API to read a task
back, so today that means Postgres and `psql`. See REFERENCE.md "Plan K" for
what it added and ROADMAP.md part 5 for what to do next.*

| If you want to… | Read |
| --- | --- |
| Get it running and connect Discord, Telegram, Obsidian, Notepad++, AI or the dashboard | **[SETUP.md](SETUP.md)** |
| Understand what is broken and what actually fixes it | **[KNOWN_BUGS.md](KNOWN_BUGS.md)** |
| Restart, upgrade, roll back, or work out what a running Core is doing | **[OPERATIONS.md](OPERATIONS.md)** |
| Verify a change — the automated suite and the manual guide | **[TESTING.md](TESTING.md)** |
| Decide what to build next | **[ROADMAP.md](ROADMAP.md)** |
| Look up exactly what a merged plan added, and why | **[REFERENCE.md](REFERENCE.md)** |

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
[`KNOWN_BUGS.md` KB-1](KNOWN_BUGS.md#kb-1) for what that closed and what it did
not. The rule engine is off by default (`NEXUSCORE_RULES_ENABLED`).

**And a schedule is what starts one without an inbound event.** With
`NEXUSCORE_SCHEDULER_ENABLED`, a stored cron expression fires
`scheduler.<name>.fired` on the bus and a rule turns that into a request. The
scheduler has no API yet, so in practice it needs Postgres — a `memstore` Core
starts with an empty schedule set at every boot.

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

## Where these came from

The repo root holds the per-plan documents these were built from. They are kept
as history and are **not** maintained:

| Root file | Now lives in |
| --- | --- |
| `RUNBOOK.md` | `OPERATIONS.md` (operations) + `KNOWN_BUGS.md` (§4 traps, §8 defect table) |
| `AUDIT.md` | `KNOWN_BUGS.md` (§A defects, §B risks, §C duplication) |
| `TESTING.md` | `TESTING.md` |
| `mention.md` | `REFERENCE.md` |
| `PLAN_BDEFGH_MERGE.md` | `ROADMAP.md` part 1 + `KNOWN_BUGS.md` (its defect table) |
| `PLAN_C_MERGE.md` | `ROADMAP.md` part 2 |
| `PLAN_I_MERGE.md` | `ROADMAP.md` part 3 |
| `PLAN_J_MERGE.md` | `ROADMAP.md` part 4 |
| `PLAN_K_MERGE.md` | `ROADMAP.md` part 5 |

`AUDIT.md` in particular is explicitly scoped "as of the Plan D merge" and its
counts are stale by design. `KNOWN_BUGS.md` carries the current ones.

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
