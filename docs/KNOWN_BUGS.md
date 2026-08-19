# KNOWN_BUGS — what is still wrong, and what would actually fix it

The **live** register. Every entry here describes behaviour you can still
provoke against today's code: open defects, partly-fixed ones with residue
left, and two properties that look like defects and are not.

Defects that are **fully fixed** have moved to
**[FIXED_BUGS.md](FIXED_BUGS.md)**. They did not stop mattering — each one
still has a regression check in `core/cmd/defectcheck`, and each still carries
the reasoning a future change needs in order not to undo it. They moved so that
this file answers one question only: *what is broken right now.*

**The index below stays complete.** All 65 entries are listed, fixed and live
alike, and the last column says which file holds the body. Source comments
across the tree cite `docs/KNOWN_BUGS.md KB-N`; every one of those still lands
here and is forwarded from this table, so nothing was orphaned by the split.

**This file is executable.** `core/cmd/defectcheck` provokes each entry on
purpose and asserts what actually happens now — it is step 17 of
`./autotest.sh`. Entries marked **FIXED** have a regression check there; if one
fails, a fix was undone. Entries marked **OPEN** have a check asserting the
defect *still happens*; if one of those fails, the defect was fixed somewhere
and this register is now wrong in the good direction, which is as misleading as
being wrong in the bad one. Entries marked **NOT CHECKED** say why.

> `defectcheck` reads source files, so it needs to know where the repository
> is. Run it from the repository root, or set `NEXUSCORE_REPO_ROOT`. Run from
> anywhere else it now **refuses with exit 2 and says so**; it used to report
> the missing files as `FIXED FAIL` on KB-29 and KB-30, which read as three
> fixes having been undone. That was [KB-35](FIXED_BUGS.md#kb-35).

Each entry has the same seven parts, because every one of these has a tempting
non-fix next to it:

- **Symptom** — what you see.
- **Reproduce** — how to see it on purpose.
- **Why** — the mechanism.
- **The fix** — what actually resolves it.
- **Why it works** — the reasoning, not just the change.
- **Why it was not done sooner** — usually a real reason, occasionally not.
- **Where the fix fails, and the mitigation** — every fix has an edge. A fix
  presented without one is a fix nobody has finished thinking about.
- **Refuse** — the workaround that hides it, removes a feature, or moves the
  cliff. Named so nobody reaches for it by accident.

Ordered by how much they block the system doing what it was built for.

## Index — all 65, fixed and live

| Ref | What | Status | Verified by | Body |
| --- | --- | --- | --- | --- |
| [KB-1](FIXED_BUGS.md#kb-1) | Nothing could publish a request into a module's namespace | **FIXED** | `defectcheck`, `smoke-test.sh`, `rulescheck` | FIXED_BUGS |
| [KB-2](FIXED_BUGS.md#kb-2) | No quota or budget cap on rule-driven actions | **FIXED** | `defectcheck` ×2 | FIXED_BUGS |
| [KB-3](FIXED_BUGS.md#kb-3) | `status: running` was a memory, not an observation | **FIXED** | `defectcheck` | FIXED_BUGS |
| [KB-4](FIXED_BUGS.md#kb-4) | Starting a running module wedged it permanently | **FIXED** | `defectcheck` ×2, `smoke-test.sh` | FIXED_BUGS |
| [KB-5](FIXED_BUGS.md#kb-5) | `echo` doubled every event; the store was unbounded | **FIXED** | `defectcheck` ×3 | FIXED_BUGS |
| [KB-6](FIXED_BUGS.md#kb-6) | One SSE client ate the whole shutdown budget | **FIXED** | `defectcheck`, measured live | FIXED_BUGS |
| [KB-7](#kb-7) | Module processes got orphaned | **FIXED** | manual: scripts/manual/windows_test.ps1 — Windows 11, native PowerShell 5.1, 2026-08-02 | here |
| [KB-8](#kb-8) | The bus dropped at 64 events per subscriber, silently | **PARTLY FIXED** | `defectcheck` ×3 | here |
| [KB-9](#kb-9) | Two folder watchers can be pointed at one folder | **FIXED** | `defectcheck`, `folderkit` ×9, `scenario-test.sh` step 14 | here |
| [KB-10](#kb-10) | A dropped subscription is never re-established | **OPEN** | not checked — needs KB-20 | here |
| [KB-11](#kb-11) | `SubscribeEvents` had no readiness signal | **HALF FIXED** | Core sends it; no module waits on it yet | here |
| [KB-12](#kb-12) | The webhook route requires the admin token | **OPEN, BY DECISION** | `defectcheck` asserts it is still open | here |
| [KB-13](FIXED_BUGS.md#kb-13) | An in-process module's `Start` context died with the response | **FIXED** | `defectcheck` | FIXED_BUGS |
| [KB-14](FIXED_BUGS.md#kb-14) | Startup was serial and preceded the listener | **FIXED** | measured live: 13 ms vs 15 s | FIXED_BUGS |
| [KB-15](#kb-15) | Nothing restarts a module that failed or died | **OPEN** | not checked — not built | here |
| [KB-16](#kb-16) | `pgstore` does not run its own migrations | **FIXED** | `nexuscore/deploy/migrations` ×2, `TestMigrateRefusesAnEmptyFS` ×2 — 2026-08-10; manual: `nexuscore setup` against an empty postgres:16, twice — Windows 11, 2026-08-19 | here |
| [KB-17](#kb-17) | Losing `NEXUSCORE_SECRETS_KEY` is unrecoverable | **BY DESIGN** | n/a | here |
| [KB-18](FIXED_BUGS.md#kb-18) | Module ids were unvalidated | **FIXED** | `defectcheck` | FIXED_BUGS |
| [KB-19](FIXED_BUGS.md#kb-19) | `store.Store` carried two unrelated responsibilities | **FIXED** | compiles; no behaviour to check | FIXED_BUGS |
| [KB-20](#kb-20) | Six near-identical modules and seven near-identical harnesses | **PARTLY FIXED** | `modulekit`/`folderkit` shipped; lifecycle still ×5 | here |
| [KB-21](FIXED_BUGS.md#kb-21) | Cosmetic: error prefixes, body messages, stale comments, missing docs | **FIXED** | `defectcheck` ×2 | FIXED_BUGS |
| [KB-22](#kb-22) | A rename is two uncorrelated events | **OPEN** | module-level, documented | here |
| [KB-23](#kb-23) | Watch coverage gaps: network shares, queue overflow, bulk moves | **OPEN, PARTLY INHERENT** | inherent to OS notification | here |
| [KB-24](#kb-24) | Payload conventions disagree across modules | **OPEN** | design finding | here |
| [KB-25](#kb-25) | `SaveRecord`/`ListRecords` have no real consumer | **OPEN** | unit-tested only | here |
| [KB-26](#kb-26) | The keyring secrets list only shows keys written through the API | **BY DESIGN** | n/a | here |
| [KB-27](#kb-27) | Message length is not pre-validated in either chat module | **OPEN, MINOR** | costs one request | here |
| [KB-28](#kb-28) | AI token usage is discarded, so no spend cap can be denominated in money | **OPEN** | blocks a real budget | here |
| [KB-29](FIXED_BUGS.md#kb-29) | `autotest.sh` failed a green tree and blamed another run's output | **FIXED** | reproduced live, then `defectcheck` | FIXED_BUGS |
| [KB-30](FIXED_BUGS.md#kb-30) | `OPERATIONS.md` described a Core that had not existed for three plans | **FIXED** | `defectcheck` ×2 | FIXED_BUGS |
| [KB-31](#kb-31) | `?limit=` silently returns 100 while three other places promise "no limit" | **PARTLY FIXED** | `defectcheck` | here |
| [KB-32](FIXED_BUGS.md#kb-32) | Migrations added after the first `docker compose up` are never applied | **FIXED** (docs) | manual: scripts/manual/docker_test.sh — Windows 11, Docker Desktop, postgres:16, 2026-08-02 | FIXED_BUGS |
| [KB-33](#kb-33) | A workflow step bypasses the rule engine's spend limits | **OPEN** | `defectcheck` asserts it is still open | here |
| [KB-34](#kb-34) | A fire-and-forget step reports success for a stopped module | **OPEN, BY DECISION** | `defectcheck` asserts it is still open | here |
| [KB-35](FIXED_BUGS.md#kb-35) | `defectcheck` reported a missing file as a regression | **FIXED** | `root_test.go` ×5, `autotest.sh` step 17 ×2 | FIXED_BUGS |
| [KB-36](FIXED_BUGS.md#kb-36) | A crash mid-write to the secrets file lost every credential | **FIXED** | `secrets` package tests ×13 | FIXED_BUGS |
| [KB-45](FIXED_BUGS.md#kb-45) | A module's identity was compiled in, so one template could not serve two instances | **FIXED** | `identity_test.go` ×5, `scenario-test.sh` ×4, six module harnesses | FIXED_BUGS |
| [KB-46](#kb-46) | Nothing stopped a second copy of one Core running the same modules | **PARTLY FIXED ×2** | `instance` tests ×12, `scenario-test.sh` ×2; orphan adoption open, cross-machine deferred | here |
| [KB-47](FIXED_BUGS.md#kb-47) | A workflow test's own noise evicted the event it was waiting for | **FIXED** | `-count=20`: 7/20 fail before, 0/20 after | FIXED_BUGS |
| [KB-48](FIXED_BUGS.md#kb-48) | `scenario-test.sh` compared a Windows pid against bash's job number | **FIXED** | step 20 prints the pid it matched | FIXED_BUGS |
| [KB-49](FIXED_BUGS.md#kb-49) | A write request with no `content` field wrote an empty file over your data | **FIXED** | `defectcheck`, `scenario-test.sh` step 9 | FIXED_BUGS |
| [KB-50](FIXED_BUGS.md#kb-50) | A module's settings were compiled in, so two instances shared one folder | **FIXED** | `defectcheck`, `modulekit` tests, `scenario-test.sh` step 11 | FIXED_BUGS |
| [KB-51](FIXED_BUGS.md#kb-51) | A lock naming a recycled pid refused every future boot | **FIXED** | `defectcheck`, `instance` tests ×2 | FIXED_BUGS |
| [KB-52](FIXED_BUGS.md#kb-52) | Running the test suite wrote into the developer's real credential store | **FIXED** | `defectcheck`, `scenario-test.sh` step 2 | FIXED_BUGS |
| [KB-53](#kb-53) | Deleting a note does not turn its scenario off | **OPEN** | `scenario-test.sh` step 15 provokes it | here |
| [KB-37](#kb-37) | `memstore` and `pgstore` answer the same list query in different orders | **FIXED** | `memstore` tests, manual: `go test` — Windows, 2026-08-03 | here |
| [KB-38](#kb-38) | Replacing the secrets file fails on Windows while anything is reading it | **FIXED** | `TestSaveIsAtomic` — Windows, 2026-08-03 | here |
| [KB-39](#kb-39) | Two tests asserted POSIX behaviour on every platform, and failed on Windows | **FIXED** | `go test` — Windows, 2026-08-03 | here |
| [KB-40](#kb-40) | The three live harnesses reported a module's start failure without its reason | **FIXED** | manual: `discordcheck` against a real bot — Windows, 2026-08-03 | here |
| [KB-41](#kb-41) | Four dev-server advisories in `vite`/`esbuild` with no fix in the 5.x line | **OPEN, ACCEPTED** | `npm audit` — Windows, 2026-08-03 | here |
| [KB-42](#kb-42) | §5's checklist failed the dashboard for keeping the admin token out of browser storage | **FIXED** | manual: §5 run — Windows, 2026-08-03 | here |
| [KB-43](#kb-43) | The web mock published module lifecycle events that a real Core never emitted | **FIXED** | `admin_lifecycle_test.go` ×4, manual: §5 Part B — Windows, 2026-08-04 | here |
| [KB-44](#kb-44) | §6's setup built two databases that could not replicate to each other | **FIXED** (docs) | manual: §6 run — Windows 11, Docker Desktop, postgres:16, 2026-08-04 | here |
| [KB-54](#kb-54) | The SSE stream sent no byte until the first event, so the dashboard read `connecting…` against a connected Core | **FIXED** | `defectcheck`, manual: §5 Part B — Windows, 2026-08-07 | here |
| [KB-55](#kb-55) | KB-44's fix to §6 was lost in a rewrite, and the `psql` form it warned about still ran §8 and §9 | **FIXED** (docs) | manual: §6, §8.2, §8.3 — Windows, Git Bash, psql 16.14, 2026-08-07 | here |
| [KB-56](#kb-56) | §8.4's documented workflow body was one the API refuses, and nothing checked any documented body | **FIXED** | `defectcheck`, manual: §8.4 — Windows, 2026-08-07 | here |
| [KB-57](#kb-57) | §9's preflight failed a working Discord bot, and told you to paste a folder path with someone else's username in it | **FIXED** | manual: §9.1 — Windows, live bot, 2026-08-07 | here |
| [KB-58](#kb-58) | Eight command blocks across five documents could not work when pasted | **FIXED** | `defectcheck` (`bash -n` over all 98 blocks), manual: §9.2 — Windows, 2026-08-08 | here |
| [KB-59](#kb-59) | §9 never stored the tokens its modules read, §8's leftovers flooded its only output, and its checks were unrunnable | **FIXED** (docs) | manual: §9.2–§9.4 — Windows, live Core, 2026-08-08; the fixed blocks replayed against a real Core | here |
| [KB-60](#kb-60) | A unit test asserting "nothing is set" read the operator's own exported variable, and §6's teardown left two more behind | **FIXED** | `go test` with the variables exported, before and after; manual: `./autotest.sh` after §9 — Windows, 2026-08-08 | here |
| [KB-61](#kb-61) | §9.5 ran in a window that had none of its variables, so it wrote to the filesystem root; and §9 never said a folder census is opt-in | **FIXED** | `defectcheck`, and the census chain replayed with the setting off and on — 2026-08-09 | here |
| [KB-62](#kb-62) | A stale `NEXUSCORE_DATABASE_URL` made the `pgstore` tests and `onecheck` report an absent database as a defect in the code | **FIXED** | `defectcheck` ×2, the suite run with the variable unset / unreachable / unresolvable / answering-but-not-PostgreSQL — 2026-08-10 | here |
| [KB-63](FIXED_BUGS.md#kb-63) | Every document told you to build module binaries that no longer exist | **FIXED** | `defectcheck`, `windows_test.ps1` 5/5 — Windows 11, 2026-08-19 | FIXED_BUGS |
| [KB-64](FIXED_BUGS.md#kb-64) | Git Bash rewrote the secrets key, and Core blamed the operator | **FIXED** | `secrets` tests ×4, `scenario-test.sh` 42/42 — Windows 11, 2026-08-19 | FIXED_BUGS |
| [KB-65](FIXED_BUGS.md#kb-65) | Two documents were deleted with fifty-three references still pointing at them | **FIXED** | `defectcheck` ×5 | FIXED_BUGS |

## The live worklist

Thirty-nine entries have their body in this file; eighteen of those still have
something left to do. If you are picking work up, these are the only ones:

| Blocks a real use | Ref |
| --- | --- |
| A module that dies stays dead, and a dropped subscription is never re-established | [KB-10](#kb-10), [KB-15](#kb-15) |
| Money can be spent without a ceiling that knows about money | [KB-28](#kb-28), [KB-33](#kb-33) |
| A workflow run can report success that did not happen | [KB-34](#kb-34) |
| Two watchers on one folder, and renames that arrive as two events | [KB-9](#kb-9), [KB-22](#kb-22) |
| The bus still drops past the buffer, and `?limit=` still lies below zero | [KB-8](#kb-8), [KB-31](#kb-31) |
| A deleted note goes on answering as if it were still there | [KB-53](#kb-53) |
| Core adopts a module process it never spawned, and two Cores on one database are uncoordinated | [KB-46](#kb-46) |

---

## KB-7
### Module processes got orphaned

**Status: FIXED**, both halves. The Unix process group is exercised by every
module harness on every run. The Windows job object was verified by hand —
`scripts/manual/windows_test.ps1`, Windows 11, native PowerShell 5.1,
2026-08-02, five checks including the one that matters: `taskkill /F` on Core
killed the module with it. [MANUAL_TESTS.md §3](MANUAL_TESTS.md) is the
procedure.

*This entry read PARTLY FIXED long after the index row had been updated with
the run that closed it. The index was right and the body was stale — which is
the failure the index exists to prevent, in the one direction nobody checks.*

**Symptom.** Core is gone and `bin/obsidian` is still running, still holding its
port, still watching, and failing every publish. Nothing warns you.

**Reproduce.** Any of: `kill -9` on Core; Core exiting because the HTTP port was
taken; the wedged-module case in KB-4.

**Why.** Spawned modules were ordinary child processes with no process-group
kill and no parent-death signal. The bind-failure path was sharpest: `run`
returned *before* `StopAll`, so Core exited 1 with its children still running.
Windows makes this the normal case rather than the exception: there is no
SIGTERM, so Core only unwinds on a console Ctrl+C.

**The fix.** Three parts:

- `StopAll` now runs from a `defer` in `run()`, so **every** exit path stops
  modules — including the bind failure, which is now also reported with the
  port named.
- Unix (`reap_unix.go`): the child gets its own process group (`Setpgid`), and
  teardown signals the whole group, so a module that spawned helpers does not
  leave them behind.
- Windows (`reap_windows.go`): the child is assigned to a **job object** with
  `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`. When Core's process exits for any
  reason its handles close, the job closes, and the kernel terminates
  everything in it.

**Why it works.** The `defer` covers the paths Go controls. The job object
covers the paths it does not: it is enforced by the kernel, so it holds even
when no Go code runs on the way out — which is precisely the `kill -9` /
Task Manager / closed-console case that the graceful path can never cover.

**Why it was not done sooner.** The graceful path works, and every test
exercises the graceful path. This only shows up when something goes wrong in a
way tests do not simulate.

**Where the fix fails, and the mitigation.**

- **The Windows job object needs a Windows host to mean anything.** It
  compiles under `GOOS=windows` and nothing else can observe it. Verified on
  Windows 11 on 2026-08-02 and again on 2026-08-19 — `taskkill /F` on Core took
  the spawned module with it, and Core's own port was released. The 2026-08-19
  run also found that `windows_test.ps1` had been failing at check 2 since the
  one-binary change and proving nothing ([KB-63](FIXED_BUGS.md#kb-63)), so the
  gap between the two dates is unverified. *Mitigation:* if
  `AssignProcessToJobObject` fails at runtime the module still starts and a
  warning names it — a lost guarantee, not a broken module. Re-run
  `scripts/manual/windows_test.ps1` after anything that touches spawning.
- **A module attached by `_ADDR` rather than spawned is not covered at all.**
  Core did not start it and does not own it. *Mitigation:* correct behaviour;
  whoever started it owns stopping it.
- **`Setpgid` changes signal delivery**: a console Ctrl+C no longer reaches
  modules directly, only Core. *Mitigation:* deliberate — Core's handler stops
  them in order. But a module that relied on receiving Ctrl+C itself would
  change behaviour.

**Refuse.** Telling operators to `pgrep` and kill leftovers as *the answer*. It
is a fine emergency procedure and a poor design:

```bash
pkill -f 'bin/(obsidian|notepadpp|ai|discord|telegram|ping)'
```

---

## KB-8
### The bus dropped at 64 events per subscriber, silently

**Status: PARTLY FIXED.** The silence is fixed and now reaches over HTTP. The
drop itself is by design and stays.

**Symptom.** Events were missing. No error, no log line, no metric.

**Why.** `eventbus.New(0)` gives every subscriber a 64-event buffer and **drops
rather than blocks** when it is full — per subscriber. Each SSE client is one
subscriber; each module's `SubscribeEvents` is one; the rule engine is one.

**The fix.** Make the drop observable, which was always the first step:

- `Subscription.Dropped()` — per-subscriber count.
- `Bus.Stats()` — pattern, buffer occupancy, capacity and drops for every live
  subscription.
- `Bus.Dropped()` — process total.
- A `Warn` log on the **first** drop per subscriber and every 1000th after.

**Why it works.** The policy was never the bug — an event bus that could stall a
webhook handler because one subscriber fell behind would turn one module's
problem into a Core-wide outage, which is the exact failure the
separate-process design exists to prevent. What made it a defect was that you
could not tell it had happened. The first drop is the transition from "fine" to
"losing events" and is always reported; the 1000th-drop rate limit matters as
much as the log line, because a subscriber that has fallen behind drops
*continuously* and logging every drop would bury the log in the one situation
where it is worth reading.

**Why it was not done sooner.** The trade-off was documented in the code, which
made it feel handled. Documented is not observable.

**Where the fix fails, and the mitigation.**

- **Events are still lost.** *Mitigation:* none, by design. What you get is
  knowing. The rule engine is the first subscriber whose dropped event means an
  action did not happen — that is the sharpest case and it is why this
  mattered.
- ~~**Nothing exposes the counters over HTTP.**~~ **Done.**
  `GET /api/v1/bus` reports the process total and one entry per live
  subscription — pattern, buffered, capacity, drops. It is the question
  `/api/v1/rules/budget` and `/api/v1/scenarios/stats` answer for their
  components: *why did something not happen*, answerable without a log on a
  machine you may not be on. The number worth watching is **buffered against
  capacity**: a subscriber near its ceiling is the one about to start dropping,
  before `dropped` moves at all.
- **A drop before you subscribed is not yours and is not counted for you.**
  *Mitigation:* documented on `Subscription.Dropped` — it is a lower bound on
  "events you did not see".

**Refuse.** Raising the buffer to a big number and calling it done — a bigger
buffer is a bigger cliff. And refuse making `Publish` block: that trades this
problem for a worse one, and `defectcheck` asserts the policy has *not* changed.

---

## KB-9
### Two folder watchers can be pointed at the same folder

**Status: FIXED**, including the half this entry said no check could reach.

**Symptom.** Every save produces two events on two topics, and each module
announces the other's writes.

**Why.** `modules/obsidian` and `modules/notepadpp` are the same watcher under
two names, and each self-write guard is **per-process** — it suppresses that
module's own writes and knows nothing about its twin's. Nothing in the design
said which module owns a folder, and nothing checked for overlap at startup.

**Why it was worse than it looked.** With KB-1 fixed the loop is *writable*: a
rule answering `module.obsidian.note_changed` with a
`module.notepadpp.write_request` and a rule doing the reverse is an unbounded
write loop across two modules, and it takes two `POST`s. **The rule engine's
chain-depth bound does not save you** — the bound counts hops through the
engine, and this chain *leaves* the engine on every pass (engine → module →
filesystem → module → engine), so each `note_changed` arrives as a fresh depth-0
event.

**The fix.** A claim marker **inside the folder**: `.nexuscore-folder-owner`,
naming the module id, host, pid and time. A folder module takes it at Start,
before anything is watched, and refuses to start if a *different* module holds
it. `proto/modulekit/folderkit/owner.go`.

**Why it works, and why it is not the fix this entry originally proposed.** The
original candidate was a startup check comparing resolved paths, and this entry
named four things that defeat it — symlinks, bind mounts, case-insensitive
filesystems, network paths spelled two ways — plus one it called unreachable:
two *Cores* on one synced folder, where "no per-process check ever sees the
other".

All five fall away once the check is not about paths at all. Every spelling of a
folder reaches the same directory, so every spelling finds the same marker;
there is nothing to normalise. And a synced folder syncs the marker, so the Core
on the other machine does see it — the medium that made the second case
impossible for a path check is the medium that makes it work here. A claim from
another host is refused whatever its pid says, because a pid from another
machine means nothing locally.

It is `core/internal/instance`'s shape (KB-46, KB-51) one layer down: a record
naming the holder, a liveness check, and a dead holder reclaimed rather than
left to be deleted by hand. The marker's name starts with a dot, so the watchers
ignore it and claiming a folder produces no event of its own.

**A holder is dead when its pid is gone *or recycled*.** The first version of
this took `processAlive` alone, which was `instance`'s check from before KB-51 —
the copy was made from the wrong side of that fix. A marker survives a crash or
a power loss, and pids are not unique over time, so after a reboot the recorded
pid very likely belongs to something ordinary and the module refused to start
forever, naming a pid that was not NexusCore. `liveOwner` now compares the
holder's `claimed_at` against the process's own start time, exactly as
`instance` does, with the same 30-second tolerance and the same "a zero time is
not evidence of reuse" guard.

**Why it was not done sooner.** The obstacle this entry named was real: a
Core-side check would mean Core reading `NEXUSCORE_OBSIDIAN_VAULT_PATH` and so
knowing what a module's settings *mean*, which is the seam the design avoids.
The answer was that the check does not belong in Core at all. The module knows
its own folder; the folder is where the claim goes.

**Where the fix fails, and the mitigation.**

- **The same module id claiming twice is allowed**, because that is a restart.
  Two *instances* named `notes-a` and `notes-b` are different ids and are
  refused correctly; two Cores each running an instance called `notepadpp` on
  one synced folder are refused by the host check. What is not caught is one
  machine running two processes under one id, which KB-46's instance lock
  already refuses one layer up.
- **A folder that cannot be written to cannot be claimed.** A read-only folder
  now fails at Start rather than being watched. *Mitigation:* that is arguably
  correct — these modules write into their folder by design — but it is a
  behaviour change for a read-only watch, and it is stated here rather than
  discovered.
- **A crash on machine A leaves a claim that machine B cannot reclaim.** No
  liveness check crosses hosts, and `claimed_at` is written once at Start and
  never refreshed, so there is no freshness signal to fall back on either.
  *Mitigation:* the refusal names the file and says it can be removed, which is
  the one case where deleting the marker is the right answer. Giving machine B
  a real answer needs the holder to refresh `claimed_at` on a timer; that is a
  heartbeat, and it is not built.
- **The staleness check is best-effort on non-Linux Unix.** `processStartedAt`
  reads `/proc/<pid>/stat`, which macOS and the BSDs do not have, so there it
  answers "unknown" and the check falls back to the bare pid — the pre-KB-51
  behaviour on the platforms this does not run on in practice. Windows uses
  `GetProcessTimes` and needs no fallback.

**Refuse.** Making the self-write guard shared between the two modules in one
process. It fixes the single-machine case, hides the design question, and does
nothing for two Cores — which is exactly the half this fix reaches.

Also refuse copying a liveness check a third time. Two copies of
`processAlive`/`processStartedAt` now exist — `core/internal/instance` and
`proto/modulekit/folderkit` — because a module may not import `core/internal`,
and this entry is what a stale copy costs. KB-20 carries that.

**Verified by** `defectcheck` (KB-9), nine checks in `proto/modulekit/folderkit`
including the symlink, other-host, recycled-pid and no-claim-time cases, and
`scenario-test.sh` step 14: two modules pointed at one folder, exactly one
starts, and the reason is in both the module list and the log. The recycled-pid
check was verified by removing the comparison, flipping it, and dropping its
zero-time guard in turn — three mutations, each caught by a different check.

---

## KB-10
### A dropped `SubscribeEvents` stream is never re-established

**Status: OPEN.** Blocked on KB-20.

**Symptom.** Core restarts, or the stream drops; the module's inbound half goes
permanently silent while its outbound half keeps publishing — and `HealthCheck`
still says healthy for four of the five modules.

**Why.** All five modules' watch goroutines exit when the stream ends, and
nothing restarts them. The AI module at least reports it, because its health
includes its subscription. Discord, Telegram, Obsidian and Notepad++ do not:
their health covers the connection or the watch, not the subscription, so half
the contract dies invisibly.

**The fix.** Resubscribe-with-backoff in the shared module-side helper (KB-20),
so it is fixed once for every module.

**Why it is not done.** It is one fix in six places until KB-20 exists, and six
copies of a retry loop is exactly the drift KB-20 warns about. Doing it now
would make KB-20 harder.

**Where the fix fails, and the mitigation.**

- **Resubscribing loses whatever was published while the stream was down.** The
  bus does not replay. *Mitigation:* a module that cares must reconcile from
  the store on resubscribe — which nothing currently does, and which is the
  same gap as KB-25.
- **A backoff loop against a Core that is genuinely gone is a busy module doing
  nothing forever.** *Mitigation:* cap the backoff and surface the state
  through `HealthCheck`, which KB-3 now actually polls.

**Meanwhile:** restart the module (`POST /api/v1/modules/{name}/start`) — after
reading KB-4; with the guard in place you must `stop` first.

**Refuse.** Widening each module's `HealthCheck` to cover its subscription.
That converts a silent failure into a visible one without fixing it, and
multiplies the work by the number of modules.

---

## KB-11
### `SubscribeEvents` had no readiness signal

**Status: HALF FIXED.** Core sends the signal; no module waits on it yet.

**Symptom.** An event published in the microseconds after a module's `Start`
returns reaches nobody.

**Why.** The module's `SubscribeEvents` call returns a stream as soon as the RPC
is *sent*; Core's handler — which is what actually calls `Bus.Subscribe` — may
not have run yet. There was nothing in the contract to wait for.

**Evidence it is real:** `aicheck` hit it intermittently, and `obsidiancheck`
and `notepadppcheck` both republish on a timer for exactly this reason. Three
harnesses working around the same gap is a design signal, not three
coincidences.

**The fix (Core half, done).** Core's `SubscribeEvents` handler calls
`grpc.SendHeader` with `nexuscore-subscribe-ready: 1` immediately after
`Bus.Subscribe` returns. A module blocks on `stream.Header()` and knows the
subscription exists.

**Why it works, and why this option.** It is **opt-in by construction**: a
module that never reads the header is completely unaffected. The alternative —
a sentinel first `Event` — would have required every module to know to skip it,
which is a contract change for everyone to fix a race that only publishers
care about.

**What is left.** No module reads the header yet, so no module is actually
protected. That is a per-module change, and it is the same six-places problem
as KB-10 — worth doing in the KB-20 helper.

**Where the fix fails, and the mitigation.**

- **A module that blocks on `stream.Header()` forever if Core never sends it**
  — an older Core, or a proxy that strips headers. *Mitigation:* wait with a
  timeout and proceed; the race is microseconds wide, so proceeding is what
  happens today anyway.
- **It says the subscription exists, not that any particular event was
  received.** *Mitigation:* that is all it claims. Anything stronger needs
  replay, which the bus does not do.

**Refuse.** Sleeping after `Start`. And refuse treating "every publisher
republishes forever" as the design — that is a harness affordance for a gap in
the contract.

---

## KB-12
### The webhook route requires the admin token, so third parties cannot use it

**Status: OPEN, BY DECISION.** `defectcheck` asserts it is still open, so this
stays deliberate rather than drifting.

**Symptom.** A correctly-signed webhook from an outside service is rejected with
`{"error":"unauthorized"}`.

**Reproduce** — same body, same valid signature, with and without the token:

```console
$ curl -s -X POST -H "$AUTH" -H "X-NexusCore-Signature: $SIG" -d "$BODY" $U/api/v1/webhooks/notepadpp
{"id":"63cf1065…","topic":"webhook.notepadpp"}

$ curl -s -X POST         -H "X-NexusCore-Signature: $SIG" -d "$BODY" $U/api/v1/webhooks/notepadpp
{"error":"unauthorized"}
```

**Why.** `auth.Middleware` wraps the **whole** handler in `main.go`, and exempts
only `GET /healthz` and CORS preflight. The webhook route is inside that wrap,
so it needs the admin bearer token *and* a valid HMAC signature.

**Why it matters more now.** With KB-1 fixed, a webhook can drive a module
through a rule. The route's reachability is now the difference between "an
outside service can trigger automation" and "only something holding your admin
token can".

**Why it was not fixed here.** It is a **security decision, not a defect
report**, and it is not mine to make silently. Exempting the route widens the
unauthenticated attack surface from one liveness endpoint to one that publishes
onto the bus; leaving it makes the HMAC machinery's implied promise false. The
two options are:

1. **Exempt the route** and let the signature do its job. Correct if webhooks
   are meant to be reachable by outside services.
2. **Keep it and drop the promise** — say in the docs that webhooks are an
   internal ingestion route, and that the signature is defence-in-depth rather
   than the primary control.

**Where option 1 fails, and the mitigation.** An exempt route is reachable by
anyone who can reach the port, so the HMAC becomes the only control:
`NEXUSCORE_WEBHOOK_SECRET` becomes a credential of the same weight as the admin
token, and its rotation story (there isn't one) becomes load-bearing. It also
becomes a free unauthenticated way to fill the store — *mitigation:* rate-limit
the route, and note KB-5's cap now bounds memory growth.

**Refuse.** Leaving it ambiguous. Whichever is chosen, write it down next to
the route.

---

## KB-15
### Nothing restarts a module that failed at start, and nothing notices one that dies

**Status: OPEN.** Its two prerequisites (KB-3, KB-4) are now fixed.

**Symptom.** A module that failed to start stays failed until someone notices. A
folder on a removable drive goes away, the module goes unhealthy, and it never
recovers on its own even after the folder comes back — its watch is gone.

**Why.** `StartAll` isolates the failure and Core keeps serving, which is
correct. Recovery is a manual `stop` then `start`.

**The fix.** A supervised-restart policy, as a plan of its own: backoff, a
failure budget, and a rule for what "dead" means. **Both prerequisites are now
in place** — KB-3 makes "dead" answerable, and KB-4's guard means automatic
restart will no longer automate the wedge.

**Why it is not done.** It is a policy question with no obviously right answer:
how many failures before giving up, whether an unhealthy module should be
restarted or only a stopped one, and what happens to in-flight work. Guessing
at that in the middle of a defect sweep would produce a restart loop nobody
asked for.

**Where the fix will fail, and the mitigation.**

- **Restarting a module that is unhealthy for an external reason** — a network
  share that is down — is a restart loop that fixes nothing and hides the
  cause. *Mitigation:* a failure budget with exponential backoff, and stop
  restarting after N attempts rather than forever.
- **Restarting a module mid-work loses that work.** Particularly the AI module,
  where a completion in flight has already been paid for. *Mitigation:* keep
  the AI module's distinction — a failed completion is deliberately not
  retried.

**Refuse.** Retry loops bolted into individual modules. Plans D–H were each
explicitly told not to, and the reason holds: a module cannot know whether
restarting is safe.

---

## KB-16
### `pgstore` does not run its own migrations

**Status: FIXED.** `nexuscore setup` applies the schema; `pgstore.Migrate` is
the code; and the half that had never run has now run. What each half rests on:

| Half | State |
| --- | --- |
| The binary carries its own schema | **Closed.** `deploy/migrations` is a Go package embedding its own `*.sql`, so a deployed binary needs nothing unpacked beside it. Held by `nexuscore/deploy/migrations`' tests and by `TestMigrateRefusesAnEmptyFS` |
| Ordering, one transaction per file, idempotency | **Closed by construction and checked.** Filename order; `applyOne` commits or rolls back one file; every file is measurably re-runnable, asserted by `TestMigrationsStayIdempotent` |
| The SQL actually applying to a live PostgreSQL | **Closed.** `nexuscore setup -database-url` run against an empty `postgres:16` database on 2026-08-19: `migrations   7 applied, 0001_init.sql through 0007_workflows.sql`, and the seven tables present afterwards. Run a second time it reported the same seven applied, said `nexuscore.json already had everything; nothing was changed`, and left the generated admin token and webhook secret byte-identical. `scripts/manual/pg_test.sh` 13/13 and the `pgstore` integration tests then ran against the same server rather than skipping |

**The command that closed it**, from the repository root on a machine with
Docker — re-run it after any change to `deploy/migrations`:

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
/tmp/nexuscore setup -database-url "postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable"
# expect: migrations   7 applied, 0001_init.sql through 0007_workflows.sql
# then run it a second time — it must say 7 applied again and change nothing,
# which is the idempotency the missing schema_migrations table rests on.
NEXUSCORE_DATABASE_URL="postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable" \
  go test nexuscore/core/internal/store/pgstore/...
# expect: ok, with the seven integration tests running rather than skipping
```

**The original entry follows, because its reasoning is what the fix was built
against.**

**Status when written: OPEN.** Not fixed then, and the honest reason was that it
could not be tested.

**Symptom.** Setting `NEXUSCORE_DATABASE_URL` against a fresh database fails at
boot.

**Why.** Every file in `deploy/migrations/` — now `0001_init.sql` through
`0006_module_records_sync.sql` — is an operator step. Core's error messages say
so, which is the only thing saving this from being worse, and there are now
several of them: the rule engine, the scheduler and the Sync Manager each name
their own file when it is missing.

The Sync Manager makes this worse in one specific way worth knowing about. Its
migration has to be applied on **every node**, subscriber as well as publisher,
because logical replication matches columns by name. A subscriber missing
`sync_scope` does not fail at boot — it fails in its apply worker, a background
process whose errors reach only the PostgreSQL log, and the visible symptom is
a table that stays empty. Core checks for the column at startup and refuses
rather than let that happen, which converts the worst case into the ordinary
one, and does not make the migration any less manual.

**The fix.** A migration runner: a `schema_migrations` table, migrations
embedded in the `pgstore` binary with `go:embed`, applied either by an explicit
`nexuscore -migrate` command or at startup behind
`NEXUSCORE_DB_AUTO_MIGRATE=true`.

**Why it would work.** Embedding makes the binary self-sufficient (a deployment
does not need the repo's `deploy/` directory), and a tracking table makes it
idempotent and ordered. The explicit flag keeps schema change a decision rather
than something that happens on every restart.

**Why it was not done.** `go:embed` cannot reach outside its package directory,
so the SQL would have to be *copied* into `core/internal/store/pgstore/` with
`deploy/migrations/` kept for docker compose — two copies that will drift
unless a test asserts they are byte-identical. That is all buildable. What is
not available here is a PostgreSQL to run it against, and shipping an untested
migration runner is worse than shipping a documented manual step: the failure
mode of a broken migration runner is a half-migrated production database.

> **Both halves of that paragraph turned out to be answerable, and the way they
> were answered is worth keeping.**
>
> *The two copies were a false choice.* `go:embed` cannot leave its package
> directory — but which directory is a package is a decision, not a fact.
> Declaring `package migrations` **in** `deploy/migrations/` makes the directory
> compose mounts and the directory the binary embeds the same directory, so
> there is nothing to copy and nothing to keep byte-identical. It cost one
> `go.mod` and one line in `go.work`. The postgres image ignores the `.go` file.
>
> *The tracking table was too.* KB-16 proposed `schema_migrations` because the
> usual migration is not safe to run twice. These are: all seven files were read
> before the runner was written, and every statement is `IF NOT EXISTS`, `ADD
> COLUMN IF NOT EXISTS`, or `REPLICA IDENTITY USING INDEX`, which sets a value.
> A tracking table would not prevent a failure — it would add one, because it is
> a second account of the schema that can disagree with the schema, and the
> interesting disagreement (a row claiming 0004 ran, against a database restored
> from before it) makes the runner skip the migration that is actually missing,
> silently. The property the design rests on is asserted rather than assumed:
> `TestMigrationsStayIdempotent` fails on a bare `CREATE`, and it was verified by
> introducing one.
>
> *What could not be answered here is still the same thing.* No PostgreSQL. The
> runner has never applied a statement to a live server, and the table above says
> so rather than counting the code as done.

**Where the fix will fail, and the mitigation.**

- **Two copies of every `.sql` file.** *Mitigation:* a test that reads both
  directories and asserts byte equality; it fails the moment they diverge.
- **Auto-migrate on startup races two Cores starting together.** *Mitigation:*
  take a Postgres advisory lock around the run.
- **A migration that fails halfway leaves an unknown schema.** *Mitigation:*
  one transaction per migration, recorded only on commit.

**Refuse.** Auto-creating tables ad hoc from the store code. That is how schemas
drift between deployments.

---

## KB-17
### Losing `NEXUSCORE_SECRETS_KEY` is unrecoverable

**Status: BY DESIGN.** A property, not a defect. What was missing is the
operational half.

**Symptom.** Every secret in the file backend is permanently unreadable.

**Why.** The file store encrypts with that key and nothing else. There is no
escrow, no passphrase derivation, no recovery path — deliberately.

**The fix (operational).** Say it loudly at the point of use, and document
rotation: write the new key, re-`PUT` every secret, verify, retire the old
file. The values themselves cannot be migrated — you need the originals.

**Where that fails, and the mitigation.** Rotation requires knowing every
secret's *value*, and the API deliberately never returns one. *Mitigation:*
rotation is really re-provisioning; treat the upstream credential source (the
Discord developer portal, the provider console) as the system of record.

**Refuse.** Deriving the key from something "convenient" like the hostname or
the admin token. That trades an unrecoverable key for a guessable one.

---

## KB-20
### Six near-identical modules and seven near-identical harnesses

**Status: PARTLY FIXED**, and still the blocker for two other entries.

**What has shipped.** `proto/modulekit` holds the spawn env-var names, the "who
am I" resolution and `Serve`; all six modules import it. `proto/modulekit/
folderkit` holds the folder payload shapes, the op vocabulary, the path rules,
the atomic write, the read, the census and the self-write guard — measured in
lines carried *twice*: `guard.go` 56 → 1, `payload.go` 92 → 21, `folder.go`
237 → 22, against 376 lines carried once. It also fixed KB-45 and KB-50 on the
way, and it is where KB-9's claim marker lives.

**What has not.** The **lifecycle**: `runState`, the teardown ordering and the
refuse-then-drain shutdown are still the same code in `ai`, `discord`,
`notepadpp`, `obsidian` and `telegram` — five copies, which is what this entry
counted at the start. That is the half KB-10 and KB-11 need, so both stay
blocked. The `core/cmd/*` harnesses are also still the same program seven times.

Counted, not assumed: `grep -c runState modules/*/ *.go` answers 11 or 12 in
each of the five. A status of "done" for this entry has to survive that grep.

**Why the distinction matters.** The duplication this entry exists to stop has
already cost something real *inside the fixed half*: `folderkit` copied
`core/internal/instance`'s liveness check and copied the version from before
KB-51, so a claim marker naming a recycled pid refused a folder forever. Both
copies now carry the fix. A third copy of a liveness check is the thing to
refuse.

**Symptom.** Every cross-cutting fix — KB-10, KB-11's module half, the
lifecycle, the env-var names — has to be made six times, and will drift.

**Why.** A module may not import `core/internal/*`, and there was nowhere else
to put shared code, so each plan copied the previous one. `modules/ping`,
`discord`, `telegram`, `ai`, `obsidian` and `notepadpp` re-declared the spawn
env-var names and had the same `main.go` six times; `runState`, the teardown
ordering and the refuse-then-drain lifecycle are the same code five times —
still. `modules/notepadpp` was `modules/obsidian` with different nouns. The
`core/cmd/*` harnesses are the same program seven times over now.

**The fix.** A small helper under `proto/` — the one place both sides may
import — holding the env-var constants, a `Serve(ModuleServiceServer)` entry
point, the lifecycle, and **resubscribe-with-backoff plus the
`stream.Header()` wait**, which closes KB-10 and KB-11's remaining half for
every module at once. Then a second helper for "watch a folder, write into it
safely, do not echo yourself". Plus a shared "stand up real Core infrastructure
and register one out-of-process module" test helper for the harnesses.

The first and second exist (`proto/modulekit`, `proto/modulekit/folderkit`).
**What remains is the lifecycle and the resubscribe**, which is the part KB-10
and KB-11 are waiting on, and the harness helper.

**Why the rest is not done.** It is a refactor of five modules' shutdown paths
with no behaviour change, which is a plan, not a sweep. Doing it badly in the
middle of a defect pass would risk five working modules to save future typing —
and the shutdown path is where a wedged module hangs Core, so it is the worst
place to be careless.

**Where the fix fails, and the mitigation.**

- **`proto/` currently contains only generated code.** Putting hand-written
  code there is a decision to make deliberately, not to slide into.
  *Mitigation:* a separate `proto/modulekit/` package makes the distinction
  visible, and regeneration never touches it.
- **A shared lifecycle makes every module fail the same way.** *Mitigation:*
  that is the point, but it means one bug reaches all six at once — which is
  the argument for the shared helper having the best test coverage in the repo.

**Refuse.** A seventh copy. Also refuse moving the shared code into
`core/internal/*` — the import ban is what keeps modules genuinely
out-of-process.

---

## KB-22
### A rename is two events, and nothing correlates them

**Status: OPEN.** Module-level, documented in both folder modules' READMEs.

**Symptom.** Renaming a watched file produces a "removed" event for the old
path and a "created" event for the new one, with nothing saying they are the
same file.

**Why.** The OS reports the two halves independently. `fsnotify` does not
correlate them, and neither module tries.

**The fix.** Correlate on (size, hash, timestamp proximity) within a short
window and emit a single `moved` event carrying both paths.

**Where that fails, and the mitigation.** Two identical files renamed at the
same instant are indistinguishable, and a rename that also changes content
looks like a delete plus an unrelated create. Files above 8 MiB carry no hash
at all, so the correlation has nothing to match on. *Mitigation:* emit `moved`
only on a confident match and fall back to the two events otherwise — a
consumer must handle both shapes either way, which is most of the cost of the
feature.

**Refuse.** Guessing a rename from timing alone.

---

## KB-23
### Watch coverage gaps: network shares, queue overflow, bulk moves

**Status: OPEN, PARTLY INHERENT.**

**Symptom.** Three ways a watched folder changes without an event:

- **A folder on a network share may miss changes.** Filesystem notification is
  an OS facility; over SMB or NFS it is unreliable or absent.
- **An overflowed watch loses changes.** If the OS notification queue
  overflows, the missed changes are gone. The error is logged.
- **A folder moved into the watched tree wholesale is watched from then on, but
  the files already inside produce no events** — nothing scanned them, and the
  OS reports the folder's arrival, not its contents.

**Why `HealthCheck` does not catch it.** It reports the folder as reachable,
because it is. The module cannot tell a quiet folder from one whose changes it
is not being told about.

**The fix.** A periodic reconciliation scan: walk the tree, compare against
remembered state, emit events for anything that changed while nobody was
looking. This is the first real use for `SaveRecord`/`ListRecords` (KB-25).

**Where that fails, and the mitigation.** A scan of a large tree is expensive
and racy against live changes, and on a network share it is slow enough to be
its own problem. It also cannot distinguish "changed while we were not looking"
from "changed just now", so it will duplicate some events. *Mitigation:* make
the interval configurable and default it off; make the scan's events carry a
marker so a consumer can tell a reconciliation from a live change.

**Refuse.** Polling instead of watching as the default — it trades a rare gap
for constant I/O on every deployment.

---

## KB-24
### Payload conventions disagree across modules

**Status: OPEN.** Design finding.

**Symptom.** Four disagreements that interact:

- **Send-request field names.** `module.discord.send_request` is
  `{channel_id, content, reply_to_message_id}`;
  `module.telegram.send_request` is `{chat_id, text, reply_to_message_id,
  thread_id}`, with `content` accepted as an alias for `text`.
- **Change-event topic names.** Obsidian publishes `note_changed`, Notepad++
  publishes `file_changed`, and the payloads are identical. A consumer wanting
  "any watched file changed" must subscribe to two spellings of one idea.
- **Request/response correlation.** Only the AI module has a request→result
  pair. Neither `write_request` has one.
- **Paths and identifiers.** A path on the bus is folder-relative and
  forward-slash on every OS — this one *is* consistent, and is worth keeping.

**Why it matters more now.** A rule's `field`/`equals` condition matches on
payload field *names*. Two modules spelling the same idea differently means two
rules where one should do.

**The fix.** Pick one canonical spelling per idea, teach both modules the alias
in both directions, and document it in `proto/README.md`.

**Where that fails, and the mitigation.** Discord ids are snowflake **strings**
and Telegram chat ids are **int64** (or an `@username`), so a shared field has
to be a string or an opaque scalar, not a number — a genuine obstacle to a
single typed message. *Mitigation:* canonicalise the *names* and accept both
types on read; the rule engine already compares numbers by their literal text,
so a rule matching a chat id works either way.

**Refuse.** A breaking rename with no alias period.

---

## KB-25
### `SaveRecord`/`ListRecords` have no real consumer

**Status: OPEN.**

**Symptom.** None. Six modules in, the record half of `CoreService` is exercised
only by unit tests, so `module_records` is unproven against a real consumer.

**Why it matters.** The first plan that needs durable module state will be the
one that discovers whatever is wrong with it. Both folder modules had the most
plausible use — remembering which files they have seen across a restart — and
deliberately did not, because reconciliation was in neither scope.

**The fix.** Be the plan that uses it on purpose. KB-23's reconciliation scan is
the natural first consumer.

**Where that fails, and the mitigation.** `module_records` has no update and no
delete — only insert and list — so "remembered state" grows forever and the
current state is the newest row per key, computed on read. *Mitigation:* fine
for a modest file count; anything larger needs the interface widened, which
KB-19's split now makes an additive change rather than a lockstep one.

---

## KB-26
### The keyring secrets list only shows keys written through the API

**Status: BY DESIGN.** Documented in `web/README.md`; recorded here so it is not
rediscovered as a bug.

**Symptom.** With the OS keyring backend, a credential placed in the keyring out
of band does not appear in `GET /api/v1/secrets`.

**Why.** The OS keyring APIs offer no portable enumeration, so the store keeps
its own index of keys it wrote.

**Where a fix would fail.** Platform-specific enumeration exists on some
backends and not others, so "list everything" would work differently on Windows,
macOS and Linux — which is worse than a consistent, documented limitation.
*Mitigation:* write credentials through the API.

---

## KB-27
### Message length is not pre-validated in either chat module

**Status: OPEN, MINOR.**

**Symptom.** An over-long message costs a request and comes back as a `400` in
the module's log. Discord's limit is 2000 characters, Telegram's 4096; both
modules only check for non-empty.

**The fix.** Check the length before sending, and publish a failed-result event
rather than logging.

**Where that fails, and the mitigation.** The limits are the provider's and can
change; a client-side limit that is stricter than the provider's silently
refuses valid messages. *Mitigation:* validate against a constant that is
easy to find and update, and treat the provider's `400` as authoritative when
they disagree. Splitting a long message is a separate decision, not a fix.

---

## KB-28
### AI token usage is discarded, so no spend cap can be denominated in money

**Status: OPEN**, and it is what stops KB-2 being a real budget.

**Symptom.** The provider's `usage` block is ignored; the result event carries
the completion, not what it cost.

**Why it matters.** KB-2's limits count *actions*. An action's cost varies by
model and token count, sometimes by orders of magnitude, so "60 actions a
minute" is only loosely a spending limit.

**The fix.** Read `usage` from the provider response, put it on
`module.ai.completion_result`, and let the rule engine (or whatever owns the
budget) accumulate it against a currency ceiling.

**Where that fails, and the mitigation.** Not every provider returns usage, and
none of them return a price — the model-to-price mapping would have to live in
configuration and would go stale. Costs are also known only *after* the spend,
so a budget can be exceeded by one request. *Mitigation:* treat the ceiling as
"stop after", not "never exceed", and fall back to an action count when usage is
absent. That is still far better than what exists.

---

## KB-31
### `?limit=` silently returns 100 while three other places promise "no limit"

**Status: PARTLY FIXED.** The documentation is corrected. The silent
substitution is **OPEN, by decision**.

**Symptom.** `GET /api/v1/events?limit=0` returns 100 events, not the full
history. So do `limit=-1`, `limit=abc` and an overflowing number. Nothing in the
response says it was truncated.

**Reproduce.** Against a store holding more than 100 events:

```
limit=-1                         status=200 -> 100 events
limit=0                          status=200 -> 100 events
limit=abc                        status=200 -> 100 events
limit=99999999999999999999       status=200 -> 100 events
limit=5&limit=9                  status=200 ->   5 events
limit=10000                      status=200 -> 150 events
```

**Why.** `handleListEvents` sets `limit := 100` and only overwrites it when
`strconv.Atoi` succeeds *and* returns a positive number. Everything else falls
through to the default. Meanwhile `store.Store.ListEvents`, `ListRecords` and
`proto/module.proto` all document `limit <= 0` as "no limit", and both
`OPERATIONS.md` and `TESTING.md` §12.5 restated the store's contract as though
it were the HTTP one. The layers disagree, and the HTTP layer disagrees
*silently* — a caller that asks for everything is given 100 with a `200`.

**Why it survived.** The manual procedure that was supposed to catch it could
not. `TESTING.md` §12.5 ran those queries against a freshly started Core, and
below 100 events the two behaviours are identical — `limit=0` returns every
event there is, and the wrong claim looks confirmed. Demonstrated:

```
store has  50 events; ?limit=0 returned  50 -> doc LOOKS true
store has 250 events; ?limit=0 returned 100 -> doc IS FALSE
```

§12.5 now seeds 150 events before asking.

**The fix, in two halves.**

*Done:* both documents now state the real behaviour, and `defectcheck` asserts
it, so the prose cannot drift back.

*Not done:* rejecting a malformed `limit` with `400` instead of substituting
100. A client that sends `limit=abc` has a bug, and answering `200` with a
plausible-looking body hides it.

**Why the second half would work, and why it is not implemented.** It would work
because silently discarding a caller's explicit parameter is the actual defect —
the value 100 is a fine default, but it should not be the answer to input that
was *meant* to say something else. It is not implemented because it is a
breaking change to a shipped API contract, and this is a defect sweep rather
than a versioning decision. `limit=0` is the sharp case: the store layer defines
it as "no limit", so a caller could reasonably be sending it *deliberately*, and
turning it into a `400` would break a caller that is arguably right while
"fixing" one that is arguably wrong. Making `limit=0` mean "no limit" instead is
worse — an unbounded response is a footgun, which is presumably why the default
exists.

**Where that fix will fail, and the mitigation.**

- **`limit=0` is ambiguous between the two contracts.** *Mitigation:* pick one
  and write it into `store.Store` as well, so there is one meaning; the
  defensible choice is that HTTP has a maximum page size and `limit=0` means
  "the default", stated rather than implied.
- **A `400` can break a client that currently works.** *Mitigation:* the only
  in-repo client (`web/src/api/client.js`) always sends a positive integer, and
  `smoke-test.sh` sends none — so the blast radius inside this repo is zero, and
  the change belongs in whatever release note covers the next API change.
- **Correcting the docs does not stop the truncation.** *Mitigation:* that is
  the point of leaving this PARTLY FIXED; an operator who now knows to write
  `?limit=10000` gets what they wanted today.

**Refuse.** Raising the default to something large so the problem "goes away".
That trades a visible cap for an unbounded response and does nothing about the
silence, which is the part that matters.

---

## KB-33
### A workflow step bypasses the rule engine's spend limits entirely

**Status: OPEN.** Known before Plan N was written, and shipped anyway with the
switch off by default. It is the sharpest thing Plan N leaves behind.

**Symptom.** `GET /api/v1/rules/budget` reports actions well under the limit
while a paid module is being asked for completions as fast as a trigger matches.
Nothing refuses, nothing counts, and nothing appears in the rule engine's
`Refused`.

**Reproduce.** Needs Postgres and `0007_workflows.sql`.

```bash
export NEXUSCORE_RULES_ENABLED=true NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE=1
export NEXUSCORE_WORKFLOWS_ENABLED=true
./nexuscore

# A workflow whose step targets the module that costs money.
curl -sS -X POST localhost:8080/api/v1/workflows \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"trigger":"webhook.*","steps":[{"module_id":"ai","action":"completion"}]}'

# Publish twenty webhooks. The rule engine's limit is one action per minute.
# Twenty module.ai.completion_request events appear anyway.
curl -sS localhost:8080/api/v1/rules/budget \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"   # actions: 0
```

**Why.** KB-2's rate limit and total ceiling are fields on `rules.Engine` —
`perMin`, `maxTotal`, `allow()` — consulted by `rules.Engine.act` and by nothing
else. `workflows.Engine.runStep` publishes directly onto the bus. When KB-2 was
argued, the limit was said to belong "on whatever gains the ability to publish
requests", and at the time there was exactly one such component. There are now
two, and the limit is on one of them.

`NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` is not a substitute. It bounds how
many runs are *in flight*, not how many requests get published: 16 concurrent
runs of a five-step workflow is 80 requests, repeatedly, for as long as the
trigger keeps matching. A fire-and-forget step completes in microseconds, so the
concurrency ceiling is not even a throttle.

**The fix.** Lift the limiter out of `rules.Engine` into a small type both
engines hold — a `Limiter` with `Allow() (bool, string)` and the counters behind
`GET /api/v1/rules/budget`, constructed once in `main.go` and passed to both.
The engines keep their own `Refused` counts; the budget becomes one number for
the Core rather than one per component.

**Why it works.** It puts the limit where the argument always said it belonged:
on the boundary between "something in Core decided to act" and "a module was
asked to spend money", which is one boundary crossed by two callers. It is
additive — neither engine's behaviour changes when it is the only publisher —
and it makes the next publisher free instead of making it the third place to
copy the counters into.

**Why it was not done sooner.** Plan N's scope was the workflow engine, and
refactoring the rule engine's internals is Part 3's work, not Part 8's. Doing it
inside this plan would have meant changing a component the plan did not name in
order to ship one it did.

**Where the fix fails, and the mitigation.** A shared limiter makes one runaway
workflow starve the rules that were behaving — which is correct for a *spend*
ceiling and wrong for a fairness one, and this is a spend ceiling. It also still
counts actions rather than money (KB-28). *Mitigation:* keep the per-component
`Refused` counters so "who used the budget" is answerable, and leave
`NEXUSCORE_WORKFLOWS_ENABLED` off by default until it exists.

**Refuse.** Giving the workflow engine its own second limit with its own second
environment variable. Two independent budgets do not add up to a budget: the
question an operator has is "how much will this Core spend", and two numbers
that each refuse separately cannot answer it. Equally refuse treating
`MAX_CONCURRENT_RUNS` as the spend control and documenting it as one.

---

## KB-34
### A workflow step against a module that publishes no result always "succeeds"

**Status: OPEN, BY DECISION.** The alternative makes the engine unusable with
four of five modules.

**Symptom.** A workflow's Discord step is recorded as successful and the next
step runs, when Discord is stopped, misconfigured, or failed the send. The run
reads `done`.

**Reproduce.**

```bash
# A workflow whose first step targets a module that is not running.
curl -sS -X POST localhost:8080/api/v1/workflows \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"trigger":"webhook.*","steps":[
        {"module_id":"discord","action":"send"},
        {"module_id":"obsidian","action":"write"}]}'

# Trigger it with every module stopped. Both steps "succeed"; the run is done.
curl -sS localhost:8080/api/v1/workflows/runs \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"
```

**Why.** A step's outcome is decided by its result event, and `Step.ResultTopic`
is optional because only the AI module publishes one. Discord, Telegram,
Obsidian and Notepad++ answer a request with nothing — no result topic, and
deliberately no change event for their own write, which would be an echo loop.
So for those four, the only thing the engine can observe is that the request
reached the bus, and that is exactly what it reports.

This is the same gap `ROADMAP.md` part 1 has recorded since Plan H ("a
`write_request` is still not acknowledged"). Plan N did not create it; it made
it load-bearing, because a rule that fires into a silent module was never
claiming the module did anything, and a workflow step is.

**The fix.** Give the four modules result topics. `ROADMAP.md` part 1 already
specifies how: add `write_result` to **both** folder modules in the same change,
with Plan F's correlation rule verbatim — `request_id` when the publisher
supplied one, otherwise the request event's id, and always `event_id`. Then a
workflow step sets `result_topic` and `result_field`/`result_failure_value` and
the outcome becomes real. No engine change: the field already exists and is
already honoured.

**Why it works.** It fixes the cause rather than the symptom. The engine's
question — "did the module do it?" — is only answerable by the module, and every
other design (a timeout that assumes success, a health check before the step, an
optimistic ack from Core) answers a different question and calls it the same
name.

**Why it was not done sooner.** It is four modules' work across Parts D, E, G
and H, and Plan N's scope was the engine. Building it inside this plan would
have meant changing four components the plan did not name.

**Where the fix fails, and the mitigation.** A result topic tells you the module
*accepted and performed* the local action, not that Discord's API delivered the
message to a human, and not that the file survived the disk. *Mitigation:* say
what the result means in each module's README, and keep `StepResult`'s
distinction between a confirmed step and a fire-and-forget one visible wherever
runs are shown — "succeeded (unconfirmed)" is honest; "succeeded" is not.

**Refuse.** Making `result_topic` required, which removes four of five modules
from every workflow. Equally refuse having Core synthesize a result event on the
module's behalf: Core does not know whether the module did anything, and an
acknowledgement invented by the component that asked is not an acknowledgement.
Also refuse treating "the module is registered and running" as confirmation —
`module.Manager` records status, and KB-3 is the entry about how much that used
to be worth.

The originals are kept in [`history/`](history/) as history. `AUDIT.md` in
particular is explicitly scoped "as of the Plan D merge" and its counts are
stale by design — this file and [FIXED_BUGS.md](FIXED_BUGS.md) carry the
current ones, and `core/cmd/defectcheck` keeps them honest.

---

## KB-37
### `memstore` and `pgstore` answer the same list query in different orders

**Status: FIXED.** Found by running `go test` on Windows for the first time.

**Symptom.** `ListTasks` returned oldest-first where `pgstore` returns
newest-first, for the same three tasks. Swapping a Core from `memstore` to
PostgreSQL changed what `/api/v1/tasks` returned without any call changing.

**Reproduce** — on Windows, or on any host whose clock granularity exceeds the
time it takes to create three records:

```
--- FAIL: TestListTasksFilters
    tasks_test.go:148: ListTasks is not newest-first: [{ID:task-1 ...
        CreatedAt:2026-08-03 09:46:01.2177978 ...} {ID:task-2 ... same ...}]
```

**Why.** `pgstore` orders `updated_at DESC, id DESC`. `memstore` compared
timestamps alone:

```go
sort.SliceStable(out, func(i, j int) bool {
	return out[i].UpdatedAt.After(out[j].UpdatedAt)
})
```

`After` is false in both directions for equal times, so a stable sort left the
insertion order untouched. `time.Now` on Windows has a resolution of roughly
15ms by default, which is long enough for a whole test to run inside one tick —
all three records shared a timestamp to the last digit. On Linux the
nanoseconds differ and the missing tiebreak never shows.

The interesting part is what this says about the harnesses. `taskcheck` step 13
prints `filters: ListTasks narrows by module and status, newest first` and has
always passed, because on the machine that ran it the clock happened to break
the tie the right way. It was asserting a property the code did not have.

**Fixed by** giving `memstore` the same total order as `pgstore` — id
descending for `updated_at`, id ascending for `created_at` — in `ListTasks`,
`ListRuns`, `ListRules`, `ListSchedules` and `ListWorkflows`. All five had the
defect; only the first was caught, because only tasks are created fast enough in
a test to collide.

**Still ambiguous, deliberately:** `ListEvents` and `ListEventsByTopic` order by
`created_at DESC` in *both* stores with no tiebreak, so they agree with each
other and neither is deterministic. Fixing that means picking a second column
for the events table; it is not the same defect and is not fixed here.

---

## KB-38
### Replacing the secrets file fails on Windows while anything is reading it

**Status: FIXED.** Same run as KB-37.

**Symptom.** `PUT /api/v1/secrets/{key}` fails with
`replace C:\...\secrets.enc: ... Access is denied.` while any other process —
an operator's editor, a backup agent, a second reader inside Core — has the
file open. Nothing is lost; the write simply does not happen.

**Reproduce.**

```
--- FAIL: TestSaveIsAtomic
    file_store_test.go:336: Set: replace ...\secrets.enc:
        rename ...\.nexuscore-secrets-1490018320 ...\secrets.enc: Access is denied.
```

**Why.** `writeFileAtomic` renames a temp file over the target, which is right
and is what KB-36 established. On POSIX a rename over an open file always
succeeds. On Windows it is `MoveFileEx` with `MOVEFILE_REPLACE_EXISTING`, which
refuses when an open handle lacks `FILE_SHARE_DELETE` — and Go's own `os.Open`
does not request it, so an ordinary Go reader is enough to block the write.
`atomic_write.go` already documented this behaviour in a comment; nothing acted
on it, because nothing had run the test on Windows.

**Fixed by** `replaceFile`: retry the rename for up to 250ms when the error is a
sharing conflict, then report it. Failing after a quarter of a second is right
for a file genuinely held open; failing instantly was wrong for a conflict that
lasts microseconds. The classification is platform-specific
(`sharing_windows.go`, `sharing_other.go`) so that on POSIX a failed rename is
still reported immediately — there it is always a real error.

**The guarantee is unchanged.** A failed replace leaves the previous file
intact, which for this file is the outcome to prefer over every other.

---

## KB-39
### Two tests asserted POSIX behaviour on every platform

**Status: FIXED.** Neither was a product defect; both failed a correct Core.

**Symptom.** `TestFilePermissionsAreOwnerOnly` reported `secrets file mode is
666`, and `TestRepoFileJoinsAgainstResolvedRoot` reported `repoFile returned a
relative path "\somewhere\nexuscore\..."` — naming the KB-35 fallback that had
in fact been removed.

**Why.** The first had a Windows guard that never fired:

```go
if os.Getenv("GOOS") == "windows" {   // GOOS is a build constant
```

`GOOS` is not in a test binary's environment, so the check was always false and
the POSIX-mode assertion ran everywhere. Windows reports 0666 for any writable
file, so it failed on a file with correct permissions.

The second set the root to `/somewhere/nexuscore`. On Windows that is
`\somewhere\nexuscore` — rooted, but not absolute, because `filepath.IsAbs`
requires a volume. The fixture was wrong, not `repoFile`.

**Fixed by** `runtime.GOOS` in the first and a volume-qualified root in the
second. Both are worth an entry because of what they cost: a test that fails a
correct tree is the defect class KB-29 and KB-35 are both about, and this is the
third instance. **A skip guard that never fires is worse than no guard** — it
reports a platform difference as a product failure, in the package that holds
credentials.

---

## KB-40
### The live harnesses reported a start failure without its reason

**Status: FIXED.** Found by being unable to diagnose a real Discord failure for
two hours.

**Symptom.** `discordcheck`'s live half failed with its entire output being:

```
FAIL: live check: StartAll with a live token: module: 1 module(s) failed to start: [discord]
```

No cause, no close code, nothing to act on. The same held for `telegramcheck`
and `aicheck`.

**Why.** `Manager.StartAll` deliberately reports only *which* modules failed —
it starts the rest, because one broken module must not read as a Core failure,
and it collects names rather than errors:

```go
var failed []string
for _, name := range order {
	if err := m.Start(ctx, name); err != nil {
		failed = append(failed, name)
	}
}
```

That is right for Core, which logs each module's error as it starts. It is wrong
for a harness whose *only* output is that line. The Manager records the real
error against the module and every harness already had a `moduleInfo()` helper
reading `Manager.List()` — the information was one call away on a path that
never made it.

**What it cost.** The actual error was
`websocket: close 4014: Disallowed intent(s)` — the Message Content privileged
intent was not enabled in the Discord Developer Portal. One line, immediately
actionable, and invisible. Three rounds of guessing at the token, the network
and the channel id went into recovering it.

**Fixed by** a `startFailure` helper in all three harnesses that swaps in
`Info.Error` when the Manager has one. `StartAll` is unchanged: its contract is
correct for its caller, and the harness is the one that needed the detail.

**This is the third instance of the class.** KB-29 was a harness that failed a
green tree and blamed another run's output; KB-35 was a harness that reported a
missing file as a regression. This one reported a real failure and withheld the
diagnosis. **A harness is not finished when it detects a failure — it is
finished when the output says what to do about it.**

---

## KB-41
### Four dev-server advisories in the web toolchain, two of them Windows-only

**Status: OPEN, ACCEPTED.** Not a NexusCore defect — a dependency exposure with
no patch on the line this project pins, accepted with a stated mitigation
rather than silently carried.

**Symptom.** `npm ci` in `web/` reports `2 vulnerabilities (1 moderate, 1
high)`. `npm audit` expands them to four advisories:

| Advisory | Package | What it permits |
| --- | --- | --- |
| [GHSA-67mh-4wv8-2f99](https://github.com/advisories/GHSA-67mh-4wv8-2f99) | esbuild ≤0.24.2 | Any website to send requests to the dev server and read the response |
| [GHSA-4w7w-66w2-5vf9](https://github.com/advisories/GHSA-4w7w-66w2-5vf9) | vite ≤6.4.2 | Path traversal in optimized deps `.map` handling |
| [GHSA-v6wh-96g9-6wx3](https://github.com/advisories/GHSA-v6wh-96g9-6wx3) | vite (launch-editor) | **NTLMv2 hash disclosure via UNC path handling — Windows only** |
| [GHSA-fx2h-pf6j-xcff](https://github.com/advisories/GHSA-fx2h-pf6j-xcff) | vite | **`server.fs.deny` bypass via Windows alternate paths** |

**Scope.** All four are in the **development server**. None affects
`npm run build` output, the `dist/` the dashboard ships as, or any Go code. The
only thing in this repository that runs `vite dev` is
[MANUAL_TESTS.md §5](MANUAL_TESTS.md#5--the-dashboard-in-a-browser).

That the two most serious are Windows-specific matters here more than it would
elsewhere: **Windows is this project's target**, so the platform where the
dashboard is most likely to be developed is the platform where a UNC path can
make the machine authenticate to a remote SMB server and leak a credential
hash.

**Why it is not fixed.** `web/package.json` pins `vite ^5.4.11`. The advisory
range is `<=6.4.2` and npm's `fixAvailable` is **vite 8.2.0** — three majors,
flagged `isSemVerMajor`. There is no patched 5.x to move to. `npm audit fix
--force` would take that jump and rewrite the build that `autotest.sh` step 19
verifies, which is a larger and less predictable change than the exposure it
closes.

**Mitigation, and it is the whole of the control.** Exploiting any of these
requires a malicious page open in a browser while the dev server is running.
Vite binds localhost by default. So, for the duration of §5 only:

- do not pass `--host`, which would put the dev server on the network;
- do not browse untrusted sites while it is up;
- stop it when the nine checks are done.

**To close this** — upgrade vite to 8.x, then rerun `npm test`, `npm run build`
and the §5 checklist. Config changes across three majors are likely, so it is
work rather than a version bump, and it should not be done in the same session
as running §5 against the current build.

---

## KB-42
### The §5 checklist demanded the one thing the token gate refuses to do

**Status: FIXED** (in the document — the code was already right).

**Symptom.** Running [MANUAL_TESTS.md §5](MANUAL_TESTS.md) produced a failure on
check 2:

```
[ ] Token gate: the right token gets in, and a reload does not ask again
      → after reload the token is asked again
```

**Why that is not a defect.** `AuthContext.jsx` says so in its second line:

> Plan C constraint: no browser storage. The token lives in React state and
> nowhere else, so a page reload drops it and returns to the token screen.

`TokenGate.jsx` repeats it, and the gate renders it to the operator: *"Held in
memory for this session only — never stored in the browser."* Keeping an admin
bearer token out of `localStorage` is a deliberate decision and the safer one.
**A checklist item demanding it be persisted was asking for a credential leak.**

**What it cost.** Three places in §5 were wrong, and two of them cost time
rather than just being inert:

- the checklist item itself, which failed a correct implementation;
- "the gate stores it, so a reload will not ask again. To get back to it, clear
  the site's storage: DevTools → Application → Storage → Clear site data" —
  instructions for clearing storage that does not exist;
- a troubleshooting note added the same day, telling an operator whose token was
  refused to clear a cached credential that is never cached. That one was
  written *from* the checklist, which is how a wrong document propagates.

**Fixed by** inverting the check — a reload must return to the gate — and
replacing both remedies with the reason.

**Fourth instance of the class.** KB-29 (a harness blaming another run's
output), KB-35 (a harness reporting a missing file as a regression), KB-40 (a
harness withholding the diagnosis), and now a *checklist* failing correct code.
The register has more entries about verification lying than about the system
under test. **The thing that judges is not exempt from being wrong, and it is
the least likely thing to be checked.**

---

## KB-43
### The web mock publishes module lifecycle events that a real Core never emits

**Status: FIXED** on both sides, the same day. Found on the first run of
MANUAL_TESTS.md §5 Part B — the run that exists to find exactly this. The
symptom below is what that run saw; the fix is at the end of the entry.

**Symptom.** Against `web/mock/server.js`, stopping or starting a module in the
dashboard puts an event in the stream. Against a real Core it puts nothing
there, and the panel stays empty while the module rail updates normally. §5 told
the operator to "start and stop `echo` to make events", which works on the mock
and does nothing on the Core.

**Why.** The mock publishes on the start/stop route:

```js
publish(makeEvent(`module.${name}.${m[2] === 'start' ? 'started' : 'stopped'}`, name, { name, status }))
```

`core/internal/api/admin.go` does not. `handleStartModule` and
`handleStopModule` call `modules.Start`/`modules.Stop`, write JSON, and publish
nothing. Nor does `echomodule`, which publishes only when it *receives* an event
— it echoes under `echo.<topic>` and announces nothing about itself. An
out-of-process module may publish its own `module.<name>.started` (`pingcheck`
shows `ping` doing exactly that), but that is the module's choice, not
something Core guarantees.

**The mock was wrong to publish where it did, and that part is not a judgement
call.** `module.<id>.*` is the *module's* namespace. Publishing
`module.echo.started` from the server side imitates a message only the module
may send, and for `ping` — which publishes its own `module.ping.started` — Core
doing the same would put two events on one topic from different sources for a
single start, with no way for a subscriber to tell "the operator did this" from
"the module says it is up".

**That Core published nothing at all was the second half of the defect.** An
operator action that changes system state left no record: not on the bus, not in
the event store, and so not available to any rule or workflow. `GET
/api/v1/modules` reports current status, which is not the same as reporting that
something changed.

**What it cost.** An operator watched a correct event stream stay empty and
concluded the stream was broken, then went looking through the SSE handler, the
Vite proxy and the Core's request log for a fault that was not there. The log
made it worse: `withLogging` records a request *after* the handler returns, so an
open SSE connection never appears in it at all, and its absence read as more
evidence of a dead stream.

**Fixed on both sides, with the same event.**

- Core's `handleStartModule` and `handleStopModule` now publish
  `core.module.started` / `core.module.stopped`, source `core`, payload
  `{"module":…,"status":…}`, to the bus and the store. A module id cannot
  contain a dot, so `core.*` is unreachable for every module that can ever be
  registered — the two namespaces cannot collide.
- Only after the action succeeded, so a start refused by KB-4's guard publishes
  nothing: the event records what happened, not what was attempted.
- A failed `SaveEvent` is logged, not returned. The module really did start, and
  answering 500 to a request that succeeded would be a worse lie than a missing
  audit row.
- `web/mock/server.js` publishes the identical event, so the fixture and the
  Core now agree.

**Still true, and not fixed by this:** the mock remains a second hand-maintained
implementation of the Core's HTTP surface with nothing checking that the two
agree. This was the first drift anyone looked for and it was found within
minutes. There is no reason to think it was the only one.

---

## KB-44
### §6 told you to build two databases that could not reach each other

**Status: FIXED** (in the document — the code was right and said so clearly).

**Symptom.** Following [MANUAL_TESTS.md §6](MANUAL_TESTS.md) exactly, with the
two containers it tells you to start, the two-node half fails:

```
FAIL: two-node: node B logged no peer line: no log line containing "sync peer" within 30s
... error="sync: peer nexuscore_from_087c43ed2b57: pgstore: creating subscription
    nexuscore_from_087c43ed2b57 to [nexuscore_sync_global nexuscore_sync_module_discord]:
    pq: could not connect to the publisher: connection to server at \"127.0.0.1\",
    port 5443 failed: Connection refused ... (08006)"
```

**Why.** The section's `export` lines address both databases as
`127.0.0.1:<published port>`. That is correct for every connection Core and
`synccheck` make themselves, and wrong for the one connection neither of them
makes. `CREATE SUBSCRIPTION` hands the publisher's connection string to node B's
**PostgreSQL server**, which dials it from inside its own container. There
`127.0.0.1` is that container, the host's published ports do not exist, and the
connection is refused. The address has to satisfy two resolvers with different
ideas of what `127.0.0.1` means; under Docker Desktop `host.docker.internal`
satisfies both.

**The tell was in the error all along**, and it is worth learning because it
generalises. Node B reports two peer failures in one line and they are written
in different languages:

- `dial tcp 127.0.0.1:1: connectex: ...` — Go's dialer, on Windows. Core could
  not reach an address itself.
- `pq: could not connect to the publisher: ...` — **PostgreSQL**, relayed
  through Core. Core reached the database perfectly well; the database could not
  reach the publisher.

A `pq:` prefix on a connection error means the failure happened one process
further away than the one you are configuring.

**What it cost.** A run, plus two other failures the same setup block produced
before this one was reached — `docker run` against names left over from a
previous attempt, which fails while leaving the *old* containers up so the next
step tests something nobody built; and a host `psql … -f file.sql` whose `-f`
did not survive the trip, so every migration was skipped and one invocation sat
in an interactive session waiting for input. Three failures, none of them Core.

**Fixed by** rewriting the setup block: `docker rm -f` first, 5443/5444 rather
than ports the native install may hold, migrations applied through
`docker exec` over the container's trusted local socket instead of a host
`psql`, `host.docker.internal` in both `export` lines with the Linux
`--add-host` note, and a confirmation step ending in the only question that
actually predicts the outcome —

```bash
docker exec pg-b psql "$NEXUSCORE_SYNC_TEST_DB_A" -tAc "select 1"
```

— which asks node B's container the same thing `CREATE SUBSCRIPTION` will ask
it. §6 also gained a table for reading a peer failure by who reported it.

**What is *not* a defect, and now says so.** Node B is deliberately given a
second peer at `host=127.0.0.1 port=1` that cannot be reached
(`synccheck/main.go`), to prove an unreachable peer stops neither the reachable
one nor the Core, and that a peer's password never reaches the log. Seeing it
named in an error is the harness working. An operator debugging the real failure
has to rule it out first, and nothing told them to.

**Fifth instance of the class**, after KB-29, KB-35, KB-40 and KB-42: the
apparatus was wrong, not the system. This one is the most expensive shape of it
— **not a harness that misreports, but a setup procedure that cannot work**, so
the failure arrives before any check runs and looks like a defect in the thing
being tested. §6 had been run zero times when it was written; the ports warning
in its prose was reasoned out rather than observed, which is why it caught the
collision and missed the address.

---

## KB-54
### The event stream sent nothing until the first event, so a connected dashboard read `connecting…`

**Status: FIXED.** Found on the second run of [MANUAL_TESTS.md
§5](MANUAL_TESTS.md) Part B, which is the run that exists to find exactly this.
Second drift of the class KB-43 named and predicted: *"the mock remains a second
hand-maintained implementation with nothing checking that the two agree. This
was the first drift anyone looked for and it was found within minutes. There is
no reason to think it was the only one."*

**Symptom.** Against `web/mock/server.js` the badge reads **live**. Against a
real Core, on a stream that is open and working, it reads **connecting…** and
stays there — until something happens to publish an event, which on an idle Core
is never. Nothing is logged, because `withLogging` records a request when the
handler *returns* and an SSE handler does not.

**Reproduce** — no browser needed; the proxy is the whole mechanism:

```console
$ # a Core that has published nothing, behind Vite's dev proxy
$ curl -sN http://localhost:5173/api/v1/events/stream    # hangs, no headers
$ curl -sN http://localhost:8080/api/v1/events/stream    # headers immediately
```

**Why.** `handleEventStream` set its headers, called `flusher.Flush()`, and then
blocked on the bus. Flushing the header puts nothing in the response *body*, and
a proxy that pipes the upstream response — Vite's dev proxy in
`web/vite.config.js`, nginx, all of them — does not forward the header block to
the browser until a body byte arrives. `streamEvents` in
`web/src/api/client.js` calls `onOpen()` when `fetch()` resolves, `fetch()`
resolves on headers, and the headers were sitting in the proxy.

Direct to Core it works, which is why every unit test passed: the defect lives
in the pair, not in either side. `web/mock/server.js` had written
`res.write(': ok\n\n')` since it was created — Node forces the issue, because
`writeHead()` alone never reaches the socket — and that accidental correctness
is what hid the difference for two months.

**The fix.** One line in `core/internal/api/sse.go`: write the SSE comment frame
`": ok\n\n"` after the header and flush it, before subscribing to the bus.

**Why it works.** A comment is the protocol's own way of saying "connected,
nothing yet": the SSE spec requires clients to ignore it, and
`createSSEParser` already drops frames with no `data` lines, so no client
changes. It fixes every consumer behind every proxy, not just this dashboard —
which is why it belongs in the handler and not in `EventStream.jsx`.

**Where the fix fails, and the mitigation.** It opens the stream; it does not
keep it open. A proxy with an idle read timeout will still cut an idle stream
after its timeout, and the dashboard will show `reconnecting…` on a 3s loop —
correct behaviour reporting a real disconnection, but noisy. *Mitigation when
that appears:* a ticker writing the same comment frame every 30s. Not built,
because nothing in this deployment has such a timeout, and a keep-alive added
before it is needed is a heartbeat nobody is reading.

**Refuse.** Treating `connecting…` as cosmetic and having `EventStream.jsx`
show `live` once the fetch is *issued*. That makes the badge a statement about
the dashboard rather than about the Core, and the sixth check in §5.4 — *"a
dashboard that silently stops updating is worse than one that reports being
down"* — exists precisely to stop that.

**Verified by** `defectcheck` KB-54, over a real listener rather than a
recorder, because bytes reaching the client is the whole claim. Confirmed to
fail with the fix reverted, five runs out of five.

---

## KB-55
### §6 was rewritten back to the version KB-44 had fixed, and `psql` ate three sections

**Status: FIXED** (in the documents — the code was never involved).

**Symptom.** Three unrelated-looking failures in one session, on a tree whose
`autotest.sh` was green:

```console
$ /tmp/synccheck -core /tmp/nexuscore
FAIL: two-node: database A: pgstore: module_records has no sync_scope column

$ ./bin/nexuscore          # §8.2, after "inserting" a schedule
msg="scheduler: started" schedules=0 ...

$ psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0004_schedules.sql
psql: warning: extra command-line argument "deploy/migrations/0004_schedules.sql" ignored
nexuscore=#
```

**Why, part one — the `psql` form.** On Windows, `psql` uses PostgreSQL's
bundled `getopt`, which **stops reading options at the first non-option
argument**. In `psql "$URL" -f file.sql` the connection string is that argument,
so `-f` is taken as the *username*, the filename becomes an extra positional and
is reported as ignored, and — with no `-f` and no `-c` — psql **opens an
interactive session**. It then reads the rest of your pasted block as SQL, which
is why the transcript above ends at a `nexuscore=#` prompt with the next four
commands typed into it. The URI's own user wins over the bogus one, so the
connection succeeds and nothing looks wrong until the step that needed the
migration fails somewhere else entirely.

`pg_test.sh` and `docker_test.sh` always wrote `psql -d "$URL" …`, which is why
§1 and §2 pass on the same machine — the two forms sat side by side in one repo
and only the scripts had the working one.

**Why, part two — and this is the worse half.** KB-44 already found this. Its
*Fixed by* paragraph says §6 was rewritten to apply migrations through
`docker exec`, on ports 5443/5444, with `host.docker.internal` in both `export`
lines. That rewrite landed in `36c4f6d` and was **lost in `56e468d`**, a later
commit that rebuilt `MANUAL_TESTS.md` (+240/−380) and brought §6 back in its
pre-KB-44 form. The register went on saying **FIXED**; the document being cited
no longer contained the fix. Every §6 run after that commit was running the
procedure KB-44 exists to prevent.

**The fix.**

- §6's setup block restored from `36c4f6d`, with the confirmation step extended
  to compare the two table counts — the cheapest question that catches a
  migration loop that did not finish, thirty seconds before `synccheck` does.
- §0.2 gains rule 5: options before the connection string, with the exact
  warning text to recognise and what it means.
- Every remaining host `psql` in `MANUAL_TESTS.md` (§1, §8.2, §8.3) and in
  `scripts/manual/b6_preflight.sh` converted to `psql -d …`, and the migration
  invocations given `-v ON_ERROR_STOP=1`.
- §8.2 and §8.3 gained a `SELECT` that proves the write happened, so the next
  step cannot be run against a database that silently took nothing.

**Why it works.** `-d` makes the connection string an option's argument rather
than a positional, so nothing that follows can be swallowed. It is correct on
every platform, so there is one form to remember rather than two.
`b6_preflight.sh` mattered most: its `psql "$URL" -tAc 'SHOW server_version'`
would have opened an interactive session and **hung §9's preflight on the
terminal** rather than failing it. §9 has never been run; it would have met this
on the first line that touches the database.

**Where the fix fails, and the mitigation.** Nothing enforces the form. A new
`psql "$URL" -c …` will be written again eventually, and it will pass on Linux.
*Mitigation:* rule 5 names the warning text, so the next person recognises it in
one line instead of a session — and `grep -rn 'psql "' docs/ scripts/` is a
five-second check that finds every instance.

**Refuse.** "Just run it in WSL." That trades a documented one-character fix for
a second environment nobody else has, and it does not touch the half of this
entry that matters: a fix recorded in the register that had silently left the
file it was recorded against.

**Sixth instance of the class**, after KB-29, KB-35, KB-40, KB-42 and KB-44 —
the apparatus was wrong, not the system. It is also the first instance of a
sharper one: **a fix that was made, written down, and then reverted by a
rewrite of the file it lived in.** A register entry is evidence about the past.
Only the document is evidence about the present, and nothing was comparing them.

---

## KB-56
### The worked example in §8.4 was a request the API refuses

**Status: FIXED**, and the *checked* half is the point of the entry.

**Symptom.** §8.4's `curl` is copied verbatim and answers:

```console
$ curl -s -H "$AUTH" -X POST … -d '{"name":"note then announce", …
    "steps":[{"name":"write the note","topic":"module.notepadpp.write_request"}, …]}' \
    "$B/api/v1/workflows"
{"error":"invalid JSON body: expected {\"trigger\":\"...\",\"steps\":[{\"module_id\":\"...\",\"action\":\"...\"}]}"}

$ curl -s -H "$AUTH" "$B/api/v1/workflows"
[]
```

**Why.** A step names a **module and a verb**, not a topic:
`workflows.RequestTopic` composes `module.<module_id>.<action>_request` from
them. The topic is derived rather than stored on purpose — a step that could
name any topic is the rule engine with extra steps — so `Step` has no `topic`
field at all. `decodeWorkflow` sets `DisallowUnknownFields`, so one wrong key
fails the whole body and creates nothing, which is why `GET /workflows` answered
`[]` immediately after a POST.

Two smaller claims in the same section were also wrong, and both survive being
merely read: `runs/{id}` was captioned *"the steps, in order"* and returns
`step`/`step_count` with no step list (`workflows.Run` says why); and `<id>` was
written as a literal in a copyable block, so it was pasted as one and answered
`404 no run with that id`.

**The fix.** The body corrected to `{"module_id":"notepadpp","action":"write"}`,
the two captions corrected, and §8.4 gained the distinction between
`workflows/stats` (engine counters, this process) and `workflows/runs` (rows,
all history) — the pair that reads as a contradiction after a restart, when
stats say `failed:0` and runs lists a run the restart abandoned.

**Why it works, and why the fix is not the interesting part.** A JSON body in a
markdown file is source code that no compiler reads. `defectcheck` KB-56 now
extracts every `-d '{…}'` in `MANUAL_TESTS.md`, `SETUP.md` and `OPERATIONS.md`
that is posted to `/api/v1/rules` or `/api/v1/workflows`, posts each one to a
real `api.Server`, and requires `201`. It posts to the actual route rather than
re-implementing the decoding rules, because a second implementation of the thing
under test is precisely how KB-43 and KB-54 happened.

**Where the fix fails, and the mitigation.** It covers the two routes whose
bodies have a schema worth breaking. A `PUT /api/v1/secrets/{key}` body is
`{"value":…}` and carries deliberate `<placeholder>` text, so it is skipped;
webhook bodies are skipped too, since they need a signature rather than a shape.
*Mitigation:* the check refuses to pass if it finds fewer than four bodies, so
an extraction that silently stops matching fails loudly instead of reporting
green on nothing.

**Refuse.** Making the decoder lenient — dropping `DisallowUnknownFields` so the
documented body "works". It would have accepted a workflow with two steps that
name no module, stored it, and produced a workflow that triggers and publishes
nothing. The strict decoder was right; the document was wrong.

---

## KB-57
### §9's preflight failed a working bot, and told you to paste someone else's home directory

**Status: FIXED.** Two defects in one run of `b6_preflight.sh`, opposite in
kind: one check was false, the others were true and had been made unavoidable.

**Symptom.**

```console
$ ./scripts/manual/b6_preflight.sh
FAIL  Discord: Message Content intent is OFF (flags=128)
FAIL  notepadpp: /c/Users/you/NexusNotes is not a folder
FAIL  obsidian: /c/Users/you/ObsidianVault is not a folder
```

The intent was on — the same bot had passed §4 live the same week, gateway open
and healthy.

**Why the Discord check was wrong, twice over.** It read
`GET /applications/@me` and required bit 1<<18 or 1<<19 in `flags`. But `flags`
is documented as the app's *legacy public* flags, and for an unverified bot
under 100 servers the portal toggle need not appear there at all: a working bot
reports `flags=128`, which is not a documented public flag and says nothing
about intents in either direction. The check could therefore only produce a
false failure, never a true one.

**And the trap it was guarding is not silent here.** `modules/discord` asks for
`IntentsMessageContent` at identify (`module.go`, `inboundIntents`), and Discord
answers a privileged intent that is not enabled by closing the gateway with
**4014** — Start fails, loudly, naming it. "Every message arrives empty and
nothing is logged" is the symptom for a bot that never *requested* the intent.
This one always does, so it either gets the intent or it does not start. The
gateway is the authority, and it already reports.

**Why the folder failures were correct, and still a defect.** §9.1 said to paste

```bash
export NEXUSCORE_NOTEPADPP_FOLDER_PATH='/c/Users/you/NexusNotes'
```

`you` is a placeholder inside a copyable `export`, so it was pasted as one — the
same defect as `<id>` in [KB-56](#kb-56), in a block whose whole purpose is to be
pasted. The preflight then correctly reported two folders that did not exist,
and the operator was left reading three failures of which one was a lie, which
is the worst possible mix: it teaches you to distrust the two that were true.

**The fix.**

- The Discord check reports the token (a `401` is real and worth finding early)
  and stops failing on flags. When the bits happen to be set it says so; when
  they are not it prints a `NOTE` saying why that is expected and where the
  authority actually is. `SETUP.md`'s `$HOME` form was already right, so §9
  now uses it: `"$HOME/NexusNotes"`, with an explicit `mkdir -p` beside it.
- §9.1's trap table gained a *Silent?* column. Two of the four are; the other
  two announce themselves, and saying so is the difference between a preflight
  that saves an hour and one that manufactures alarm.

**Why the modules still do not create the folder.** Asked directly, and the
answer is no. `folderkit` refuses a path that is not a directory, and that
refusal is exactly what caught this typo. Creating it would have made
`/c/Users/you/ObsidianVault` a real, empty folder on the operator's disk;
Obsidian would have watched a folder nothing writes into, and B6 would have run
green while testing nothing. The `mkdir -p` belongs in the operator's visible
line, not inside a module that cannot tell a new vault from a misspelt one.

**Where the fix fails, and the mitigation.** Nothing now checks the Message
Content intent before Start. That is a real reduction in coverage and it is the
correct trade: the replacement check is Start itself, which is unambiguous and
already runs one step later. *Mitigation:* §9.1's table names 4014 as the
symptom, so the close code is recognizable when it appears rather than being one
more unexplained failure to start.

**Refuse.** Keeping the check and "just" downgrading it to a warning while
leaving it pointed at `flags`. A warning that fires on every correctly
configured small bot is noise that trains the reader to skip the output, and the
next real failure scrolls past inside it.

**Amended by [KB-58](#kb-58).** This entry originally closed by arguing that the
placeholder half needed no check, because `<name>` cannot be told from a shell
redirect without parsing the shell. That is true and was the wrong conclusion:
the answer was to parse the shell. The very next run of §9 hit a third instance.

---

## KB-58
### Eight command blocks could not work when pasted, and one of them was walked past while its neighbour was being fixed

**Status: FIXED**, and the entry is really about the check.

**Symptom.** §9.2, from BASH-C, following the section exactly:

```console
$ "./bin/nexuscore$EXE"
level=ERROR msg="nexuscore: fatal" error="connecting to NEXUSCORE_DATABASE_URL
  (did you run deploy/migrations/0001_init.sql against it first?):
   pgstore: ping: dial tcp: lookup …: no such host"
```

`lookup …` — the hostname is a typographic ellipsis, because the block said
`export NEXUSCORE_DATABASE_URL='postgres://…'` and it was pasted, which is what
a command block is for. The error is exactly right and reads like a network
fault.

**Why this is one entry and not eight.** It is one shape: *a command block
containing something no shell can use*. It had already been found twice in the
same week — `<id>` in §8.4 ([KB-56](#kb-56)) and `/c/Users/you` in §9.1
([KB-57](#kb-57)) — and both times it was fixed where it was found. This third
instance was **eight lines above two lines that were being edited to fix the
second**, and was not seen, because reading is how it was being looked for.

The sweep that followed found five more: `<bot token>` and `<api key>` in
`SETUP.md` §6, §7, §9 and §13 — each stored as a *literal string* in the secrets
store, so the module starts, the provider rejects the credential, and the
operator debugs a token they believe they set — plus `cd <repo root>` in
`FIXING.md` §9 and `ORDER_OF_WORK.md`, and `/tmp/mod-<name>` in `FIXING.md`.
Eight blocks, five documents, one shape.

**The fix.** Every one replaced by something that works verbatim:
`"$(git rev-parse --show-toplevel)"` for the repo root, `$HOME` for the home
directory, the real development URL for the database, a `name=discord` variable
for the module loop, `read -rs` for a credential typed at the prompt (which also
keeps it out of shell history), `${VAR:?message}` where the value must come from
the environment, and `. scripts/manual/credentials.sh` — which already existed
for exactly this — wherever a document was re-inventing a place to type tokens.

**The check, which is the point.** `defectcheck` KB-58 takes every ` ```bash `
block in the six documents a reader is told to run — 98 of them — and applies
two oracles:

- **`bash -n` parses each block.** An unquoted placeholder is a syntax error, so
  this needs no word list at all and cannot be fooled: a redirect, a heredoc and
  a process substitution all parse, and `<repo root>` does not.
- **A four-string list** for placeholders that parse happily because they are
  inside quotes — `…`, `/c/Users/you`, `<bot token>`, `<api key>` — where the
  shell has no opinion and only a reader can have one. Trailing comments are
  stripped first, quote-aware, so `# …and the rest` stays legal.

Verified in both directions: it fires on all four defect shapes and stays silent
on a redirect, a heredoc and an ellipsis inside a comment.

**Why `KNOWN_BUGS.md` and `FIXED_BUGS.md` are excluded.** Their fenced blocks are
*evidence* — a three-line excerpt of a harness, a transcript with the middle
elided. They are supposed not to run, and a check that demanded otherwise would
force this file to stop quoting the code it is about.

**Where the fix fails, and the mitigation.** `bash -n` needs bash on `PATH`. It
is always there when it matters — `defectcheck` is step 17 of `autotest.sh`,
which is a bash script — but a Windows user running `defectcheck.exe` from
PowerShell gets only the string half. *Mitigation:* the check says so, in
`NOT CHECKED`, rather than reporting a green it did not earn.

Parsing also proves a block is *syntactically* runnable, not that it is correct:
`psql "$URL" -f x.sql` ([KB-55](#kb-55)) parses perfectly and does nothing. This
check is one of three that together cover a documented command — KB-56 posts the
JSON bodies to a real server, KB-55's rule is written down in §0.2, and this one
parses the shell. None of the three would have caught the other two's defect.

**Refuse.** Writing `<repo root>` and adding a note that says "substitute your
own". Every one of these had that note. A block that is displayed as
copy-pasteable is copy-pasted, and the prose beside it is read afterwards, if at
all — which is the honest reason all eight survived review by a person and none
survived one run of `bash -n`.

---

## KB-59
### §9 could not be completed as written, and its own log hid why

**Status: FIXED** (in the document; nothing in Core misbehaved). Found on the
first run of §9 that got as far as starting Core.

**Symptom.** Three things at once, from one BASH-C log:

```
level=ERROR msg="module: failed to start" module=discord
  error="… open gateway (…): websocket: close 4004: Authentication failed."
level=ERROR msg="module: failed to start" module=telegram
  error="… telegram: secret \"telegram.bot_token\" is not set …"
…
notepadpp: dropping event …: write request: content is required   ← ×3, every minute, forever
```

and `GET /api/v1/scenarios` answering `[]`.

**Why, part one — the tokens.** §9.2 started Core and then said, in prose after
the block, that the bot tokens "go in the secrets store, not the environment",
with a pointer to `SETUP.md` §4. It gave no command. A module under Core reads
its credential from the secrets store and cannot see the environment at all, so
§9 as written could never reach step 3 — *type `foo` in the Discord channel* —
because the bot was never up to answer. §4 passing makes this worse rather than
better: §4's harnesses read the *environment*, so the same token can be valid
there and absent here, which is exactly what the two errors above are saying —
`not set` for the one that was missing, `4004` for the one that was stale.

**Why, part two — the flood.** §8 and §9 share one PostgreSQL, and everything
§8.1–§8.4 creates lives in it. §8's teardown said "Ctrl+C the Core" and stopped
there, so §9 booted with `rules=5`, `schedules=1`, `workflows=1` inherited —
including §8.2's `@every 1m` heartbeat wired to a rule that publishes
`module.notepadpp.write_request` with a payload that has no `content` field.
Notepad++ refuses it ([KB-49](FIXED_BUGS.md#kb-49) working exactly as designed)
and logs a line each time, one per surviving duplicate rule, once a minute, for
as long as §9 runs. §9's Core log is the only place §9 reports anything, and it
was full of correctly-refused events nobody asked for.

**Why, part three — the checks were unrunnable.** §9.4's steps 1 and 5 put whole
`curl` commands *inline in a numbered list*. Pasted into bash, the markdown
backticks are command substitution: the shell runs the `curl`, then tries to
execute its output as a command — `bash: []: command not found`. The output was
right there in the error message and unreadable as output.

**The fix.**

- §9.2 gains the missing step: `read -rs` for each token, two `PUT
  /api/v1/secrets/{key}`, then `POST /api/v1/modules/{name}/start` for each —
  **no Core restart**, because that route exists to retry a failed module. The
  expected first-run failure is now documented as expected, with both error
  shapes and what each means.
- §8's teardown gains the three `DELETE`s and a count that must read `0` before
  §9 starts. §9's prerequisites say the same thing from the other side.
- §9.4's two commands moved into fences, with the backtick trap named.
- New **§9.3a**: how to watch the run from a terminal — `curl -sN` on
  `/api/v1/events/stream`, and the five topics one save should produce, in
  order. §9 has no browser in it and every other check in it asks you to look at
  Notepad++, Obsidian or Discord; the bus is the only view that shows the middle
  of the chain rather than its ends.

**Verified against a real Core**, not reasoned: the secrets round-trip answers
`204` and `GET /api/v1/secrets` returns keys with no values; the stream emits
`: ok` on connect with nothing published; and — the claim worth proving — with
the secret stored and `POST /api/v1/modules/telegram/start` called on the failed
module, the error *changes* from `secret … is not set` to `unauthorized` from
`api.telegram.org`. The module re-read the store; no restart was needed.

**Where the fix fails, and the mitigation.** Nothing checks that the secrets
store holds what the modules need — `b6_preflight.sh` validates the *environment*
tokens, because that is what it can reach before Core exists. It now says so in
its closing text instead of leaving it as a comment in the source.
*Mitigation:* `GET /api/v1/secrets` lists the keys, and §9.2 runs it one line
after storing them.

**Refuse.** Making a module fall back to the environment when its secret is
missing. It would have made §9 work today and quietly undone the boundary the
secret scope exists to draw — a module could then read any `NEXUSCORE_*` in
Core's environment, which is the whole thing `bogus-token:` in §4 exists to
prove it cannot.

---

## KB-60
### A test asserting "nothing is set" read the operator's own folder path

**Status: FIXED.** Found by running `./autotest.sh` in the window that had just
finished §9 — two failures out of twenty, neither of them a defect in Core, and
neither caused by the file cleanup performed in the same session.

**Symptom.**

```console
$ ./autotest.sh
== 4. go test ==
FAIL  --- FAIL: TestSettingNamesThePerInstanceVariableWhenUnset
          modulekit_test.go:52: got "C:/Users/Z/NexusNotes" from nothing
== 15. sync manager end-to-end (synccheck) ==
FAIL  two-node: opening NEXUSCORE_SYNC_TEST_DB_A: pgstore: ping:
      dial tcp 192.168.0.5:5443: No connection could be made…
  TOTAL: 23 passed, 2 failed
```

**Why, the first one — and this is the real defect.** `Setting("notes-c",
"notepadpp", "folder_path")` consults two variables: the per-instance
`NEXUSCORE_NOTES_C_FOLDER_PATH`, then the template's
`NEXUSCORE_NOTEPADPP_FOLDER_PATH`. The test asserted the result is empty and
called that "from nothing" — but it never *made* it nothing. §9.2 exports
`NEXUSCORE_NOTEPADPP_FOLDER_PATH` for real, so a developer who ran §9 and then
the suite in the same window had the test read their own folder and report it as
a defect in `Setting`.

Its two sibling tests in the same file use `t.Setenv`, and the test four lines
below it uses `t.Setenv(EnvModuleID, "")` for exactly this purpose. This one was
the only place in the tree that assumed a clean shell — **established by
measurement, not by reading**: the whole suite was run with the §9.2 exports
present and again without them, and the difference was this one test.

**Why, the second one.** `synccheck` skips the two-node half when
`NEXUSCORE_SYNC_TEST_DB_A/B` are unset and runs it when they are set. §6's
teardown removed the containers and said nothing about the variables, so the
shell went on naming two databases that no longer existed. `synccheck` is right
to fail: you asked for the check by leaving the variables set. The address in
the error is `host.docker.internal` resolved to the host's LAN address, which is
§6 working as designed.

**The fix.**

- `modulekit_test.go` blanks both names with `t.Setenv` before asserting, using
  `SettingName` rather than literals so the test cannot drift from what
  `Setting` looks up. It now passes with the variables exported and still fails
  if the guard is removed — verified both ways.
- §6's teardown gained `unset NEXUSCORE_SYNC_TEST_DB_A NEXUSCORE_SYNC_TEST_DB_B`
  beside its `docker rm -f`, and so did §0.4's between-sections block. A
  teardown that removes the thing and leaves the pointer to it is half a
  teardown.

**What the cleanup did *not* break, checked rather than assumed.** The same
session untracked five `*.go.<digits>` leftovers, deleted build artifacts and
`tmp-watch/`, moved `DOC_CLEANUP_PLAN.md` to `history/` and restored
`web/package-lock.json`. None of it is an input to either failure: the failing
test was reproduced from a tree that never contained any of those files, steps
1–3 (`gofmt`, `go vet`, three builds) passed, step 19 built the dashboard from
the restored lock file, and a link check across every document reports zero
broken references after the move. The `*.go.<digits>` files could not have been
compiled in the first place — Go only reads paths ending in `.go`.

**Where the fix fails, and the mitigation.** Nothing stops a *new* test from
reading the ambient environment. A check would mean running the whole suite
twice, once with a decoy variable exported — minutes of CI to protect a class
with one member, now zero. *Mitigation:* `go test` already fails loudly when it
happens, which is how this was found; §0.2 rule 3 and the block at the top of
`MANUAL_TESTS.md` remain the operator-side answer.

> **The paragraph above was wrong about the size of the class, and
> [KB-62](#kb-62) is the correction.** "One member, now zero" was a count of the
> places that had been *looked at*, not of the places that had the property, and
> it was written without a search. Two more were found the next time somebody ran
> the suite in a §6 window: `onecheck` handed its Core the whole of
> `os.Environ()`, and the `pgstore` tests reported a database nobody had started
> as a `pgstore` failure. The mitigation named here — "`go test` fails loudly" —
> is the mechanism, not the answer: failing loudly about the wrong thing is what
> both of them did.

**Refuse.** Making `autotest.sh` clear `NEXUSCORE_*` before step 4. It would
have hidden this test's defect instead of fixing it, and step 4 is *supposed* to
see `NEXUSCORE_DATABASE_URL` — that is how the `pgstore` tests run against a
real database when you have one. The test had to stop caring; the suite had to
keep caring.

---

## KB-61
### §9.5 wrote to the filesystem root, and §9 never mentioned that a folder census is opt-in

**Status: FIXED** (documents and one check; Core behaved correctly throughout).
Two findings from one §9 run, both of which made a working system look broken.

**Symptom, the first.**

```console
$ printf 'from the folder to the vault\n' > "$NEXUSCORE_NOTEPADPP_FOLDER_PATH/door-2.txt"
bash: /door-2.txt: Permission denied
$ ls "$NEXUSCORE_OBSIDIAN_VAULT_PATH"
ls: cannot access '': No such file or directory
```

**Why.** §9.5 was written to run in BASH-B and used two variables that §9.2
exports in **BASH-C**. Variables do not cross windows — that is §0.2 rule 1, the
first rule in the file — so both were empty, `"$EMPTY/door-2.txt"` became
`/door-2.txt`, and every door after the first failed for a reason that was not
about doors at all. Doors 3 and 4 failed the same way on the two chat ids, which
`credentials.sh` exports into BASH-A.

**The `Permission denied` was the lucky outcome.** With write access to the root
— which Git Bash on Windows has, at `C:\` — the write *succeeds*, the check that
follows looks in the folder it meant to, finds nothing, and reports the module
as broken while a stray file sits at the top of the drive.

**Fixed** by giving §9.5 its own opening block that exports what it needs, and by
guarding every path built from a variable with `${VAR:?message}` so the shell
refuses rather than writing to the root. `defectcheck` KB-58 now fails on any
documented `>`, `rm`, `mkdir`, `cp`, `mv` or `touch` whose target starts with an
unguarded `$VAR/` — it found this line, and two older ones in `OPERATIONS.md`
that had the same shape and had been there far longer.

**Symptom, the second.** A note already in the watched folder is invisible: the
transfer chain does nothing until the file is deleted and saved again.

**Why.** A folder module publishes a census of what is already present only when
asked. `announceExisting()` reads `NEXUSCORE_<ID>_ANNOUNCE_EXISTING` and
**defaults to false**, so by default a pre-existing file produces no event of any
kind — not `created`, not `existing`, nothing. With the census on it publishes
`op: existing`, which is deliberately *not* `created`, for the reason
`folderkit.WalkExisting` gives: a census that claimed to be a creation would make
every "a new file appeared" rule fire for the whole folder on every restart, and
for §9.3's pair that means rewriting every note into the vault at each boot.

None of that was in §9. The section said to save a note and watch it transfer,
which works only if the save happens while the module is already watching.

**Fixed** by a new **§9.3a** covering all three parts, because any one alone
still does nothing: the setting on the module, a rule matching `op: existing`,
and the ordering — the census is published inside the module's Start, so the
rule has to exist first. On §9's PostgreSQL deployment Core loads rules before it
starts modules, so creating the rule and restarting Core is enough; against a
Core that is already running, the census fired long ago and only a module
restart replays it.

**Verified by replaying the whole chain both ways**, not by reading:
with `NEXUSCORE_NOTEPADPP_ANNOUNCE_EXISTING` unset a file already in the folder
produced no event and never reached the vault; with it set and the rule created
before the restart, the log showed `announcing 1 file(s) already present as
op=existing`, the read followed, and the file arrived in the vault with its
bytes. An earlier draft of this entry's fix named only the rule — it would have
changed nothing, and running it is what caught that.

**Where the fix fails, and the mitigation.** The guard check only sees targets
that *begin* with a variable. `cd "$DIR" && echo x > file` is the same hazard and
is invisible to it, as is any path assembled in a variable first. *Mitigation:*
the failure it does catch is the one that has now happened, and the shape it
enforces — `${VAR:?}` — is the thing to copy when writing a new block.

**Refuse.** Making the census the default so §9 "just works". It would trade a
missing sentence in a document for a thousand writes per boot on every real
folder, and `WalkExisting`'s comment already refused that trade for the right
reason.

---


## KB-53
### Deleting a note does not turn its scenario off

**Status: OPEN.** Found by B5, which is where it stopped being invisible.

**Symptom.** Delete a note that had directives in it. The bot goes on answering
from it, and captures go on being filed, for as long as Core runs. Nothing in
the log says why.

**Reproduce.** `scenario-test.sh` step 15 does it on purpose: it deletes the note
and sends a matching message, and the engine still asks for the capture to be
appended. The step asserts the *consequence* is contained, not that the defect is
gone.

**Why.** The engine loads a scenario from `read_result` and unloads one when the
note compiles to nothing — that is what emptying a note does, and it is the only
removal path there is. A **deleted** file produces `file_changed`/`note_changed`
with `op: "deleted"` and no `read_result` at all, and the engine subscribes to
neither. `docs/SCENARIO_SPEC.md` only ever documented emptying, so this is a gap
in the design rather than a mistake in the code.

**Why it matters more since B5.** A capture now writes back into the note that
produced it. With the note gone there is nothing to write into, and the naive
behaviour — create it — puts back a file the user deleted, holding the appended
lines and none of the directives. The self-write guard suppresses the change, so
nothing recompiles and nothing notices; the resurrected file grows on every
matched message. **That half is closed:** `folderkit.ContentFor` refuses an
append to a file that is not there and says why. What is still open is the
scenario going on matching.

**The fix.** The engine handles a delete the way it handles an empty note:
subscribe to the two change topics, and on `op: "deleted"` remove the scenario
whose `Source` is `<module id>:<path>`. `Load` already has the removal; this is
a second way to reach it.

**Why it works.** `Source` is exactly `<module id>:<path>`, built in
`onReadResult` from the same two values a delete event carries, so the key is
already there and needs no new bookkeeping.

**Why it was not done sooner.** It was not visible. A scenario nobody can see is
still answering looks like the bot working, and the folder is the source of
truth only for notes that *exist* — nothing in B1–B4 ever asked what an absent
one means.

**Where the fix fails, and the mitigation.** The two folder modules name their
change topic differently on purpose — `file_changed` and `note_changed` are the
module's public contract — so the engine has to match both, which is the one
place it would learn a module's vocabulary. *Mitigation:* two suffix constants
beside the three it already has, matched the same way; it learns two strings, not
what a module's settings mean. A rename with no delete event (KB-22) still leaves
a stale scenario, and that is KB-22's to fix.

**Refuse.** Unloading on *any* change event rather than on a delete. A save is a
change too, and a scenario that unloaded on every save would be off for as long
as the re-read took.

---

## KB-46
### Nothing stopped a second copy of one Core running the same modules

**Status: PARTLY FIXED, on two counts.** Duplicate-Core startup is closed and
verified. **Two things filed under this entry are not:** orphan module adoption
(the second symptom below — the lock does not reach it) and the cross-machine
case. The cross-machine half is **a real need, deliberately deferred** — not speculative,
and not forgotten. Two Cores sharing one database is a deployment this project
targets; the reason it is not built is stated in *Where the fix fails* and it is
about verification, not doubt. Deferred is a decision with a date on it; skipped
is a decision to never revisit. This is the first.

**Symptom.** Start the same Core twice — by hand, or because a service manager
restarted one that had not finished exiting, or because the window was closed
to the tray rather than stopped — and both copies run. Neither notices. This
does not fail; it **works twice**: two Telegram bots sharing one token both
answer every message, two AI modules both bill for every completion, two folder
watchers race to write the same file. Nothing errors, and nothing in a log says
why.

The neighbouring case is worse, and **is still open** — see the correction
below. Point a fresh Core at a module address that something is already
listening on:

```console
$ curl -H "$AUTH" $U/api/v1/modules
[{"name":"ping","status":"registered"}]
```

Core reports a module it never spawned, will drive it, and says nothing. There
is no ownership record, so "my module" and "a leftover from the last run" are
indistinguishable.

> **Correction, made after this entry was first written.** The paragraph above
> was filed as part of the symptom, and the fix below does **not** address it.
> The lock guards *Core startup*; it does nothing about which process answers on
> a module's configured address. Re-verified: with the lock held, a Core still
> adopts a `ping` it never spawned and reports it `registered`.
>
> An entry that describes two symptoms and fixes one is the KB-30 failure —
> documentation claiming a state the code is not in. Orphan adoption is
> restated as an open gap under *Where the fix fails*, where it belongs, and it
> is why this entry is **PARTLY FIXED** on two counts rather than one.

**Reproduce.** Start Core, then start it again with the same
`NEXUSCORE_NODE_ID`. Before this, both served.

**Why.** Nothing owned the question. Core had no identity beyond its listen
address, and a bind conflict only catches the copies that share a port —
which the interesting ones do not, because the thing they actually share is the
module set and the credentials.

**The fix, local half.** `core/internal/instance`: a lock file holding the
holder's pid, node id, host, listen address and start time, taken at boot after
configuration is validated and **before** a database is opened, a port is bound
or a module is spawned — because each of those has a side effect a second copy
should not be having. A live holder is refused, by name:

```
another NexusCore is already running this configuration: node "demo", pid 41
on host listening on 127.0.0.1:8330, running since 2026-08-04T12:34:03Z.
       Stop it, or run this one with a different NEXUSCORE_NODE_ID and NEXUSCORE_LISTEN_ADDR.
       If that process is gone, the record is at /…/demo.lock and can be removed.
```

A holder whose process is **gone** is reclaimed. `NEXUSCORE_INSTANCE_LOCK=none`
turns it off.

**Why it works.** The refusal happens before any side effect, so a refused Core
has done nothing. The message names the process to stop, which is the entire
user experience of this feature — someone sees a Core refuse to start and needs
to know which of the things on their machine to close. That is also why it is a
pid and a liveness check rather than an OS advisory lock: `flock` releases
itself when the holder dies, which is a better guarantee and a much worse
error, because it cannot say *who*.

Reclaiming a dead holder matters as much as refusing a live one. A lock that
must be deleted by hand after a crash teaches people to delete lock files
reflexively, and that habit defeats the protection permanently.

**Why it was not done sooner.** Single-instance was assumed everywhere and
written down nowhere. The assumption held while there was one Core on one
machine with one of each module, and it stopped holding the moment the same
template could serve two instances (KB-45) — which is why these two arrived
together.

**Where the fix fails, and the mitigation.**

- **A second Core on another machine sharing one database is not covered.** A
  file cannot see it, and this is a deployment the project targets rather than a
  hypothetical. *Mitigation:* none today — this is the deferred half. The
  design: a `core_instances` table keyed on node id, holding pid, host, listen
  address, started-at and a heartbeat; boot refuses when a row for this node id
  has a recent heartbeat. It is not built because it cannot be verified from a
  session with no PostgreSQL, and shipping a guard nobody has watched refuse
  anything is how a guard that does not work gets trusted. See
  `MANUAL_TESTS.md` §1 for where its check belongs.
- **Orphan module adoption is untouched.** Core dials whatever answers on a
  module's configured `_ADDR` and reports it `registered`, with no check that it
  is the process Core spawned or that it is the right module at all. That was
  half the filed symptom and the lock does not reach it: the lock is about
  *this Core starting twice*, not about *which process owns a port*.
  *Mitigation:* none. The fix is a handshake — Core asks the process on that
  address for its module id and refuses a mismatch — which is small, and is not
  built because nothing has needed it yet. It matters most for
  `_ADDR`-configured modules; a `_COMMAND`-spawned one is Core's own child.
- **The default lock path was wrong until it was corrected.** It was keyed on
  the node id alone, which defaults to the hostname, so two deliberately
  different Cores on one machine — different port, different database — collided
  and the second was refused with *"already running this configuration"* when
  nothing was shared. Now keyed on node id **and listen address**.
  *Mitigation:* the case is a regression check
  (`TestDefaultPathSeparatesCoresOnOneMachine`). Note which direction the bug
  ran: a **false refusal**, whose obvious workaround is deleting the lock file —
  the one habit that disables the guard permanently. Worth remembering when
  tightening this further.
- **A pid can be reused.** A dead holder's pid reassigned to an unrelated
  process reads as live, and Core refuses when it did not need to.
  *Mitigation:* the start time is in the record, so the message shows an
  implausible one; the escape is `NEXUSCORE_INSTANCE_LOCK=none` or removing the
  named file. Rare enough to prefer over the alternative failure.
- **It guards the Core, not each module.** Two Cores with *different* node ids
  and overlapping module sets are still two Cores running the same bot.
  *Mitigation:* the node id defaults to the hostname, so the default
  configuration collides and is caught; a deliberately different node id is a
  decision someone made.
- **The lock is not held under an OS handle,** so a `kill -9` leaves the file
  and the next start does the reclaiming. *Mitigation:* that is the designed
  behaviour, not a gap — see above on why manual cleanup is the worse outcome.

**Refuse.** Deleting the lock file as a matter of course in a start script.
That is the workaround that removes the protection while leaving the
reassurance, and it is the reason `NEXUSCORE_INSTANCE_LOCK=none` exists as a
documented setting instead: off is a decision someone can write down and find
later, a deleted file is not. Equally refuse "warn and continue" — the whole
problem is a state that produces no errors, and a warning in a log nobody reads
is indistinguishable from the silence it replaces.

**Verified by** `go test nexuscore/core/internal/instance` (eleven cases,
including stale reclaim, corrupt-file reclaim, release-ownership and the
liveness check itself) and `./scenario-test.sh` checks 6 and 7. The
cross-machine half has no check, because it is deferred rather than built —
see its entry in the live worklist above.

---

## KB-62
### Two harnesses reported an absent database as a defect in the code

**Status: FIXED.** Found by running `./autotest.sh` on Windows in a shell that
still had `NEXUSCORE_DATABASE_URL` exported from an earlier session, with no
PostgreSQL running. Two steps of twenty-one failed, neither of them a defect in
Core, and the suite's own summary said so in a way that pointed nowhere:

```console
== 4. go test ==
      --- FAIL: TestPgstoreRoundTrip (0.00s)
          pgstore_test.go:32: Open: pgstore: ping: dial tcp 127.0.0.1:5432:
          connectex: No connection could be made because the target machine actively refused it.
      … six more, identically ×7
== 21. one executable, end to end (onecheck) ==
FAIL  onecheck end-to-end
      FAIL: Core never answered /healthz on http://127.0.0.1:56275
========================================
  TOTAL: 24 passed, 2 failed
========================================
```

**Reproduce.** From the repository root, with nothing listening on 5432:

```bash
export NEXUSCORE_DATABASE_URL="postgres://nexuscore:nexuscore@127.0.0.1:5432/nexuscore?sslmode=disable"
go test nexuscore/core/internal/store/pgstore/...          # 7 FAIL, before the fix
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go build -o /tmp/onecheck  nexuscore/core/cmd/onecheck
/tmp/onecheck -core /tmp/nexuscore                          # Core never answered /healthz
```

**Why, the first one.** The `pgstore` tests skip when `NEXUSCORE_DATABASE_URL`
is unset, which is the right instinct asked of the wrong thing: the question
that decides whether they can run is not *is the variable set* but *is a
database there*. A variable naming a database that is gone — which is what
[KB-60](#kb-60)'s §6 teardown leaves behind — sent all seven into
`t.Fatalf("Open: …")`. `FAIL` in that column asserts that `pgstore` is broken.
Nothing in that run had reached `pgstore` at all.

**Why, the second one.** `onecheck` built its Core's environment with
`append(os.Environ(), …)`. Two consequences, and the loud one is the lesser:

- `NEXUSCORE_DATABASE_URL` reached a Core that `onecheck` intends to run on
  `memstore`. Core is right to exit — it was pointed at a database and could not
  have it — so the check reported the only thing it could see, `Core never
  answered /healthz`, naming nothing that leads back to the shell.
- Quieter, and the reason this is filed rather than shrugged at: the environment
  **wins** over the settings file by design (`config.ApplyFile`, and the reason
  is written there). Every other exported `NEXUSCORE_` variable therefore
  supplied a setting `onecheck`'s own settings file names, while the check went
  on printing *the file supplied the listen address, module list and both folder
  paths*. The failing run showed `settings=5` where the file holds seven; two had
  been taken from the shell and the line above still claimed the file. A check
  that overstates what it proved is the failure `onecheck` exists to prevent,
  occurring in `onecheck`.

**The fix.**

- `pgstore.Unreachable(err)` — one exported predicate beside `Open`, whose
  errors it classifies. True only for a `*net.OpError` with `Op` `"dial"`: the
  connection was never established, so no server was reached.
- The seven tests route through one `openTestStore` helper, which skips on
  `Unreachable` and still `t.Fatalf`s on everything else. Eight repeated lines
  per test became two, so there is now one place where this decision is made.
- `onecheck` builds its child environment with `hermeticEnv()`, dropping every
  `NEXUSCORE_` variable before adding the six it owns. `clustercheck`,
  `synccheck` and `scenario-test.sh` all did this already; `onecheck` was the
  one that did not.
- `synccheck` was asking the same question with the same type and getting it
  slightly wrong — *any* `*net.OpError` counted — and now calls `Unreachable`
  too. See *Why it works*.

**Why it works.** The predicate is a type, not a substring. Connection-refused
reads differently on every platform (`connectex: No connection could be made…`
on Windows, `connect: connection refused` on Linux), so a check that greps for
one behaves differently depending on who runs it; and `syscall.ECONNREFUSED` is
not what Windows returns either ([golang/go#45621](https://github.com/golang/go/issues/45621)),
so that spelling passes on a Linux CI box and quietly stops working on the
machine this ships to. `Op == "dial"` is the part that carries the other half of
the meaning: a server that accepts the connection and then drops it mid-handshake
fails with the same `*net.OpError` carrying `Op` `"read"`. Something *is*
listening in that case, so it is a finding — which is exactly what `synccheck`'s
own comment promised and its code did not do.

**Where the fix fails, and the mitigation.** A `pgstore` regression that breaks
the DSN itself — mangling the port, say — would produce a dial failure against a
database that is genuinely running, and these tests would skip rather than fail.
The window is narrow (the skip prints the address it dialled, beside a database
the operator knows they started) and it is not the only net: Core fails at boot
on the same error, `onecheck` and `scenario-test.sh` run a real Core, and
`synccheck` refuses a `memstore` Core by design. *Mitigation:* the skip is
never silent — it names the address and says *pgstore was not checked here*.

**Refuse.**

- **Deleting the `pgstore` tests, or making them skip on any `Open` error.**
  Skipping on any error is a guard that can never miss: break the SQL and the
  suite goes green. The line has to be *unreachable*, not *unhappy*.
- **Making `autotest.sh` clear `NEXUSCORE_*` before step 4.** [KB-60](#kb-60)
  already refused this and the reason still holds: step 4 is *supposed* to see
  `NEXUSCORE_DATABASE_URL`, because that is how the `pgstore` tests run against a
  real database when you have one. The harness had to stop miscounting; the
  suite had to keep caring.
- **Telling the operator to `unset` it and closing this.** That is the fix that
  works on the run where somebody remembers, which is the same non-fix
  [KB-60](#kb-60) settled for and the reason there was a second occurrence to
  find.

**Verified by** `defectcheck` ×2 — `Unreachable` classifying a refused dial and
an accepted-then-reset connection, and `onecheck`'s environment held closed —
plus the suite run four ways: variable unset, set with nothing listening, set to
a host that does not resolve, and set to an open port that is not PostgreSQL
(that last one still fails, which is the point). `onecheck` was re-run with
`NEXUSCORE_DATABASE_URL`, `NEXUSCORE_MODULES=ping`, `NEXUSCORE_RULES_ENABLED=0`
and `NEXUSCORE_SCENARIO_ENABLED=0` all exported: it passes, the settings file
supplies all seven settings, and `ping` never starts. Both fixes were watched
failing with the fix removed. **Not verified:** the tests' own assertions against
a real PostgreSQL — there is none in this sandbox ([FIXING.md](FIXING.md) §0.4),
and that half is [MANUAL_TESTS.md](MANUAL_TESTS.md) §6's.

---

## Where these came from

| Source | What it contributed |
| --- | --- |
| `AUDIT.md` | A-1→A-3, B-1→B-5, C-2/C-4/C-5, D-3 — a design review as of the Plan D merge, with reproductions |
| `RUNBOOK.md` §4, §8 | The five traps and the defect status table, reproduced against a running Core |
| `PLAN_BDEFGH_MERGE.md` | The lineage's view: which defects each module plan collided with |
| `PLAN_I_MERGE.md` | KB-1's remaining half, and KB-2/KB-9 escalating from hypothetical to reachable |
| Module READMEs | KB-22 through KB-28 — the *Known limits* sections, which were never in this register |
| `web/README.md` | KB-26 |
| This sweep | Fixes and regression checks for KB-1..KB-8, KB-13, KB-14, KB-18, KB-19, KB-21; `defectcheck` |
| The Plan K sweep | KB-29 through KB-32 — the test harness, the compose migrations, and two documents that had drifted away from the code they describe |
| The Plan M merge | No new entries. It found one defect in its own harness — the startup log wrote a peer's database password, because Plan L logged peer addresses and Plan M turned a peer address into a connection string — and fixed it in the same change (`sync.RedactPeerAddr`), so it was never a shipped defect. It also widened KB-16 and KB-32 above, which is where its operational cost lands. |
| The first §5 Part B run | KB-43 — the web mock and the Core disagree about whether starting a module is an event. Found within minutes of first pointing the dashboard at a real Core, which is the argument for Part B existing at all. |
| The first live Discord run | KB-40 — the harnesses could detect a start failure but not explain one. Found the moment a real credential was pointed at them, which is the whole argument for MANUAL_TESTS §4 existing. |
| The first Windows `go test` run | KB-45 through KB-39 — an ordering defect the Linux clock hid, a Windows rename that no POSIX test could reach, and two fixtures that failed a correct tree. Three of the four failures were in test code; the fourth was real and had been shipped. |
| The first §6 run | KB-44 — the section's setup procedure could not produce two databases capable of replicating to each other, so the harness failed before it checked anything. Nothing was wrong with sync: once the peer address was resolvable from inside node B's container, all thirteen checks passed on the first attempt. A procedure that had never been executed was wrong in exactly the place reasoning cannot reach. |
| The Plan N merge | Two entries, KB-33 and KB-34, both open and both known before the code was written. KB-33 is the one that matters: the workflow engine can publish into a module that charges per event, and KB-2's limits live inside `rules.Engine` where it cannot reach them. KB-34 is a documented compromise rather than an oversight — four of five modules publish no result, so a step against one of them cannot mean more than "the request was sent". |

---
