# NexusCore documentation

Six documents, split by what you are trying to do. Start at the top.

*Latest merge: Plan N, the Workflow Engine — a stored `Workflow` turns one
triggering event into an ordered, branching sequence of module requests, where
each step's condition decides whether to proceed based on how the last one went.
Steps go out on the module request topics that already exist
(`module.<id>.<action>_request`), so there is no second control path; a step
that names a result topic waits for the *correlated* answer, with a per-step
timeout, and one that does not is fire-and-forget. Off by default
(`NEXUSCORE_WORKFLOWS_ENABLED`), needs migration `0007_workflows.sql`, and it
shipped with its own API — `GET/POST/PUT/DELETE /api/v1/workflows` plus
read-only `/runs` and `/stats`.

Two things to know before you use it. **A step against Discord, Telegram,
Obsidian or Notepad++ always reports success**, because those four publish no
result event (KB-34) — only the AI module gives a real answer today. And
**workflow steps are not counted by the rule engine's spend limits** (KB-33).
A run interrupted by a restart is **abandoned as failed**, not resumed, with the
step it reached preserved. See REFERENCE.md "Plan N" for what it added and
ROADMAP.md part 8 for what to do next.*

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
| `PLAN_L_MERGE.md` | `ROADMAP.md` part 6 |
| `PLAN_M_MERGE.md` | `ROADMAP.md` part 7 |
| `PLAN_N_MERGE.md` | `ROADMAP.md` part 8 |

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
