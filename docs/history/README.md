# history — the per-plan documents these docs were built from

**Not maintained.** Nothing here is corrected when the code changes. Every file
is a snapshot of what was true when a plan merged, kept because the *reasoning*
in it is not reproducible from the code, and because a dozen source comments
still cite it by name.

Read the maintained set in [`../`](../) instead. Come here only to answer
"why was it done that way", never "how does it work now".

## Where each file went

| File | Superseded by | Scope it was written at |
| --- | --- | --- |
| `AUDIT.md` | `../KNOWN_BUGS.md` §A defects, §B risks, §C duplication | **As of the Plan D merge.** Its counts are stale by design. |
| `RUNBOOK.md` | `../OPERATIONS.md` + `../KNOWN_BUGS.md` (§4 traps, §8 defect table) | Pre-Plan-I Core. Describes routes that have since moved. |
| `TESTING.md` | `../TESTING.md` | Pre-Plan-K. The suite has grown from 14 steps to 20 since. |
| `mention.md` | `REFERENCE.md` (also here) | The full per-plan narrative, 2 009 lines. |
| `REFERENCE.md` | nothing — it *is* the reference | Built from `mention.md`. Moved here because it is entirely backward-looking: what each merged plan added, 2 717 lines. `ARCHITECTURE.md` carries the reasoning that is still load-bearing. |
| `PLAN_BDEFGH_MERGE.md` | `../ROADMAP.md` part 1 + `../KNOWN_BUGS.md` | The six module plans, merged as one. |
| `PLAN_C_MERGE.md` | `../ROADMAP.md` part 2 | The web dashboard. |
| `PLAN_I_MERGE.md` | `../ROADMAP.md` part 3 | The rule engine. |
| `PLAN_J_MERGE.md` | `../ROADMAP.md` part 4 | The scheduler. |
| `PLAN_K_MERGE.md` | `../ROADMAP.md` part 5 | The task manager and the test sweep. |
| `PLAN_L_MERGE.md` | `../ROADMAP.md` part 6 | Cluster roles and peers. |
| `PLAN_M_MERGE.md` | `../ROADMAP.md` part 7 | Logical replication / sync. |
| `PLAN_N_MERGE.md` | `../ROADMAP.md` part 8 | The workflow engine. |

## If you followed a citation here

Source comments, module READMEs and `smoke-test.sh` cite these by **bare
filename** — `PLAN_BDEFGH_MERGE.md`, `AUDIT.md`, `mention.md`, `RUNBOOK.md` —
from a time when they sat at the repository root. Those names were deliberately
left alone rather than rewritten across ~30 files, because a bare name in prose
is not a broken link and a mass rewrite of prose is how citations get corrupted.

**Any bare mention of one of the twelve filenames above refers to the copy in
this directory.** The known citation sites:

| Cites | From |
| --- | --- |
| `PLAN_BDEFGH_MERGE.md` | `core/cmd/aicheck/main.go`, `core/cmd/notepadppcheck/main.go`, `core/cmd/obsidiancheck/main.go`, `modules/ai/README.md`, `modules/notepadpp/README.md` |
| `mention.md` | `core/internal/api/cors_test.go`, `smoke-test.sh` |
| `PLAN_M_MERGE.md` | `core/internal/sync/manager_test.go` |
| `AUDIT.md` | `modules/ai/README.md`, `modules/discord/README.md`, `modules/notepadpp/README.md` |
| `RUNBOOK.md` | `modules/notepadpp/README.md` |

If you are already editing one of those files for another reason, updating the
path to `docs/history/<name>` is welcome. Doing it as a standalone sweep is not
worth the diff.
