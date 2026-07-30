# NexusCore documentation

Six documents, split by what you are trying to do. Start at the top.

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

**The inbound halves are unreachable.** Nothing in a running system can publish
a request into a module's namespace, so you cannot make the system *send* a
Discord message, *write* a note, or *ask* the AI module for a completion. It is
one Core change away — [`KNOWN_BUGS.md` KB-1](KNOWN_BUGS.md#kb-1) has the three
candidate fixes and the trade-off of each.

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

`AUDIT.md` in particular is explicitly scoped "as of the Plan D merge" and its
counts are stale by design. `KNOWN_BUGS.md` carries the current ones.

Per-module detail — event payload shapes, what a `write_request` refuses and
why, each module's own known limits — stays in that module's own README under
`modules/<name>/README.md`. Those are maintained.

## Two documents the source code cites that do not exist

Nine Go files reference `docs/NexusCore_Consolidated_Architecture.md` and
`docs/architecture-review.md` — for the bus design, the secrets design, the
webhook timing-attack reasoning, and "what comes next". Neither file is in this
repo, and neither was here before this folder was created; the references
predate it. If you have copies, this is where they belong. If you do not, the
comments citing them are pointers to nothing and should say so.
`KNOWN_BUGS.md` **KB-21**.
