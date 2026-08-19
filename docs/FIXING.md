# FIXING — the procedure for closing a defect without leaving it half-closed

Written for a Claude session, and usable by hand. The project is feature-done;
what is left is stabilisation. That phase fails in three specific ways, and this
file exists to make each one impossible to reach by accident:

| Failure | What it looks like six weeks later |
| --- | --- |
| **Abandoned bug** | A register entry nobody can reproduce, a fix nobody can find, and no way to tell which |
| **Empty call** | A function that is invoked, returns cleanly, and does nothing the caller believed it did |
| **Function placeholder** | A signature that exists so a caller compiles, with a body that was going to be written later |

Every step below is a gate. **A gate that has not been run has not passed.**
Do not record a step as done on the strength of having read the code.

---

## §0 — Ground truth before you touch anything

### 0.1 The toolchain

This is a Go workspace (`go.work`), not a single module. `./...` does not work
from the repository root — it fails with *"directory prefix . does not contain
modules listed in go.work"*. Use the explicit package list:

```bash
PKGS="nexuscore/core/... nexuscore/proto/... nexuscore/deploy/... nexuscore/modules/ping/... \
nexuscore/modules/discord/... nexuscore/modules/telegram/... nexuscore/modules/ai/... \
nexuscore/modules/obsidian/... nexuscore/modules/notepadpp/..."
```

Go 1.22.x. Do not set `GOFLAGS=-mod=mod` — workspace mode rejects it.

### 0.2 Run from the repository root. Always.

`core/cmd/defectcheck` opens `autotest.sh`, `core/internal/api/server.go`,
`core/internal/store/pgstore/pgstore.go` and `docs/OPERATIONS.md`, so it has to
know where the repository is. It finds it by walking up for `go.work`, or you
can name it with `NEXUSCORE_REPO_ROOT`.

Run it from somewhere with neither and it refuses:

```console
$ cd /tmp && ./defectcheck
defectcheck: no go.work in /tmp or any directory above it, so the repository root could not be found.
       Several checks read source files (autotest.sh, api/server.go, pgstore.go) and cannot run without it.
       Run defectcheck from the repository root, or set NEXUSCORE_REPO_ROOT to it.
$ echo $?
2
```

**Exit 2 means "could not run"; exit 1 means "a check did not hold".** Keep
them apart — anything that treats every non-zero status the same will read a
refusal as a regression.

It did not always refuse. It used to fall back to a bare relative path and
report the missing files as `KB-29 FIXED FAIL` and `KB-30 FIXED FAIL ×2` —
three green fixes rendered as regressions, which is the class of defect KB-29
itself was filed for, occurring in the tool that adjudicates KB-29. That was
[KB-35](FIXED_BUGS.md#kb-35), and it is the first trap in this file because the
lesson generalises: **a harness that cannot do its job must say so, not produce
a verdict.**

From the repository root the same binary prints `PASS: all 37 checks hold`.

### 0.3 What the checked-in suite actually covers

`./autotest.sh` is 22 steps. Verified green in full on 2026-08-04:

| Steps | What | Result |
| --- | --- | --- |
| 1–4 | `gofmt`, `go vet`, build (host + `GOOS=linux` + `GOOS=windows`), `go test` | pass, 0 unformatted |
| 5–10 | one end-to-end harness per module: ping, discord, telegram, ai, obsidian, notepadpp | pass; the live half of discord/telegram/ai **skips** without real credentials |
| 11–16 | rule engine, scheduler, task manager, cluster, sync, workflow engine | pass; sync's two-node half **skips** without two PostgreSQL databases |
| 17 | `defectcheck` — the register, executed, plus two KB-35 assertions | pass, 37 checks + 2, 9 declared NOT CHECKED with reasons |
| 18 | `smoke-test.sh` — HTTP surface against a live Core | pass, 26 assertions |
| 19 | web: `node --test` then `vite build` | pass, 14 tests, 43 modules |
| 20 | `scenario-test.sh` — the system as a whole | pass, 42 checks |
| 21 | `onecheck` — one binary, its own modules, its settings file, end to end | pass; this is the shipping configuration |

**A green run means less than it looks like.** Of the register's 65 entries, 9
are declared unreachable and skipped by design; three module harnesses skip
their live half; sync skips replication entirely. That is where regressions
hide, and it is what §4 is for.

`clustercheck` and `synccheck` both need `-core <binary>` and exit 2 without it.
`autotest.sh` passes it; running them by hand you must too.

### 0.4 What a Claude session can and cannot execute

Established by attempting each one, not by assuming — **and it depends on the
host, so attempt them rather than reading this as a limit.** The table below was
written from a Linux sandbox with none of the right-hand column. A session on
the developer's own Windows machine on 2026-08-19 had every one of the first
four, and used them: two PostgreSQL 16 containers for §6's two-node
replication, `windows_test.ps1` 5/5 including the job object, and the dashboard
driven in a real browser. Only live credentials stayed out of reach, and those
must never be invented.

| Usually available | Needs a host that has it |
| --- | --- |
| The whole Go tree: fmt, vet, build, cross-compile, test | **PostgreSQL** — steps 4 and 15's live halves, §1, §6, §7 |
| All 14 check harnesses, including `defectcheck` | **Docker** — §2 and `scripts/manual/docker_test.sh` |
| `smoke-test.sh` end to end (`curl` + `openssl` present) | **Windows job objects** — a real Windows host; a Linux one runs only the process-group path |
| `node --test` and `vite build` | **A browser** — §5, the dashboard as it renders |
| Anything on `memstore` | **Live Discord / Telegram / AI APIs** — no credentials, and they must not be invented |

The four below are environment quirks of a Linux sandbox rather than project
defects, and should not be filed as bugs:

- `vite build` fails at `emptyDir` because `rmdir` is denied on the mount (build
  with `--emptyOutDir=false` and it passes), and it fails again on
  `@rollup/rollup-linux-x64-gnu` — npm's optional-dependency bug. `npm i
  @rollup/rollup-linux-x64-gnu --no-save` fixes it and leaves `package-lock.json`
  byte-identical.
- `rm` and `mv` are denied inside the working tree. A change that has to delete
  a file ends with the command for the operator to run, not with a stub file.
- **Go is not always on PATH.** Install it into `$HOME` — `/usr/local` is
  read-only — and it costs about a minute:

  ```bash
  curl -sSLO https://go.dev/dl/go1.24.5.linux-amd64.tar.gz
  mkdir -p ~/sdk && tar -C ~/sdk -xzf go1.24.5.linux-amd64.tar.gz
  export PATH=$HOME/sdk/go/bin:$PATH
  ```

- **A tool call is capped at a few minutes and background processes are reaped
  between calls**, so `./autotest.sh` cannot finish in one. Run the steps your
  diff touches individually — each harness is its own binary — rather than
  backgrounding the suite and polling, which returns a log that never advances.

**The five items in the right-hand column are the entire subject of §4.** They
are not excuses; each one has a written procedure and a runnable file.

---

## §1 — The loop

Nine steps. Steps 1, 4 and 6 are the ones that get skipped under time pressure,
and skipping any of them is how a defect becomes abandoned.

### Step 1 — Reproduce it before reading any code

Produce a transcript: the exact command, the exact output, the timestamp. If you
cannot reproduce it, **you do not have a defect yet** — you have a report. Say
so and stop. Do not go looking for the cause of something you have not seen.

If the register already has it, use its **Reproduce** block verbatim. If that
block no longer reproduces, that is itself the finding: either the defect is
gone (and the entry is now wrong in the good direction, which misleads exactly
as much as being wrong in the bad one) or the reproduction has rotted. Fix the
entry in the same change.

### Step 2 — Give it a number before you fix it

Every defect gets an identity that survives the session.

- Already in [`KNOWN_BUGS.md`](KNOWN_BUGS.md)? Use that KB number.
- Already in [`FIXED_BUGS.md`](FIXED_BUGS.md)? **Stop.** A fixed defect that
  reproduces is a regression, not a new bug. Find the `defectcheck` case that
  was supposed to catch it and work out why it did not. That gap is the real
  defect and is more important than the symptom.
- Neither? Append a new `KB-N` to `KNOWN_BUGS.md` **now**, with only *Symptom*
  and *Reproduce* filled in. The remaining sections get written at step 7.

Writing the entry first is what makes abandonment visible: an entry with an
empty *The fix* section is a bug someone walked away from, and it is obvious at
a glance.

### Step 3 — Locate the layer and read its gate

Find the layer in §3. Read its gate command *now*, before editing, so you know
what you will have to satisfy. If the defect spans two layers, both gates apply.

### Step 4 — Write the check that fails, and watch it fail

**Before the fix.** A check written after a fix proves the code you just wrote
does what you just wrote.

Where it goes:

| Kind | Goes in |
| --- | --- |
| Pure function, one package | `_test.go` beside it — `go test` picks it up |
| Register entry, fixed or open | a case in `core/cmd/defectcheck/main.go` |
| Module honouring the gRPC contract | that module's `core/cmd/<name>check/main.go` |
| HTTP surface, status codes, CORS, auth | `smoke-test.sh` |
| Dashboard behaviour | `web/test/*.test.js` |
| Two components disagreeing about one fact | `scenario-test.sh` — the only place that sees it |
| Reachable only outside the sandbox | §4 — a runnable file plus written instructions |

Run it. It must fail, and **it must fail for the stated reason.** A check that
fails because a path is wrong (§0.2) is not evidence of anything.

### Step 5 — Fix the cause

Two rules, and they are the ones this document exists for:

**No empty call.** Every function you add or touch must do the thing its name
claims by the time you leave it. If it returns a value the caller branches on,
that value must be computed, not defaulted. Search the diff for a return that
is unconditionally the zero value.

**No function placeholder.** Do not add a signature to make a caller compile.
If the body cannot be written now, the caller does not get written now either.
The one legitimate exception is a generated or embedded interface stub —
`modulev1.UnimplementedModuleServiceServer`, protobuf's `ProtoMessage()` — where
the empty body *is* the contract.

If a fix turns out to need something you cannot build in this session, do not
leave a scaffold behind. Revert to a clean tree and record what is needed in the
KB entry's *Why it was not done sooner*. **A recorded gap is worth more than a
stub**, because the stub will be read as finished work.

### Step 6 — Prove it, twice

1. The check from step 4 now passes.
2. The layer gate from §3 passes.
3. `git stash` your fix. The check fails again. `git stash pop`. — This is the
   step that catches a check which passes for an unrelated reason, and it takes
   twenty seconds.

### Step 7 — Write the parts of the entry that stop it coming back

Finish the KB entry. Seven parts; the last three are the ones that matter and
the ones that get skipped:

- **Why** — the mechanism, not the symptom restated.
- **The fix** / **Why it works** — the reasoning, so the next person does not
  undo it while tidying.
- **Where the fix fails, and the mitigation** — every fix has an edge. *A fix
  presented without one is a fix nobody has finished thinking about.* If you
  cannot name the edge, you do not understand the fix yet.
- **Refuse** — the tempting workaround that hides the symptom, removes a
  feature, or moves the cliff somewhere quieter. Named so nobody reaches for it
  by accident later.

### Step 8 — Move the entry, and keep the index whole

Fully fixed? Move the body to `FIXED_BUGS.md` and update its row in the
`KNOWN_BUGS.md` index — **the index keeps all 34 rows, fixed and live.** Twenty
Go files cite `docs/KNOWN_BUGS.md KB-N` in comments; the index is what keeps
those citations landing somewhere true. Never delete a row.

Partly fixed? It stays in `KNOWN_BUGS.md`. Say precisely which half closed and
which half did not. "Partly fixed" without that split is a way of not saying it
is open.

### Step 9 — Full suite, from the repository root

```bash
cd "$(git rev-parse --show-toplevel)" && ./autotest.sh
```

22 steps. Not the one you touched — the whole thing. Fixes in this codebase
cross layers: the rule engine publishes on module topics, the workflow engine
publishes on the same ones, and the API and dashboard both read what they store.

Then run §5.

---

## §2 — The three prohibitions, as commands

Run these over your diff before you call anything done. Each is a real
detector, not a reminder.

### Abandoned bug

```bash
# A register entry with no fix written, or a KB number that no check mentions.
grep -n "^## KB-" docs/KNOWN_BUGS.md | while read -r l; do
  kb=${l#*## }; grep -q "$kb" core/cmd/defectcheck/main.go || echo "no defectcheck case: $kb"
done
# Cross-check: every "NOT CHECKED" must state why, on the same line.
grep -A20 "NOT CHECKED here" core/cmd/defectcheck/main.go | grep "KB-"
```

Nine entries are legitimately not checked and say so in `defectcheck`'s own
output. Any *tenth* one is an abandoned bug.

### Empty call

```bash
# A returned error that is discarded outside a cleanup path.
git diff -U0 | grep -nE "^\+.*_,? ?=[^=]" | grep -viE "Close|Kill|StopAll|Encode|Decode|Remove"
# A function whose body only returns the zero value.
git diff -U0 | grep -nE "^\+\s*return (nil|nil, nil|\"\"|0|false)\s*$"
```

`_ =` on a deferred `Close`, `Kill` or `StopAll` is idiomatic and correct — the
existing tree has ~25 of them, all in cleanup paths. `_ =` on anything a caller
branches on is not.

### Function placeholder

```bash
git diff -U0 | grep -nE "^\+.*(TODO|FIXME|XXX|HACK|not implemented|panic\(\"unimplemented)"
git diff -U0 | grep -nE '^\+func .*\{\s*\}\s*$'
```

**The tree currently has zero of either**, outside generated protobuf stubs and
embedded `Unimplemented*` servers. That is the standard to hold; the count is
zero, not "few".

---

## §3 — The gate for each layer

Every gate assumes the repository root as the working directory.

### Main app — `core/`

```bash
gofmt -l core proto modules && go vet $PKGS && go build $PKGS && go test $PKGS
GOOS=windows go build $PKGS        # notepadpp is Windows-targeted; this must stay green
./smoke-test.sh                    # 26 assertions against a live Core
go build -o /tmp/defectcheck nexuscore/core/cmd/defectcheck && /tmp/defectcheck
```

Boot ordering is a property of `main.go`'s shape and no unit observes it; the
port answering is what `smoke-test.sh` covers (KB-14).

### Modules — `modules/<name>/`

Each has one harness that asserts the whole contract: health before start,
secret scope, clean failure, clean stop, no self-echo.

```bash
name=discord          # or notepadpp, obsidian, telegram, ai, ping
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go build -o "/tmp/${name}check" "nexuscore/core/cmd/${name}check"
"/tmp/${name}check" -core /tmp/nexuscore
```

Every harness takes `-core` and a **Core** binary: it spawns the module as
`nexuscore module <name>`, because that is what a running Core does. There is
no module binary to build — `nexuscore/modules/<name>` is a library.

Six modules, six harnesses. A module change that does not run its harness is
untested regardless of what `go test` says — the unit tests do not start a
process. Discord, Telegram and AI have a **live half that silently skips**
without credentials; §4.4 covers it.

### Run conditions — rules, scheduler, workflows

The three components that decide *when* something happens. They share a failure
mode: they publish onto module request topics, so a change to one can move
traffic the other two are counted against.

```bash
for c in rulescheck schedulercheck workflowcheck; do
  go build -o /tmp/$c nexuscore/core/cmd/$c && /tmp/$c
done
```

All three are off by default — `NEXUSCORE_RULES_ENABLED`,
`NEXUSCORE_SCHEDULER_ENABLED`, `NEXUSCORE_WORKFLOWS_ENABLED`. **Test with them
on.** A default-off component is a component whose regressions arrive at the
first user who turns it on. Note that workflow steps are not counted by the rule
engine's budget (KB-33) — if you change either, check the other.

### Queries and the store

```bash
go test nexuscore/core/...                       # memstore paths
go build -o /tmp/taskcheck nexuscore/core/cmd/taskcheck && /tmp/taskcheck
```

`memstore` and `pgstore` implement one interface and diverge in exactly the
places that matter: ordering, `?limit=` handling (KB-31), and whether a
migration has been applied. **A query verified only against `memstore` is
verified against the easier of the two.** Say which one you tested.

### PostgreSQL

Not reachable from a Claude session — no server, no client. Every change to
`core/internal/store/pgstore/` or `deploy/migrations/` goes through §4.1.
Migrations are numbered `0001`–`0007`; adding `0008` also means KB-32, because
`/docker-entrypoint-initdb.d` runs **only on an empty volume** and a second
`docker compose up` will not apply it.

### Web — `web/`

```bash
cd web && npm ci && npm run test && npm run build
```

14 tests, 43 modules. The tests cover `format.js` and SSE frame parsing — the
two pieces with logic. **Components are not covered**, so a change to
`ConfigPanel.jsx`, `EventStream.jsx` or `TokenGate.jsx` is unverified by the
suite and needs §4.5. `npm run mock` serves a Core stand-in for that.

### API — `core/internal/api/`

25 routes. `smoke-test.sh` is the gate:

```bash
./smoke-test.sh                    # 26 assertions: status codes, CORS preflight, secret-at-rest
```

Adding a route means adding an assertion in the same change — a status code, an
auth failure, and the shape of the error body. Three route groups are gated
behind flags (`/api/v1/rules`, `/api/v1/workflows`, and the admin group); the
smoke test enables what it needs, and a new route behind a new flag must do the
same or it is never exercised.

### Docker — `deploy/`

Not reachable from a Claude session. Goes through §4.2. The compose file and the
migration mount are the two things that break silently, and both broke before
(KB-32).

---

## §4 — When it cannot be tested here

**This is not permission to skip it.** It is a different, heavier procedure.
Five capabilities are unreachable from a Claude session, and each one gets:

1. **A runnable file**, committed, that a human executes unchanged.
2. **Prerequisites** — exact versions, variables, and how to obtain each.
3. **The exact command.**
4. **Expected output**, literally, so "did it pass" is not a judgement call.
5. **A line in [`MANUAL_TESTS.md`](MANUAL_TESTS.md)** so it is not discoverable
   only by reading a diff.
6. **A line in the KB entry's *Verified by* column reading `manual`**, naming
   the file. An entry claiming `defectcheck` when no case exists is worse than
   one honestly marked unverified.

The five, and where each is written up:

| Capability | Blocked by | Procedure |
| --- | --- | --- |
| PostgreSQL: `pgstore`, migrations, KB-16, KB-31 | no server or client | [`MANUAL_TESTS.md` §1](MANUAL_TESTS.md) — `scripts/manual/pg_test.sh` |
| Docker: compose, migration mount, KB-32 | no daemon | [`MANUAL_TESTS.md` §2](MANUAL_TESTS.md) — `scripts/manual/docker_test.sh` |
| Windows: job objects, process reaping, KB-7 | Linux host | [`MANUAL_TESTS.md` §3](MANUAL_TESTS.md) — `scripts/manual/windows_test.ps1` |
| Live Discord / Telegram / AI | no credentials | [`MANUAL_TESTS.md` §4](MANUAL_TESTS.md) — env vars, existing harnesses |
| Dashboard in a browser | no browser | [`MANUAL_TESTS.md` §5](MANUAL_TESTS.md) — `npm run mock` + a checklist |
| Two-node replication | needs two PG databases | [`MANUAL_TESTS.md` §6](MANUAL_TESTS.md) — `synccheck` live half |
| Restart/crash recovery | needs a real restart | [`MANUAL_TESTS.md` §7](MANUAL_TESTS.md) — `scripts/manual/restart_test.sh` |

**Never fabricate the result.** Do not write "verified" for something that was
reasoned about. Do not invent a credential. Do not mark a KB entry fixed on the
strength of an argument. The honest output of a blocked session is: *the fix,
the manual test file, the instructions, and an explicit statement that it is
unverified pending §4.N.*

---

## §5 — Definition of done

Every line, or it is not done. No partial credit.

```
[ ] Reproduced before the fix, with a transcript                    (§1.1)
[ ] Has a KB number, and it is not one already in FIXED_BUGS.md     (§1.2)
[ ] A check existed, failed first, and failed for the right reason  (§1.4)
[ ] Diff has no new TODO/FIXME, no empty body, no discarded error
    outside a cleanup path                                          (§2)
[ ] Check passes; git stash makes it fail again                     (§1.6)
[ ] Layer gate passes                                               (§3)
[ ] "Where the fix fails" and "Refuse" are both written             (§1.7)
[ ] Entry moved to FIXED_BUGS.md if fully fixed; index row kept     (§1.8)
[ ] ./autotest.sh green from the repository root — all 22 steps     (§1.9)
[ ] Anything unreachable here has a file + instructions in
    MANUAL_TESTS.md, and the KB entry says `manual`, not `defectcheck`  (§4)
[ ] No claim of verification for anything not actually executed
```

That last line is the one the other ten exist to protect.

---

## §6 — Where to start today

The suite is green and the register is honest, so the work is the twenty live
entries in [`KNOWN_BUGS.md`](KNOWN_BUGS.md). In dependency order rather than
severity order — several of these unblock each other:

1. **KB-20** (duplication across six modules and seven harnesses) first, not
   because it is severe but because **KB-10 is blocked on it** — the resubscribe
   fix belongs in the shared helper KB-20 would create, and writing it six times
   is how it gets written five times.
2. **KB-15** (nothing restarts a module that died) — the largest gap between
   what the dashboard shows and what is true.
3. **KB-28 → KB-33** in that order. A spend cap denominated in money is
   impossible while AI token usage is discarded, so KB-28 is a prerequisite, not
   an alternative.
4. **KB-16** (`pgstore` does not run its own migrations) — needs §4.1, so write
   the manual test before the fix, not after.
5. **KB-34** (a step against a module that publishes nothing always "succeeds")
   is a decision, not an oversight. Do not "fix" it by making `result_topic`
   required — that removes four of five modules from every workflow, and the
   entry's *Refuse* section says why.

And one finding from this sweep that is not yet in the register: **`defectcheck`
reports a missing file as a regression** (§0.2). It is the same class as KB-29,
in the tool that adjudicates every other entry. Worth a KB number of its own.
