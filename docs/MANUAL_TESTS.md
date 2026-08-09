# MANUAL_TESTS — everything that must be done by hand

## Run this first, every time

Two failure modes account for most of the confusing results in this file, and
both are cleared by one paste. **A leftover Core from an interrupted run** still
answers on its port, so the next run tests it instead of your tree; and **an
exported `NEXUSCORE_*` variable** is inherited by every Core these scripts start
— one stray `?sslmode=...` in `NEXUSCORE_DATABASE_URL` stopped Core booting and
turned `smoke-test.sh` into 24 failures that all read `got 000` and never
mentioned the database.

**bash** (Git Bash on Windows, or Linux):

```bash
pkill -f 'nexuscore|notepadpp|obsidian|discord|telegram|ping' 2>/dev/null
for v in $(env | sed -n 's/^\(NEXUSCORE_[A-Za-z0-9_]*\)=.*/\1/p'); do unset "$v"; done
rm -f .git/index.lock                       # only if a git command was interrupted
env | grep -c '^NEXUSCORE_'                 # want: 0
```

**PowerShell:**

```powershell
Stop-Process -Name nexuscore,notepadpp,obsidian,discord,telegram,ping -ErrorAction SilentlyContinue
Get-ChildItem env:NEXUSCORE_* | ForEach-Object { Remove-Item "env:$($_.Name)" }
Remove-Item .git\index.lock -ErrorAction SilentlyContinue
(Get-ChildItem env:NEXUSCORE_* -ErrorAction SilentlyContinue).Count   # want: 0
```

**Then set only what the section you are about to run asks for.** §4 wants the
credentials; §1, §7, §8 and §9 want `NEXUSCORE_DATABASE_URL`; `./autotest.sh`
and the two harnesses want **none of it** — `smoke-test.sh` and
`scenario-test.sh` now clear the namespace themselves, but `go test` in step 4
does not, and a broken `NEXUSCORE_DATABASE_URL` fails seven `pgstore` tests
there with a message about `sslmode` rather than about your shell.


`./autotest.sh` is 20 steps and passes all 20. That is worth less than it looks
like, and this file is the exact size of the difference.

Nine of `defectcheck`'s register entries are declared unreachable and skipped.
Three module harnesses skip their live half without credentials. The sync
harness skips replication entirely. **None of that is a gap in the suite** — it
is a gap in what any automated run on one Linux box with no database, no
container runtime and no API keys can possibly observe.

Every section below closes one of those gaps. Each states which terminal it runs
in, where that terminal sits, what it leaves running, what must be killed
afterwards, and — for every failure it can produce — **the known cause**, not
just the fact that something failed.

> **Section numbers are fixed.** `KNOWN_BUGS.md`, `ORDER_OF_WORK.md`,
> `SCENARIO_AUDIT.md`, `scripts/manual/credentials.sh` and
> `core/internal/api/admin_lifecycle_test.go` all cite them by number. §1 is
> PostgreSQL for ever. Add sections at the end; never renumber.

---

## 0 — Read this first

### 0.0 The nine, at a glance

| § | Covers | File | Needs |
| --- | --- | --- | --- |
| [1](#1--postgresql) | `pgstore`, migrations, JSONB, ordering, KB-16 | `scripts/manual/pg_test.sh` | PostgreSQL 15+ |
| [2](#2--docker-compose) | compose, the init-script mount, KB-32 | `scripts/manual/docker_test.sh` | Docker + compose |
| [3](#3--windows-process-reaping) | job objects, orphaned modules, KB-7 | `scripts/manual/windows_test.ps1` | a Windows host |
| [4](#4--live-discord-telegram-and-ai) | the real APIs behind three modules | existing harnesses + env vars | credentials |
| [5](#5--the-dashboard-in-a-browser) | React components, SSE reconnect, token gate | `npm run mock` + checklist | a browser |
| [6](#6--two-node-replication) | logical replication between two Cores | `synccheck` live half | two PG databases |
| [7](#7--restart-and-crash-recovery) | reload at boot, abandoned workflow runs | `scripts/manual/restart_test.sh` | PostgreSQL 15+ |
| [8](#8--driving-the-stored-components-by-hand) | rules, schedules, tasks, workflows against a running Core | walkthroughs, no script | PostgreSQL 15+ |
| [9](#9--the-scenario-for-real-b6) | everything at once: real folders, real bots, real database | `scripts/manual/b6_preflight.sh`, then B6 | all of the above |

**Recording a result.** When one of these verifies a `KNOWN_BUGS.md` entry, its
*Verified by* column reads `manual: <file>`, never `defectcheck`. An entry that
claims a check which does not exist is worse than one honestly marked
unverified — see [FIXING.md §4](FIXING.md).

### 0.1 The terminal roster

Most of the lost hours in this file come from one mistake: the right command in
the wrong window. Environment variables do not cross windows, and two of these
sections need a long-running process in one window while you test from another.

**Use bash wherever there is a choice.** Every script in this repository is
bash, it is the same shell on Windows and Linux, and a procedure written in it
is one procedure rather than two that drift. Git Bash ships with Git for
Windows; nothing else is needed. PowerShell appears below **only** where there
is no bash equivalent, and each of those is marked and justified:

| Only PowerShell can | Why |
| --- | --- |
| §3 `windows_test.ps1` | It is a test *of* Windows process semantics. There is nothing to port |
| Finding what owns a port (`Get-NetTCPConnection`) | `netstat -ano` works in bash but does not name the owning process; the PowerShell one-liner does, and naming it is the whole point |
| Stopping a Windows process by name | `Stop-Process -Name` has no portable equivalent that matches on name |
| `Read-Host` for typing a token | Only needed if you are not using `credentials.sh`, which you should be |

Open these as you need them, and **keep them distinct for the whole run**:

| Name | Shell | Sits in | Holds | Lives for |
| --- | --- | --- | --- | --- |
| **BASH-A** | bash (Git Bash on Windows) | `/c/Projects/Claude/WinCore` | the scripts: `pg_test.sh`, `docker_test.sh`, `restart_test.sh`, `b6_preflight.sh`, and your credentials via `credentials.sh` | the whole run |
| **BASH-B** | bash | `/c/Projects/Claude/WinCore` | `psql` and `curl` while a Core runs elsewhere | §8 and §9 |
| **BASH-C** | bash | `/c/Projects/Claude/WinCore` | a Core you start by hand | §8, §9, §5 Part B |
| **PS-A** | PowerShell | `C:\Projects\Claude\WinCore` | §3 only, and the port/process one-liners above | as needed |
| **PS-B** | PowerShell | `C:\Projects\Claude\WinCore\web` | the mock **or** Vite — npm on Windows needs `npm.cmd`, which is a PowerShell concern | §5 only |
| **PS-C** | PowerShell | `C:\Projects\Claude\WinCore\web` | the other of the two | §5 only |

On Linux or macOS, drop PS-B and PS-C: `npm run mock` and `npm run dev` in two
bash windows do the same thing, and §3 does not apply at all.

**Windows path note.** Git Bash sees `C:\Projects\Claude\WinCore` as
`/c/Projects/Claude/WinCore`. Both spellings reach the same directory; use the
one that matches the shell you are in, or `cd` will fail with
`No such file or directory` on a path that plainly exists.

### 0.2 The rules that prevent most failures

**1. Variables do not cross windows.** `$env:X` set in PS-A is invisible to a
Git Bash window you opened from the Start menu, and `credentials.sh` exports
into the bash window that sourced it and nowhere else. If a live check reports
`SKIP`, or an API call returns **401**, this is the first thing to suspect,
before the credential itself — an empty token produces `Authorization: Bot `
and a 401 that is indistinguishable from a revoked one. Check with
`echo "${NEXUSCORE_DISCORD_BOT_TOKEN:+set}${NEXUSCORE_DISCORD_BOT_TOKEN:-EMPTY}"`,
which never prints the token. To carry
PowerShell's environment into bash, launch bash *from that PowerShell window*:

```powershell
# PS-A
& 'C:\Program Files\Git\bin\bash.exe'
```

**2. One listener per port.** These sections use `:8080` (mock, and a
hand-started Core), `:5173` (Vite), `:8099` (`smoke-test.sh`), `:8231`
(`pg_test.sh`), `:8241`/`:8242` (`windows_test.ps1`), `:8251`
(`restart_test.sh`), `:5432` (Docker PostgreSQL), `:5443`/`:5444` (§6's `pg-a`
and `pg-b`). A section that will not start is usually a process the previous
section left behind — see §0.4.

**3. A stray `NEXUSCORE_*` breaks the offline suite.** `./autotest.sh` step 4
runs the `pgstore` tests, which use `NEXUSCORE_DATABASE_URL` if it is set — so a
URL left over from §8 or §9 that is unreachable *or malformed* turns seven
passing tests red with `pq: wrong value for "sslmode"`. `smoke-test.sh` and
`scenario-test.sh` now clear the whole namespace before starting any Core, so
steps 18 and 20 are immune; **step 4 is not**, because those tests are supposed
to use a real database when you have one. Before running the offline suite:

```bash
env | grep ^NEXUSCORE_          # expect nothing
```

**4. A `SKIP` is not a `PASS`.** Several harnesses report `SKIP` and exit 0 when
a credential is absent. Exit status alone will tell you the run succeeded. Read
the lines.

**5. `psql` options come before the connection string, always.** On Windows
`psql` stops reading options at the first non-option argument, so

```bash
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0004_schedules.sql   # WRONG
```

does not run the file. `-f` is taken as the *username*, the filename becomes an
extra argument, and psql prints one warning and then **opens an interactive
session** — which reads the rest of your pasted block as SQL. That is what
`psql: warning: extra command-line argument "…" ignored` followed by a
`nexuscore=#` prompt means, and it is a silent no-op: nothing was applied, and
the next step fails somewhere else entirely. Write it with the option first:

```bash
psql -d "$NEXUSCORE_DATABASE_URL" -v ON_ERROR_STOP=1 -f deploy/migrations/0004_schedules.sql
```

The same applies to `-c` and `-tAc`. `pg_test.sh` and `docker_test.sh` always
did this, which is why §1 and §2 passed on the machine where §6, §8.2 and §8.3
all failed for what looked like three unrelated reasons —
[KB-55](KNOWN_BUGS.md#kb-55). Every block in this file now uses the right form;
the rule is here for the next one anybody writes.

### 0.3 Run order, and why

```
  §2  Docker            ─┐  gives you the database
  §1  PostgreSQL        ─┘  everything stored depends on it
  §7  Restart recovery      needs §1
  §6  Two-node             needs §1 twice
  §8  By hand              needs §1
  ────────────────────────  the rest are independent
  §3  Windows reaping       no database, no network
  §4  Live APIs             credentials, no database
  §5  Dashboard             no database, no Core (until Part B)
  ────────────────────────
  §9  The scenario for real  needs §1, §4 and a Windows host: last
```

Short version: **2 → 1 → 7 → 6 → 8, then 3, 4, 5 in any order, then 9.**

**§8 leaves a Core on :8080 and §5's mock wants the same port.** Stop the Core
before starting §5, or §5's mock dies on `EADDRINUSE` and the dashboard then
reports "The Core rejected that token" — which is true, and about the wrong
Core. §5.3 is the whole story; §0.5 is the table of what to kill.

§2 is destructive and drops the database volume, so it goes first — running it
after §1 would destroy the data §1 just proved. If you already have PostgreSQL
and do not care about §2, start at §1.

### 0.4 Teardown between sections

These run one after another in one sitting, and each leaves something behind.
**Do this between sections**, in PS-A:

```powershell
# What is still listening, and who owns it
Get-NetTCPConnection -LocalPort 8080,8099,8231,8241,8242,8251,5173,5432 -State Listen -ErrorAction SilentlyContinue |
  Select-Object LocalPort, OwningProcess,
    @{n='Process'; e={ (Get-Process -Id $_.OwningProcess -ErrorAction SilentlyContinue).ProcessName }}

# Any Core or module still running
Get-Process nexuscore,notepadpp,obsidian,discord,telegram,ping,ai -ErrorAction SilentlyContinue |
  Select-Object Id, ProcessName, StartTime
```

Anything listed that you did not deliberately leave running must be stopped:

```powershell
Stop-Process -Name nexuscore,notepadpp,obsidian,discord,telegram,ping,ai -ErrorAction SilentlyContinue
```

**Kill Core, not the modules.** Core owns its modules through a job object on
Windows (KB-7) and a process group on Unix, so stopping Core stops them. Killing
a module first leaves Core supervising a corpse. The list above names the modules
too because that is the state to *check for* — if Core is gone and a module is
still there, KB-7 has regressed and §3 is the section that says so.

**Docker.** `docker ps` should be empty of `nexuscore-*`, `pg-a` and `pg-b`
between sections unless the next one needs them. §6's two containers are the
ones most often left running; they hold 5443/5444 and about 400 MB.

```bash
# BASH-A
docker rm -f pg-a pg-b 2>/dev/null
unset NEXUSCORE_SYNC_TEST_DB_A NEXUSCORE_SYNC_TEST_DB_B   # or step 15 fails, not skips
docker ps
```

**Stray environment.** §1 and §7 start a Core and it inherits every
`NEXUSCORE_*` you have exported. A `NEXUSCORE_ADMIN_TOKEN` left over from §4
silently changes the mock's token in §5 and makes the documented `dev-token`
fail at the gate, which reads as a broken token gate. Clear what you are not
using:

```powershell
Get-ChildItem env:NEXUSCORE_* | Select-Object Name, Value          # look
Remove-Item env:NEXUSCORE_ADMIN_TOKEN -ErrorAction SilentlyContinue
```

### 0.5 What each section leaves running

| § | Leaves behind | Kill it before |
| --- | --- | --- |
| 1 | nothing; the script stops its own Core | — |
| 2 | **nothing** — it ends with `docker compose down -v`, so the stack is gone and the volume with it | — (§1 brings it back up) |
| 3 | nothing if it passed; **modules if check 4 failed** | anything |
| 4 | nothing | — |
| 5 | mock on 8080, Vite on 5173, both in their own windows | §9, which wants 8080 |
| 6 | `pg-a` and `pg-b` on 5443/5444 | anything needing those ports |
| 7 | nothing; the script stops its own Core | — |
| 8 | **a Core you started by hand, on 8080** | §5, §9 |
| 9 | **Core + four modules, deliberately** | end of session |

---

### 0.6 Reading a failed `./autotest.sh`

The suite is 20 steps. Three of its failure modes have nothing to do with the
code and every one of them was misread at least once:

| Step fails | Reads like | Actually |
| --- | --- | --- |
| **4 `go test`** — seven `pgstore` tests fail with `wrong value for "sslmode"` | the store is broken | `NEXUSCORE_DATABASE_URL` is exported in your shell and is unusable. `go test` has no way to isolate itself from it; the `pgstore` tests take the URL from the environment on purpose. Clear it (§0's block) or fix it. Unset entirely, those tests **skip** |
| **18 `smoke-test.sh`** — every check `got 000, want 200`, including auth-exempt `/healthz` | the HTTP surface is broken | `000` is curl reporting it never connected. Core exited before binding the port, almost always because it inherited a bad `NEXUSCORE_DATABASE_URL`. **Fixed at the root:** `smoke-test.sh` and `scenario-test.sh` now clear the whole `NEXUSCORE_*` namespace before configuring their own Core, which is what makes their "no database, memstore" headers true |
| **20 `scenario-test.sh`** — `these ports are already in use` | the harness is broken | It is refusing on purpose. A Core from an interrupted run still answers on 8340-8346; running anyway would test that Core, not your tree. §0's block clears it |

**Three oracles this suite got wrong, and what replaced them.** All three are
the same mistake — asking a question whose answer is platform-dependent, instead
of the question the check is actually about:

| Asked | Broke because | Asks now |
| --- | --- | --- |
| "did `curl` exit 7 (could not connect)?" to decide a port was free | Not 7 everywhere: a firewall that drops gives 28, an `http_proxy` makes curl reach the *proxy* and exit 0. Both report **every** port busy at once — seen as all seven "in use" with `Get-NetTCPConnection` showing nothing listening | "does `/healthz` answer **200**?" — the hazard is a leftover *Core*, and only a Core answers that |
| `kill $!` to stop a Core | `$!` is bash's job number; under Git Bash it is not the Win32 pid Go reports (KB-48). `kill` succeeds and Core lives on | kill, then **poll the port**, then escalate to the pid in the instance lock — Core's own `os.Getpid()`, right on every platform |
| `grep '"content":"bar"'` on a serialized payload | Whitespace and key order are the serializer's business, not the assertion's | match with whitespace stripped, and print what was actually seen |

If you add a check here, ask what it is *for* and assert that. A check that
fails on a healthy tree costs more than the check was worth.

**`got 000` is never an assertion failing.** It is curl saying there was nothing
to talk to, so read it as "Core did not start" and look at the Core's log, not
at the check that printed it.

---

## 1 — PostgreSQL

**Terminal:** BASH-A, at the repository root. **Leaves nothing running.**

**Why the suite cannot.** No server and no `psql` client on the machine that
runs it. Everything store-related is verified against `memstore`, and the two
implementations diverge in exactly the places that matter: row ordering,
`?limit=` handling (KB-31), JSONB round-tripping, and whether a migration has
been applied at all (KB-16).

**Required**

- PostgreSQL 15 or newer. `docker-compose.dev.yml` starts 16.
- `psql` on `PATH`.
- Go 1.22.x.
- `NEXUSCORE_DATABASE_URL` pointing at a database you can write to. The script
  inserts and deletes its own rows; it drops nothing.
- Nothing else in the environment. Check 7 boots Core, and Core refuses to start
  without `NEXUSCORE_WEBHOOK_SECRET` and `NEXUSCORE_ADMIN_TOKEN`; the script
  supplies both itself, so an otherwise-empty shell is enough. If you export
  `NEXUSCORE_*` variables of your own, Core inherits them — clear them first
  rather than debugging the result.

**Steps**

```bash
# BASH-A, at /c/Projects/Claude/WinCore
cd deploy && docker compose -f docker-compose.dev.yml up -d && cd ..
export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
psql -d "$NEXUSCORE_DATABASE_URL" -c 'SELECT 1'   # prove it before blaming the script
./scripts/manual/pg_test.sh
```

**Expect** — twelve `PASS` lines and `== pg_test: 12 passed, 0 failed ==`.
Exit status is the failure count.

**Reading a failure**

| Failure | Known cause | Fix |
| --- | --- | --- |
| `table X is MISSING` | KB-32 — a migration was added after the volume was created, and the image only runs init scripts on an empty data directory | `for f in deploy/migrations/*.sql; do psql -d "$NEXUSCORE_DATABASE_URL" -v ON_ERROR_STOP=1 -f "$f"; done` — every file is idempotent |
| `wal_level=replica` | The server default. `NEXUSCORE_SYNC_ENABLED` will be refused at boot and §6 cannot run | Needs a **PostgreSQL** restart, not a Core restart |
| `re-applying NNNN.sql` failed | A migration is not idempotent | Bigger than the test: the documented KB-32 recovery is then unsafe. Fix the migration |
| `connection refused` | Container not up, or a native PostgreSQL holds 5432 instead | `docker ps`; see §2's port note |
| `password authentication failed` | A native PostgreSQL on 5432 answered instead of the container | Stop the Windows service for the duration, or move the container's published port |
| Check 7 fails to boot Core | A `NEXUSCORE_*` variable of yours was inherited | `env | grep NEXUSCORE` and clear everything but the URL |

**Not covered:** concurrency. Every check is single-connection. Two Cores
against one database is §6.

---

## 2 — Docker compose

**Terminal:** BASH-A. **Destructive.** **Leaves nothing running** — see below;
the stack is down and the volume dropped when it finishes.

**Why the suite cannot.** No Docker daemon.

**Why it is worth a script anyway.** KB-32 was fixed *in documentation and the
compose file*, not in code — and a fix that lives in a comment rots silently.
This is the only way that fix stays honest.

**Required**

- `docker compose version` must work.
- ~400 MB for `postgres:16` on first pull, `psql` on `PATH`.
- **Port 5432 must belong to the container and nothing else.** Every check
  queries `127.0.0.1:5432` from the host; a native PostgreSQL bound there answers
  in the container's place, and the failures then read as compose defects (*"the
  compose `command:` line was lost"*) rather than as a port collision. This is
  the normal layout on Windows, where §1 is usually satisfied by an installed
  service — stop it for the duration:

  ```powershell
  # PS-A, elevated
  Get-Service postgresql* | Stop-Service
  ```

  Check 2 asserts the cluster identity seen over the published port matches the
  one seen inside the container, so a collision now fails by name instead of by
  accusation.

**Destructive.** Step 3 runs `docker compose down -v`, dropping the
`nexuscore-postgres-data` volume. Set `ALLOW_DESTROY=1` to confirm. **Run this
before §1**, or it destroys the database §1 just proved.

**Steps**

```bash
# BASH-A
ALLOW_DESTROY=1 ./scripts/manual/docker_test.sh
```

**Expect** — eight `PASS` lines and `== docker_test: 8 passed, 0 failed ==`.

**Reading a failure**

| Failure | Known cause |
| --- | --- |
| Refuses with exit 2 | `ALLOW_DESTROY=1` not set. A refusal is not a failure |
| Check 2: cluster identity differs | Something other than the container holds 5432 — almost always a native PostgreSQL service |
| **Check 5 passes when it should fail** | Check 5 *expects the new migration to be missing* — that is KB-32 reproducing on purpose. If the table appears without the recovery, the postgres image changed behaviour and **KB-32 needs re-reading before anyone trusts it** |
| Check 6 fails | The documented KB-32 recovery no longer recovers. That is the defect, not the test |
| `no configuration file provided` | Wrong directory. The compose file is in `deploy/` and the script `cd`s there itself — you are not at the repository root |

**Leaves nothing running.** The last thing the script does is
`docker compose down -v` — the stack is stopped and `nexuscore-postgres-data` is
dropped, because dropping it is what check 5 needed in the first place. **§1
starts it again**, which is why §1's first step is `docker compose up -d` and not
an assumption that something is already listening.

Tear down after §1, §7 and §8 with
`cd deploy && docker compose -f docker-compose.dev.yml down` (no `-v` — that
keeps the data).

---

## 3 — Windows process reaping

**Terminal:** PS-A, at the repository root. **Nothing else may be running.**

**Why the suite cannot.** It runs on Linux, where `reap_unix.go`'s process-group
path is exercised by all six module harnesses on every run. `reap_windows.go` —
a job object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` — has never been verified
by anything until this section was first run. KB-7 is **FIXED** on the strength
of that run and nothing else — re-run this after any change to
`reap_windows.go`, because no automated check can.

Windows is the case that makes reaping necessary rather than tidy: there is no
`SIGTERM`, so Core only unwinds on a console Ctrl+C. Closing the window, ending
the task, and `taskkill /F` are each the `kill -9` case, and each one used to
leave every module running and holding its port.

**Required**

- Windows 10 / Server 2019 or newer. **Not WSL** — WSL is Linux and runs the
  path that is already covered.
- Go 1.22.x for `windows/amd64`; `go env GOOS` must print `windows`.
- A native checkout, not a `\\wsl$` share. Ports 8241 and 8242 free.
- PowerShell 5.1 or 7.x, ordinary user, no elevation.

**Steps**

```powershell
# PS-A, at C:\Projects\Claude\WinCore
go env GOOS                                    # must print: windows
Get-Process nexuscore,ping -ErrorAction SilentlyContinue   # must print nothing
powershell -ExecutionPolicy Bypass -File .\scripts\manual\windows_test.ps1
```

**Expect**

```
PASS  build: nexuscore and ping built for windows/amd64
PASS  start: ping module is running as a child process
PASS  graceful: Stop left no ping process behind
PASS  ungraceful: taskkill /F on Core killed the module too (job object held)
PASS  port: the module port was released
== windows_test: 5 passed, 0 failed ==
```

**Reading a failure**

| Failure | Known cause |
| --- | --- |
| `go env GOOS` says `linux` | You are in WSL or have `GOOS` exported. This section is meaningless there |
| build fails | Cross-compiling: this needs a real `windows/amd64` toolchain, not `GOOS=windows` from Linux |
| **Check 4 fails** | **The whole point of the section.** The job object was not created or not assigned. `attachToJob` runs after `cmd.Start` and treats its own failure as non-fatal *by design* — so a broken job object produces a Core that looks completely healthy. Look for the warning it logs at start, then read `core/internal/module/grpcmodule/reap_windows.go` |
| Check 5 fails but 4 passed | The process died and the port lingered: Windows `TIME_WAIT`, not a leak. Re-run; if it repeats, the module is not closing its listener |
| Ports 8241/8242 busy at start | A previous failed run left modules behind — which is itself the KB-7 symptom. `Stop-Process -Name ping` and note it |

**If check 4 fails, clean up by hand** — the failing case is precisely the one
that leaves orphans:

```powershell
Stop-Process -Name ping,nexuscore -ErrorAction SilentlyContinue
```

**It has passed** — Windows 11, native PowerShell 5.1, 2026-08-02 — which is why
KB-7 reads FIXED with *Verified by* `manual: scripts/manual/windows_test.ps1`.
That entry is only as current as the last run of this file.

**Not covered:** closing the console window and ending the task from Task
Manager. Both route through the same job object, so the mechanism is covered
even though those two doors are not. Five minutes by hand closes it.

---

## 4 — Live Discord, Telegram and AI

**Terminal:** BASH-A throughout — `credentials.sh` exports the tokens there and
the harnesses run in the same shell, which is what keeps them visible.
**Leaves nothing running.** Sends real messages.

**Why the suite cannot.** No credentials, and credentials must never be
fabricated. The harnesses already handle this correctly: they run their offline
half and print `SKIP` for the live one, saying which variable would enable it.

That means **steps 6, 7 and 8 of `autotest.sh` report PASS while never
contacting the service.** What is verified offline is real and worth having —
health before start, secret scope, that a bad token fails cleanly without
leaking, clean stop. What is not verified is every line that talks to the actual
API.

**Required and how to get it**

Each variable is independent and separately gated. A bot token alone opens the
live connection; the chat or channel id is what additionally sends one real
message.

| Module | Variable | Where |
| --- | --- | --- |
| Discord | `NEXUSCORE_DISCORD_BOT_TOKEN` | Developer Portal → New Application → Bot → Reset Token. Invite it to a **throwaway** server with Send Messages. Also enable the Message Content intent — see below, the module cannot connect without it. |
| Discord | `NEXUSCORE_DISCORD_TEST_CHANNEL_ID` | Settings → Advanced → Developer Mode on, then right-click the channel → Copy Channel ID. All digits. |
| Telegram | `NEXUSCORE_TELEGRAM_BOT_TOKEN` | `@BotFather` → `/newbot`. Shaped `<digits>:<letters>` — the colon is why it must be quoted (below). |
| Telegram | `NEXUSCORE_TELEGRAM_TEST_CHAT_ID` | See *Getting a Telegram chat id*. Negative for groups. |
| AI | `NEXUSCORE_AI_TEST_BASE_URL` | Any OpenAI-compatible endpoint, **including the `/v1`** — `http://localhost:11434/v1` for Ollama. The module appends `/chat/completions` itself. |
| AI | `NEXUSCORE_AI_TEST_MODEL` | A model the endpoint actually serves. Setting the base URL without this is a hard failure, not a skip. |
| AI | `NEXUSCORE_AI_TEST_API_KEY` | Required **even when the endpoint ignores it** — `aicheck` skips the live half on an empty key. Any non-empty placeholder works for a local server. |

### 4.1 Setting the variables

**On bash, type them once.** `scripts/manual/credentials.sh` is the one place
these live: it reads a file `.gitignore` covers, refuses one other users on the
machine can read, exports the set and reports what is missing.

```bash
# BASH-A
./scripts/manual/credentials.sh --check      # writes a template on first run, exports nothing
# fill in deploy/credentials.env, then:
. scripts/manual/credentials.sh              # source it: exports, then reports
```

`--check` writes `deploy/credentials.env` from a template the first time you run
it, then only reports. The file is gitignored and the script refuses to read one
other users on the machine can read.

Retyping a bot token into a terminal several times a week is how one ends up
pasted into the wrong window or left in a shared shell history.

> **These environment variables are for the harnesses, and only for them. That
> is not a contradiction of §9, and you are not doing it twice by mistake.**
>
> `discordcheck`, `telegramcheck` and `aicheck` are standalone programs. They
> stand up their own miniature Core, so they read the credential from the
> environment — `NEXUSCORE_DISCORD_BOT_TOKEN` and friends, which is what
> `credentials.sh` exports.
>
> A **module running under a real Core** never reads the environment. It asks
> Core for `discord.bot_token`, and Core reads it from the encrypted secrets
> store. That is the scope check `bogus-token:` exercises. So for §9/B6 the same
> token has to be put there once, against a running Core:
>
> ```bash
> curl -s -X PUT -H "Authorization: Bearer $ADMIN_TOKEN" \
>      -H 'Content-Type: application/json' \
>      -d "{\"value\":\"$NEXUSCORE_DISCORD_BOT_TOKEN\"}" \
>      http://localhost:8080/api/v1/secrets/discord.bot_token
> ```
>
> Same value, two homes, because they are read by two different kinds of
> process. [SETUP.md](SETUP.md) §4 is the full story; §9.2 is where you will
> need it.

**PowerShell has no equivalent yet.** Quote every value. A Telegram token
contains `:`, which the parser reads as a scope separator when unquoted, and
quote characters pasted from a rendered document are typographic (`'`), not
quotes — both produce `Unexpected token ' in expression or statement`.
`Read-Host` sidesteps the parser entirely:

```powershell
# PS-A
$env:NEXUSCORE_DISCORD_BOT_TOKEN       = Read-Host 'discord bot token'
$env:NEXUSCORE_DISCORD_TEST_CHANNEL_ID = Read-Host 'discord channel id'
$env:NEXUSCORE_TELEGRAM_BOT_TOKEN      = Read-Host 'telegram bot token'
$env:NEXUSCORE_TELEGRAM_TEST_CHAT_ID   = Read-Host 'telegram chat id'
$env:NEXUSCORE_AI_TEST_BASE_URL        = 'http://localhost:11434/v1'
$env:NEXUSCORE_AI_TEST_MODEL           = 'llama3.2:latest'
$env:NEXUSCORE_AI_TEST_API_KEY         = 'not-used-by-ollama'
```

They last for the session only. Confirm they exist before blaming a harness:

```powershell
Get-ChildItem env:NEXUSCORE_*
```

### 4.2 Run

`./autotest.sh` is bash, so if you sourced `credentials.sh` in BASH-A the whole
suite sees the tokens and steps 6-8 run live:

```bash
# BASH-A, the same window that sourced credentials.sh
./autotest.sh
```

One harness at a time is faster while you are diagnosing, because the process
that holds the variables is the one that spawns the check. `$EXE` is `.exe` on
Windows and empty elsewhere — Go's spawner needs the real extension there — so
this is one block for both platforms:

```bash
# BASH-A
EXE="$(go env GOEXE)"; BIN="$(mktemp -d)"

go build -o "$BIN/discord$EXE"       nexuscore/modules/discord
go build -o "$BIN/discordcheck$EXE"  nexuscore/core/cmd/discordcheck
"$BIN/discordcheck$EXE"  -discord  "$BIN/discord$EXE"

go build -o "$BIN/telegram$EXE"      nexuscore/modules/telegram
go build -o "$BIN/telegramcheck$EXE" nexuscore/core/cmd/telegramcheck
"$BIN/telegramcheck$EXE" -telegram "$BIN/telegram$EXE"

go build -o "$BIN/ai$EXE"            nexuscore/modules/ai
go build -o "$BIN/aicheck$EXE"       nexuscore/core/cmd/aicheck
"$BIN/aicheck$EXE"       -ai       "$BIN/ai$EXE"
```

**If you set the tokens with `$env:` in PowerShell instead**, they reach bash
only if bash is launched *from that same window* — a separately opened Git Bash
has its own environment and every live half will skip:

```powershell
# PS-A, the same window that holds the tokens
& 'C:\Program Files\Git\bin\bash.exe' ./autotest.sh
```

**Expect** — the two `SKIP` lines replaced. For `telegramcheck`:

```
no-start:    HealthCheck unhealthy before Start, Stop is a clean no-op
no-token:    Start failed cleanly, module status=...
bogus-token: read telegram.bot_token from Core, then failed at Telegram without leaking it
live:        polling, HealthCheck healthy
live send:   published module.telegram.send_request for chat 987654321; check the chat for the message
PASS: telegram module honours the contract ...
```

`discordcheck` prints `live: Gateway open, HealthCheck healthy`, `aicheck`
prints `live: <base url> answered with model <model>: "..."`.

**And check the chat.** `live send:` reports that the event was *published*, not
that Telegram delivered anything. The message arriving is the part of this test
that no exit code covers.

**Reading a failure**

| Symptom | Known cause |
| --- | --- |
| `live:` still says `SKIP` | The variable never reached the harness. Almost always a bash window opened separately from the PowerShell that holds the tokens. **A remaining SKIP is not a pass** |
| `live send:` skips but `live:` ran | The token is fine and the *id* is missing. They gate independently |
| Discord `Start` fails, token verifies | The Message Content intent — see 4.3. Close code `4014` |
| Telegram 409 on `getUpdates` | A webhook is set. `deleteWebhook`, see 4.4 |
| Telegram `403: bot can't initiate conversation` | You never messaged the bot. It cannot write first |
| AI live half fails rather than skips | The base URL is set and the model is not served. That is deliberate — a wrong model is an error, not a skip |
| AI first call times out | Cold model load after a reboot takes up to a minute; the harness allows three |

### 4.3 Getting Discord to accept the connection

The module identifies with `GUILD_MESSAGES | DIRECT_MESSAGES | MESSAGE_CONTENT`
(`modules/discord/module.go`). **`MESSAGE_CONTENT` is a privileged intent.**
Discord's Gateway documentation is explicit about what happens if you pass one
that is not enabled: the connection is closed with close code `4014`. A bot that
looks perfectly healthy in the portal therefore fails at `Start`, and `4013` is
the neighbouring case for an intent value that is invalid outright.

Enable it at Developer Portal → your app → **Bot** → *Privileged Gateway
Intents* → **Message Content Intent**. Apps under 10,000 users need only the
toggle; past that threshold Discord requires a review before the toggle works.

Without the intent the module would still connect but receive empty `content` on
every message it did not send, which is a silently useless inbound half — which
is why it asks for the intent rather than degrading.

**If you only need to send,** set `NEXUSCORE_DISCORD_INBOUND=false` and the
module identifies with no intents, needs no portal toggle, and publishes
nothing inbound. `discordcheck`'s live half still passes: it opens the Gateway
and sends a message, neither of which reads content. Use this if the toggle is
unavailable. **This is not enough for §9** — the scenario needs inbound content.

**Diagnosing a `Start` failure. Do it in BASH-A, the window that sourced
`credentials.sh`.** Check the token against the REST API first, which needs no
intents and no gateway:

```bash
# BASH-A
curl -s -H "Authorization: Bot $NEXUSCORE_DISCORD_BOT_TOKEN" \
     https://discord.com/api/v10/users/@me
curl -s -H "Authorization: Bot $NEXUSCORE_DISCORD_BOT_TOKEN" \
     https://discord.com/api/v10/gateway/bot
```

> **A `401` here is far more often an empty variable than a dead token.**
> `credentials.sh` exports into the bash window that sourced it and nowhere
> else. Run the same request from PowerShell and `$env:NEXUSCORE_DISCORD_BOT_TOKEN`
> is empty, so the header goes out as `Authorization: Bot ` and Discord answers
> `{"message": "401: Unauthorized", "code": 0}` — which reads exactly like a
> revoked token and is not one. **Check the variable before you reset anything:**
>
> ```bash
> echo "${NEXUSCORE_DISCORD_BOT_TOKEN:+set}${NEXUSCORE_DISCORD_BOT_TOKEN:-EMPTY}"
> ```
>
> That prints `set` or `EMPTY` and never the token. If it says `EMPTY`, you are
> in the wrong window — `. scripts/manual/credentials.sh` and try again.
> Resetting a working token in the portal because of this costs you the token
> *and* leaves the harnesses failing for the same reason.

The PowerShell equivalent, if you set the tokens with `$env:` in **that** window:

```powershell
# PS-A — only works if this window holds the tokens; see the note above
$h = @{ Authorization = "Bot $env:NEXUSCORE_DISCORD_BOT_TOKEN" }
Invoke-RestMethod -Uri 'https://discord.com/api/v10/users/@me' -Headers $h
Invoke-RestMethod -Uri 'https://discord.com/api/v10/gateway/bot' -Headers $h
```

- `401 Unauthorized` — the token is wrong or was reset. Note that Discord resets
  the token automatically if an app exceeds 1000 IDENTIFY calls in 24 hours, and
  emails the owner; a token that worked yesterday can be dead today.
- Both succeed but `Start` still fails — that is the intent, not the token.
  `/gateway/bot` authenticates without identifying, so it cannot see intents.
- `session_start_limit.remaining` near zero — you have burned the daily session
  budget on failed connections. It resets after `reset_after` milliseconds.

`./scripts/manual/b6_preflight.sh` answers the intent question directly, without
a Gateway connection — see §9.

Discord: [Gateway intents](https://discord.com/developers/docs/events/gateway#gateway-intents),
[close event codes](https://discord.com/developers/docs/topics/opcodes-and-status-codes#gateway-gateway-close-event-codes).

### 4.4 Getting a Telegram chat id

Message the bot first — `/start` in the private chat with it. `getUpdates`
returns only what arrived after the bot existed, and Telegram refuses
`sendMessage` to a user who has never written to the bot (`403: bot can't
initiate conversation with a user`).

```bash
# BASH-A — the window that sourced credentials.sh
curl -s "https://api.telegram.org/bot$NEXUSCORE_TELEGRAM_BOT_TOKEN/getUpdates"
```

Look for `"chat":{"id":…,"type":…}`. The PowerShell form, if that window holds
the token, is:

```powershell
# PS-A
$t = $env:NEXUSCORE_TELEGRAM_BOT_TOKEN
(Invoke-RestMethod "https://api.telegram.org/bot$t/getUpdates").result |
  ForEach-Object { $_.message.chat | Select-Object id, type, username, title }
```

Empty `result` has three causes: you have not messaged the bot yet; a webhook is
set, which makes `getUpdates` return 409 — clear it with
`Invoke-RestMethod "https://api.telegram.org/bot$t/deleteWebhook"`; or a previous
poll already consumed the update, so send another message.

For a group, add the bot, send a message, and expect a negative id (`-100…` for
supergroups). **Privacy mode hides ordinary text from bots**, so send
`/start@YourBotName` to make it visible — and for §9 you must disable it
outright: `@BotFather` → `/setprivacy` → Disable, then remove and re-add the bot
to the group. `@userinfobot` gives your own user id, which equals your private
chat id — but it does not replace messaging your bot.

### 4.5 Getting a local AI endpoint

`ollama : The term 'ollama' is not recognized` means it is not installed, or was
installed in this session and PATH is stale. Install from
<https://ollama.com/download/windows>, then **open a new PowerShell window** —
an existing one keeps the PATH it started with.

```powershell
ollama --version
ollama pull llama3.2
```

Do not run `ollama serve` on Windows. The installer registers a background
service already listening on 11434, so `serve` fails with `bind: address already
in use` or `Only one usage of each socket address`. Confirm what is running
instead:

```powershell
Invoke-RestMethod http://localhost:11434/api/tags | Select-Object -Expand models | Select-Object name
```

That is also the list `NEXUSCORE_AI_TEST_MODEL` must name, **exactly as printed,
`:latest` included** — a model that is not pulled produces a live failure, not a
skip. `llama.cpp`'s `llama-server` works equally well; point the base URL at its
`/v1` and any non-empty key.

Prove the endpoint answers before involving NexusCore, so a failure has only one
possible owner. `-Depth` is required: without it `ConvertTo-Json` flattens the
nested message to `System.Collections.Hashtable` and Ollama rejects the body.

```powershell
$body = @{
  model    = $env:NEXUSCORE_AI_TEST_MODEL
  messages = @(@{ role = 'user'; content = 'Reply with exactly: OK' })
} | ConvertTo-Json -Depth 5

(Invoke-RestMethod -Method Post -Body $body -ContentType 'application/json' `
  -Uri "$env:NEXUSCORE_AI_TEST_BASE_URL/chat/completions").choices[0].message.content
```

If that prints a reply, the three variables are correct and `aicheck` will use
them unchanged. The first call after a reboot loads the model into memory and
can take a minute; the harness allows three.

**Use a throwaway server, a throwaway bot and a spending limit.** These
harnesses send real messages and spend real tokens. KB-28 is open: AI token
usage is discarded, so no cap inside NexusCore is denominated in money. The cap
has to be at the provider. A local Ollama model is the version of this test that
cannot cost anything.

---

## 5 — The dashboard in a browser

**Terminals:** PS-B (the mock) and PS-C (Vite), both in `web\`. Plus a browser.
**Leaves both running** until you stop them.

**Why the suite cannot.** No browser. `npm run test` covers `format.js` and SSE
frame parsing — the two pieces with logic, 14 tests. **No component is
covered.** A change to any of the eight — `ConfigPanel.jsx`, `EmptyState.jsx`,
`EventStream.jsx`, `ModuleControls.jsx`, `ModuleRail.jsx`, `SecretsPanel.jsx`,
`StatusBar.jsx`, `TokenGate.jsx` — is unverified by anything automated.

**Required:** Node 18+, a browser, ports **8080** and **5173** free. No Core and
no database — `web/mock/server.js` stands in for both. The mock listens on 8080
and the dashboard reaches it through Vite's proxy, so everything is same-origin
and no CORS is involved.

### 5.1 The token, before anything else

**The admin token is `dev-token`** — but only if `NEXUSCORE_ADMIN_TOKEN` is
unset. `web/mock/server.js` reads
`process.env.NEXUSCORE_ADMIN_TOKEN || 'dev-token'`, so a window that still has
that variable from §4 or the smoke test hands the mock a *different* token
without saying so, and `dev-token` is then correctly rejected at the gate. That
reads as a broken token gate and is the opposite: the gate working.

```powershell
# PS-B, before starting the mock
Remove-Item env:NEXUSCORE_ADMIN_TOKEN -ErrorAction SilentlyContinue
```

**Read the token off the mock's first line rather than deducing it.** On a
successful start it prints both facts you need — that it bound the port, and
which token it took:

```
mock NexusCore Core listening on http://localhost:8080 (token: dev-token)
```

If that line is absent, the mock is not running and nothing you type at the gate
can work.

### 5.2 Starting the two processes

**Use `npm.cmd`, not `npm`.** In PowerShell the bare name resolves to
`npm.ps1`, and a default Windows execution policy refuses to load it:

```
npm : File C:\Program Files\nodejs\npm.ps1 cannot be loaded because running
scripts is disabled on this system.
```

`npm.cmd` is the same npm through the batch shim, which no policy governs. It
is the fix that needs no privilege and changes nothing outside this command.
The alternative, if you would rather type `npm`, is
`Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass` — but note that it
lasts only for the current window and is **not** inherited by the other one, so
you would need it in both PS-B and PS-C.

```powershell
# PS-B — the Core stand-in. Keep this window; two checks need to kill and restart it.
cd C:\Projects\Claude\WinCore\web
Remove-Item env:NEXUSCORE_ADMIN_TOKEN -ErrorAction SilentlyContinue
npm.cmd ci
npm.cmd run mock
```

```powershell
# PS-C — the dashboard. Ctrl+C stops it.
cd C:\Projects\Claude\WinCore\web
npm.cmd run dev
```

Then open <http://localhost:5173>.

Do not use `cd web && npm ci` or `npm run mock &` from PowerShell 5.1 — it has
neither `&&` nor a trailing `&`, and both are parse errors rather than quiet
no-ops. On Linux or macOS the original still applies:

```bash
cd web && npm ci
npm run mock &
npm run dev
```

`npm ci` reports two vulnerabilities. They are four dev-server advisories in
`vite` and `esbuild`, two of them Windows-only, with no fix on the 5.x line this
project pins — [KB-41](KNOWN_BUGS.md#kb-41) records them and the mitigation.
**Do not run `npm audit fix --force`**: npm's fix is vite 8.x against `^5.4.11`,
which would rewrite the build `autotest.sh` step 19 verifies. For this section,
do not pass `--host`, do not browse untrusted sites while the dev server runs,
and stop it afterwards.

The `allow-scripts` warning about `esbuild@0.21.5` is harmless. That postinstall
only verifies the platform binary, and `node_modules/@esbuild/win32-x64/` is
already installed as an optional dependency. If Vite ever does complain about a
missing esbuild binary, `npm.cmd approve-scripts --allow-scripts-pending`.

### 5.3 The port trap, which costs an hour if you meet it cold

**A dead mock presents as a token failure, not as a dead mock.** If the mock
exits on `EADDRINUSE` and you carry on to the dashboard, Vite still proxies
`/api` to 8080 — so the login form reaches whatever *else* holds that port,
which has its own admin token and refuses yours. `TokenGate.jsx` reports **"The
Core rejected that token"**, which is accurate and completely misleading: a Core
did reject it, just not the one you meant to run. Every token you try will fail,
including the right one.

`EADDRINUSE: address already in use :::8080` most often means a `nexuscore.exe`
left over from §8 or `smoke-test.sh`, or an earlier mock whose window was closed
without stopping it. Node reports the address as `:::8080` because it binds
dual-stack IPv6; an IPv4-only listener on 8080 collides just the same. Find the
owner by name, not just by pid:

```powershell
# PS-A
Get-NetTCPConnection -LocalPort 8080,5173 -State Listen -ErrorAction SilentlyContinue |
  Select-Object LocalPort, OwningProcess,
    @{n='Process'; e={ (Get-Process -Id $_.OwningProcess -ErrorAction SilentlyContinue).ProcessName }}
```

Then either stop it — `Stop-Process -Id <pid>` — or leave it alone and move the
mock, which is the better choice when the thing on 8080 is a Core you meant to
keep:

```powershell
# PS-B, the mock's window
$env:PORT = '8090'; npm.cmd run mock

# PS-C, the dashboard's window — Vite proxies to wherever you point it
$env:NEXUSCORE_CORE_URL = 'http://localhost:8090'; npm.cmd run dev
```

Both variables must be set in their own window: they are read by two different
processes, and `NEXUSCORE_CORE_URL` is what `vite.config.js` proxies `/api` and
`/healthz` to. Setting one without the other gives a dashboard that loads and
then fails every request, which looks like a broken build.

**Confirm the mock owns the port before touching the browser.** It exits
immediately on a conflict, so a `npm.cmd run mock` that stays up and prints its
`listening on … (token: …)` line *is* the confirmation. Starting it in a second
window does not help: both instances fail against the same occupied port.

To ask 8080 directly what it is, without the browser or the proxy in the way:

```powershell
Invoke-RestMethod http://localhost:8080/api/v1/modules -Headers @{ Authorization = 'Bearer dev-token' }
```

`echo`, `discord` and `obsidian` come back only from the mock. A `401` means
something else holds the port and wants a different token. Note that `/healthz`
answers `{status, uptime_sec}` from both the mock and a real Core — by design,
since the mock mirrors the Core — so it cannot tell them apart.
`/api/v1/modules` can.

If that call succeeds but the gate still refuses `dev-token`, the problem is not
a cached credential — the dashboard stores nothing, so a reload already clears
everything there is to clear. Look again at which process owns 8080.

Nothing in this repository listens on 8080 by default except a plain
`nexuscore.exe` (`NEXUSCORE_LISTEN_ADDR` defaults to `:8080`). `smoke-test.sh`
uses `:8099`, `windows_test.ps1` uses 8241/8242, `pg_test.sh` uses `:8231`,
`restart_test.sh` uses `:8251`, and `docker-compose.dev.yml` exposes only 5432 —
so a collision here is a Core started by hand, or an application that has
nothing to do with NexusCore.

### 5.4 Part A — the checklist against the mock

**What the mock gives you.** Three modules — `echo` running, `discord` stopped,
`obsidian` failed with `secrets backend unavailable` — one seeded secret whose
value must never be rendered, two seeded events, and a heartbeat event every
five seconds so the stream visibly moves.

All fourteen, after any component change. The first nine run against the mock as
started above; the last five each need the mock restarted with a switch.

```
[ ] Token gate: a wrong token is refused with a visible message, not a blank page
[ ] Token gate: the right token gets in, and a reload returns to the gate —
    the token is held in memory only and never written to browser storage
[ ] Module rail: every configured module is listed with its real status
[ ] Start/stop: the button acts, and the status changes without a manual reload
[ ] Event stream: events appear live, newest first, and do not duplicate
[ ] Event stream: kill the mock server — the UI says disconnected rather than
    silently freezing (KB-10 is the Core-side twin of this)
[ ] Event stream: restart it — the stream re-establishes, or the UI says it will not
[ ] Secrets: a value is never rendered, only its key (KB-26)
[ ] Empty states: with no modules and no events, the panels explain rather than
    showing an empty box                          [NEXUSCORE_MOCK_EMPTY=1]
[ ] Config panel: the running Core's settings are listed, and no secret value
    appears among them
[ ] Failure: a start that fails says so, and the rail does not show a status
    the Core never reported                       [NEXUSCORE_MOCK_FAIL=start]
[ ] Failure: the config panel explains a failed load rather than rendering a
    blank card                                    [NEXUSCORE_MOCK_FAIL=config]
[ ] Failure: "no secrets" and "could not load secrets" are visibly different
    states, not the same empty box                [NEXUSCORE_MOCK_FAIL=secrets]
[ ] Gate: with the mock stopped, the gate says it could not reach the Core —
    wording distinct from a rejected token        [mock not running]
```

**How to perform the awkward ones.**

- *Wrong token, then right token* — just reload. `AuthContext.jsx` keeps the
  token in React state and nowhere else ("Plan C constraint: no browser
  storage"), so every reload returns to the gate and you can retry as often as
  you like. **Do not go looking for site data to clear — there is none**, and an
  admin bearer token surviving a reload would be the defect, not the feature.
- *Start/stop* — `discord` starts stopped and `obsidian` is failed, so both
  buttons have something to act on. The rail must change without a reload.
- *Kill the mock* — Ctrl+C in PS-B, or close it. Watch the dashboard, do not
  reload it: the point is what an already-open page does.
- *Restart it* — `npm.cmd run mock` again in PS-B.
- *Secrets* — `discord.bot_token` is seeded with the value
  `seed-value-never-returned`. Search the rendered page and the network
  responses for that string; finding it anywhere is a KB-26 failure.
- *Empty states* — the mock seeds modules and events, so this check is
  unreachable by default. Start it with the seeds off, **in PS-B** — the
  variable has to reach `node`, and PS-C is a different process:

  ```powershell
  $env:NEXUSCORE_MOCK_EMPTY = '1'; npm.cmd run mock
  ```

  No modules, no secrets, no events, no heartbeat — a fresh Core, which is the
  state a developer otherwise never sees. **Unset it afterwards** or every later
  check runs against an empty mock:
  `Remove-Item env:NEXUSCORE_MOCK_EMPTY`.

- *The four failure checks* — every route in the mock succeeds, so the last four
  are unreachable by default for the same reason empty states were.
  `NEXUSCORE_MOCK_FAIL` makes chosen routes answer 500:

  ```powershell
  # PS-B
  $env:NEXUSCORE_MOCK_FAIL = 'start'; npm.cmd run mock
  ```

  Accepts a comma-separated list of `start`, `config`, `secrets`, `events`. A
  value it does not recognise makes the mock **exit 2 rather than start**: a
  typo that quietly failed nothing would let you tick a check you never
  performed, which is the failure this whole section keeps running into.

  Run them one at a time. `start` and `config` together tell you less than
  either alone, because a dashboard that renders one error well can hide
  another. **Unset it between runs.**

  The last check needs no switch — stop the mock entirely and try to log in.
  `TokenGate.jsx` distinguishes `UnauthorizedError` from everything else, so
  "Couldn't reach the Core" and "The Core rejected that token" are different
  messages. Only the second was ever exercised, and confusing the two is what
  cost a session to the port collision above.

The sixth is the one that matters most and is easiest to skip: a dashboard that
silently stops updating is worse than one that reports being down, because it
looks exactly like a quiet system.

### 5.5 Part B — run it once against a real Core

Everything above tests the dashboard against `web/mock/server.js`. **The mock is
a second, hand-maintained implementation of the Core's HTTP surface, and nothing
checks that the two agree.** If a route drifts, the dashboard passes all
fourteen checks and fails against the Core it ships with. The heartbeat defect
found on 2026-08-03 ([KB-43](KNOWN_BUGS.md#kb-43)) was that drift in miniature:
harmless, and proof that nobody was looking.

**Stop the mock in PS-B first** — the Core wants the same port — and note the
`cd`. Every block above leaves you in `web\`, where `.\core\cmd\nexuscore` does
not exist and `.\bin\nexuscore.exe` resolves to `web\bin\`:

```powershell
# PS-A, at the repository root. PS-B is now free; PS-C keeps running Vite.
cd C:\Projects\Claude\WinCore
go build -o bin\nexuscore.exe .\core\cmd\nexuscore

$env:NEXUSCORE_ADMIN_TOKEN    = 'manual-test-token'
$env:NEXUSCORE_WEBHOOK_SECRET = 'manual-test-secret'
$env:NEXUSCORE_MODULES        = 'echo'    # something to start and stop
$env:NEXUSCORE_RULES_ENABLED  = 'true'
.\bin\nexuscore.exe
```

`bin\` is gitignored and is the recommended output directory; `go build` creates
it. The Core listens on `:8080`, which is where `vite.config.js` already points,
so the dashboard needs no change — leave PS-C running `npm.cmd run dev`, and log
in with `manual-test-token`.

**Two windows in two directories is the whole trap here:** the Core is run from
the repository root (PS-A), Vite from `web\` (PS-C).

**Which checks transfer, and which do not.** Checks 1–8 and 10 apply unchanged
and are the point of the exercise: they are the first evidence that the
dashboard works against Core rather than against a fixture. Checks 9 and 11–13
do not — `NEXUSCORE_MOCK_EMPTY` and `NEXUSCORE_MOCK_FAIL` are mock switches, and
a real Core has no equivalent. Check 14 does transfer: stop the Core and try to
log in.

Two differences to expect rather than report:

- **No heartbeat.** The mock ticks every five seconds; a real Core publishes
  only what actually happens. Start and stop `echo` to make events.
- **A real secret.** `PUT /api/v1/secrets/{key}` seeds one — the value must
  still never render, and now the encryption is real too.

**And one difference that is not one.** The badge must read **live** within a
second of logging in, on a Core that has published nothing at all. If it sits at
`connecting…` until you start `echo`, that is [KB-54](KNOWN_BUGS.md#kb-54)
returning: the stream is open and the Vite proxy is holding its headers because
the Core has not written a body byte. "No heartbeat" explains an empty event
list; it does not explain a badge that never goes green.

**Teardown.** Ctrl+C the Core in PS-A and Vite in PS-C. Then clear the two
variables, or §9 inherits `NEXUSCORE_ADMIN_TOKEN=manual-test-token` and the
tokens will not match what you type there:

```powershell
Remove-Item env:NEXUSCORE_ADMIN_TOKEN,env:NEXUSCORE_WEBHOOK_SECRET,env:NEXUSCORE_MODULES,env:NEXUSCORE_RULES_ENABLED -ErrorAction SilentlyContinue
```

**A production build is separately worth running:** `npm.cmd run build` (43
modules). It catches import errors that `vite dev` tolerates. `autotest.sh` step
19 already runs both `npm test` and `npm run build`, so a green suite has covered
that half — **the nine checks above are the entire value of this section**, and
none of them is reachable from a terminal.

---

## 6 — Two-node replication

**Terminal:** BASH-A. **Leaves `pg-a` and `pg-b` running on 5443/5444.**

**Why the suite cannot.** Needs two PostgreSQL databases with
`wal_level = logical`. `synccheck` runs its offline half — it asserts that every
configuration it cannot honour is refused at boot, which is real coverage — and
prints `SKIP` for replication itself, stating plainly: *"Nothing about
replication itself was checked."*

**Required**

- Two separate PostgreSQL 15+ databases, both with every migration applied
  (§1 green against each) and both on `wal_level = logical`.
- `NEXUSCORE_SYNC_TEST_DB_A` and `NEXUSCORE_SYNC_TEST_DB_B`.

**Two databases, quickly**

Two things decide every address below, and only one of them is obvious.

**Pick ports nothing else holds.** 5433 is what the PostgreSQL installer falls
back to when 5432 is taken, so on a machine that satisfied §1 with a native
install, a container published on 5433 will collide with it and the harness will
read the wrong server. 5443/5444 are used below for that reason.

**Do not put `127.0.0.1` in the two `export` lines.** `CREATE SUBSCRIPTION` is
executed by node B's *PostgreSQL server*, which resolves the publisher's address
inside its own container — where `127.0.0.1` is that container and the host's
published ports do not exist. The address has to work from the host, because
Core and `synccheck` connect from there, *and* from inside the other container.
Under Docker Desktop `host.docker.internal` is the one name that does both; on
Linux add `--add-host=host.docker.internal:host-gateway` to each `docker run`.
This cost a run — [KB-44](KNOWN_BUGS.md#kb-44).

```bash
# BASH-A
docker rm -f pg-a pg-b 2>/dev/null
docker run -d --name pg-a -e POSTGRES_PASSWORD=x -p 5443:5432 postgres:16 -c wal_level=logical
docker run -d --name pg-b -e POSTGRES_PASSWORD=x -p 5444:5432 postgres:16 -c wal_level=logical
sleep 5
for c in pg-a pg-b; do
  for f in deploy/migrations/*.sql; do
    docker exec -i "$c" psql -U postgres -d postgres -v ON_ERROR_STOP=1 < "$f" || break
  done
done
export NEXUSCORE_SYNC_TEST_DB_A='postgres://postgres:x@host.docker.internal:5443/postgres?sslmode=disable'
export NEXUSCORE_SYNC_TEST_DB_B='postgres://postgres:x@host.docker.internal:5444/postgres?sslmode=disable'
```

`docker rm -f` first: the containers survive a failed run, and `docker run`
against a name already taken fails while leaving the *old* container up, so a
second attempt silently tests whatever the first one built. Migrations go in
through `docker exec` rather than a host `psql` because that reaches the
container even when something else holds the port, because it connects over the
container's socket where the image's `pg_hba.conf` trusts local connections —
no password — and because it takes the file on **stdin**, so §0.2 rule 5 cannot
bite here.

**Confirm before running.** Both databases must answer `logical` and report the
same table count, and node B's container must be able to reach node A:

```bash
for c in pg-a pg-b; do
  docker exec "$c" psql -U postgres -tAc "SHOW wal_level"
  docker exec "$c" psql -U postgres -tAc \
    "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'"
done
docker exec pg-b psql -d "$NEXUSCORE_SYNC_TEST_DB_A" -tAc "select 1"
```

The last line is the one worth keeping. It asks node B's container exactly the
question `CREATE SUBSCRIPTION` will ask it, and a `1` means the address is right
from the only place whose opinion counts. A table count of `0`, or a count that
differs between the two, means the migration loop above did not finish — which
is the same thing `FAIL: … has no sync_scope column` reports thirty seconds
later, but here, before you have started anything.

**Run**

```bash
go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore
go build -o /tmp/synccheck nexuscore/core/cmd/synccheck
/tmp/synccheck -core /tmp/nexuscore
```

`-core` is required; without it `synccheck` exits 2. So does `clustercheck`.

**Expect** — the `SKIP` block replaced by lines reporting which rows crossed and
which did not: `replicates`, `filtered`, `local-only`, `idempotent`,
`aggregate`. **`filtered` and `local-only` matter more than `replicates`** — a
sync that copies everything is easy and wrong.

**Reading a failure**

| Symptom | Known cause |
| --- | --- |
| `has no sync_scope column — run 0006` | The migrations did not go in. You are running an older §6 — a host `psql "$URL" -f …` whose `-f` was dropped (§0.2 rule 5), so every file was skipped in silence. The `docker exec` loop above is immune, and the table count in the confirmation step says so before you start anything. [KB-55](KNOWN_BUGS.md#kb-55) |
| Still `SKIP` | One of the two variables is unset, or set in a different window |
| Refuses at boot naming `wal_level` | The containers were started without `-c wal_level=logical`. Recreate them; a running server cannot be changed without a restart |
| `replicates` fails, everything else passes | **[KB-44](KNOWN_BUGS.md#kb-44).** Node B's address is not resolvable from inside node A's container. `127.0.0.1` inside a container is the container — use `host.docker.internal` in both `export` lines |
| Everything passes but no rows crossed | The publication exists and streams nothing — see below |
| `psql: could not connect` on 5443 | A native PostgreSQL took that port at install time. Move both containers up a pair and change the two `export` lines with them |

**The silent failure to watch for:** `CREATE PUBLICATION` succeeds on
`wal_level = replica`. The catalog row appears, nothing errors, and the
publication streams nothing to anybody forever. Core checks the setting at
startup and refuses rather than allow it — if you have bypassed that check, you
have bypassed the only thing standing between you and a replica that is quietly
empty.

**Teardown** — these two containers are the most commonly forgotten thing in
this file, and the two variables that point at them are the second:

```bash
docker rm -f pg-a pg-b
unset NEXUSCORE_SYNC_TEST_DB_A NEXUSCORE_SYNC_TEST_DB_B
```

**Both lines, or the next `./autotest.sh` in this window fails step 15.**
`synccheck` skips the two-node half when the variables are unset and *runs* it
when they are set — so a shell that still names two databases you have just
deleted asks for the check and cannot have it:

```
FAIL: two-node: opening NEXUSCORE_SYNC_TEST_DB_A: pgstore: ping:
      dial tcp 192.168.0.5:5443: No connection could be made…
```

That is `synccheck` being right. `host.docker.internal` resolved to the host's
LAN address exactly as §6 intends; nothing was listening on it, because you
removed the container. The `unset` is what turns the next run's step 15 back
into the honest `SKIP` it should be.

---

## 7 — Restart and crash recovery

**Terminal:** BASH-A. **Leaves nothing running.**

**Why the suite cannot.** Checking what survives a restart requires the process
to actually end. `workflowcheck` covers the in-process restart; it does not
cover a process killed and started again against the same database, which is
the only version an operator ever sees.

Three claims depend on it:

- The **scheduler** reloads stored cron expressions at boot. On `memstore` the
  schedule set is empty at every boot, so this is only true on Postgres — which
  is why the scheduler in practice needs one.
- The **rule engine** reloads stored rules at boot, same caveat.
- The **workflow engine abandons** an interrupted run as *failed* rather than
  resuming it, preserving the step it reached. A deliberate decision — and a
  decision nobody verified is indistinguishable from an accident.

**Required:** §1 green, `NEXUSCORE_DATABASE_URL` set, Go 1.22.x, `curl`, port
8251 free. As in §1, the script supplies Core's own required configuration; any
`NEXUSCORE_*` you export yourself is inherited by the Core it starts.

**Run**

```bash
# BASH-A
./scripts/manual/restart_test.sh
```

**Expect** — five `PASS` lines and `== restart_test: 5 passed, 0 failed ==`.

**Check 4 is the one to read carefully.** An interrupted run must come back as
`failed`:

| Status after restart | Verdict |
| --- | --- |
| `failed` | Correct. Abandoned deliberately, step preserved. |
| `running` | **The bad outcome.** Nothing will ever advance that row and nothing will ever tell you. A permanent lie in the runs table. |
| `done` | **Worse.** It did not finish, and something recorded that it did. |

**Reading a failure**

| Symptom | Known cause |
| --- | --- |
| Refuses with exit 2 | `NEXUSCORE_DATABASE_URL` unset |
| Port 8251 in use | A previous run of this script died without cleaning up. `Stop-Process -Name nexuscore` |
| Checks 1–2 fail (nothing reloaded) | You are pointed at `memstore`, not Postgres. The URL is set but wrong, and Core fell back |
| Check 4 says `running` | The abandon-on-boot path did not run. Read `workflows.Engine`'s startup, not the test |

**Not covered:** killing Core mid-write. This stops Core *between* operations —
the common case, not the cruel one. Torn writes are the database's problem and
its answer is a transaction; to test that, `kill -9` during a burst rather than
between two.

---

## 8 — Driving the stored components by hand

**Terminals:** BASH-C holds a Core you start yourself; BASH-B drives it with
`curl` and `psql`. **Leaves a Core on :8080 — stop it before §5 or §9.**

**Why this is here.** The rule engine, the scheduler, the task manager and the
workflow engine each have a harness that proves the component offline
(`rulescheck`, `schedulercheck`, `taskcheck`, `workflowcheck`, steps 11-16).
None of them shows you the thing an operator actually does: create the stored
row against a real Core and watch it fire.

All four need `pgstore`, because all four store their configuration and
`memstore` starts empty at every boot — a `memstore` Core with the scheduler on
never fires anything. So §1 is the prerequisite for every one of them.

These moved here from `TESTING.md`, which had grown a second half that
duplicated `SETUP.md` and was superseded by `smoke-test.sh` and
`scenario-test.sh`. These four were the only part of it nothing else covered.

**Which of the four have an HTTP API, and which do not**

This decides whether you use `curl` or `psql`, and it has changed:

| Component | API | How you create one |
| --- | --- | --- |
| Rules | **Yes** — `GET/POST/PUT/DELETE /api/v1/rules`, `GET /api/v1/rules/budget` | `curl`. KB-1 is fixed |
| Workflows | **Yes** — `GET/POST/PUT/DELETE /api/v1/workflows`, plus `/runs` and `/stats` | `curl` |
| Scenarios | **Yes** — `GET/POST/DELETE /api/v1/scenarios`, `GET /api/v1/scenarios/stats` | `curl`, or save a note. §9 |
| Schedules | **No** | `psql` |
| Tasks | **No** | `psql`, and nothing writes one yet |

**Start the Core once, for all of §8** — in BASH-C, and leave it. `$EXE` is
`.exe` on Windows and empty elsewhere, so this block is the same on both:

```bash
# BASH-C, at /c/Projects/Claude/WinCore
EXE="$(go env GOEXE)"
go build -o "bin/nexuscore$EXE" ./core/cmd/nexuscore

export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
export NEXUSCORE_ADMIN_TOKEN='manual-8'
export NEXUSCORE_WEBHOOK_SECRET='manual-8-secret'
export NEXUSCORE_RULES_ENABLED=true
export NEXUSCORE_SCHEDULER_ENABLED=true
export NEXUSCORE_WORKFLOWS_ENABLED=true
"./bin/nexuscore$EXE"
```

Everything below runs in **BASH-B**, against that Core:

```bash
# BASH-B
export B='http://localhost:8080' AUTH='Authorization: Bearer manual-8'
export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
curl -s -H "$AUTH" "$B/healthz"        # prove the Core answers before anything else
```

### 8.1 Rule engine, by hand

`rulescheck` proves the engine against the real bus and store. This proves the
*deployment* — that a rule created against a running Core fires on a real
webhook.

**There is a rules API now.** Use it: `POST /api/v1/rules` validates the body,
takes effect immediately without a restart, and is what the dashboard and
`scenario-test.sh` both use. Inserting into the `rules` table with SQL
(`deploy/migrations/0003_rules.sql` for the schema; the columns are `name`,
`topic`, `match_field`, `match_value`, `action_kind`, `action_topic`, `enabled`)
still works, still needs a restart or `NEXUSCORE_RULES_RELOAD_INTERVAL`, and
skips every validation the route performs — do that only to test the loader.

```bash
# BASH-B
curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
  "name":"github opened -> notepadpp",
  "topic":"webhook.github",
  "field":"action",
  "equals":"opened",
  "action":{"kind":"publish","topic":"module.notepadpp.write_request"}}' \
  "$B/api/v1/rules"

curl -s -H "$AUTH" "$B/api/v1/rules"          # it is there, and live
```

Then send a signed webhook whose payload matches. The signature is HMAC-SHA256
of the raw body with `NEXUSCORE_WEBHOOK_SECRET` — **and the admin token as
well**, because [KB-12](KNOWN_BUGS.md#kb-12) is open by decision: the webhook
route sits inside `auth.Middleware` like every other route, so a correct
signature on its own is refused. Omit `-H "$AUTH"` here and you get
`{"error":"unauthorized"}`, which looks exactly like a bad signature and is not:

```bash
# BASH-B
body='{"action":"opened","path":"from-webhook.txt","content":"hello\n"}'
sig="$(printf '%s' "$body" | openssl dgst -sha256 -hmac 'manual-8-secret' -hex | sed 's/^.*= //')"
curl -s -X POST -H "$AUTH" -H "X-NexusCore-Signature: $sig" -H 'Content-Type: application/json' \
     -d "$body" "$B/api/v1/webhooks/github"
```

The route answers `{"id":"…","topic":"webhook.github"}`. Both ways of being
refused are `401` and they are told apart only by the body — worth provoking
each once: `{"error":"unauthorized"}` is the token, `{"error":"invalid or
missing signature"}` is the HMAC.

**Expected:** the matching webhook produces **two** events in
`GET /api/v1/events` — the `webhook.github` one, and a
`module.notepadpp.write_request` with `"source":"rules"` and the *same* payload —
and, if a Notepad++ module is running, the file appears in the watched folder. A
payload with `"action":"closed"` produces only the first.

```bash
curl -s -H "$AUTH" "$B/api/v1/events?limit=10" | grep -o 'module.notepadpp.write_request'
curl -s -H "$AUTH" "$B/api/v1/rules/budget"    # why a rule stopped firing
```

| Symptom | Known cause |
| --- | --- |
| `503` from `/api/v1/rules` | `NEXUSCORE_RULES_ENABLED` is not set on the Core in BASH-C |
| `{"error":"unauthorized"}` on the webhook | No `-H "$AUTH"`. KB-12: the route needs the admin token *as well as* the signature |
| `{"error":"invalid or missing signature"}` | The HMAC. `printf '%s'` (not `echo`) and the same secret the Core in BASH-C was started with |
| Rule created, nothing fires | The webhook was refused — a `401` on the webhook route, which is a different response from the rule not matching. Check the webhook's own reply first |
| Rule fires once, then never | The process-lifetime ceiling. `GET /api/v1/rules/budget` says so |
| SQL-inserted rule does nothing | No reload. Restart Core, or set `NEXUSCORE_RULES_RELOAD_INTERVAL=30s` before starting it |

**Do not point a rule at `module.ai.completion_request` and leave it running.**
The rule engine's limits apply, but they are counts, not money — KB-2's fix caps
actions and KB-28 is why no cap is denominated in currency.

### 8.2 Scheduler, by hand

`schedulercheck` proves the Scheduler against the real bus and store. This
proves the *deployment* — that a schedule written to the database is loaded by a
running Core and fires on the clock.

**There is no schedules API.** The schedule goes in with SQL, and the Core must
be restarted to pick it up. That is the point of doing this by hand once.

```bash
# BASH-B. Both run against a Core that is up; it is the *restart* below that
# loads the schedule, so nothing needs stopping first.
psql -d "$NEXUSCORE_DATABASE_URL" -v ON_ERROR_STOP=1 -f deploy/migrations/0004_schedules.sql
psql -d "$NEXUSCORE_DATABASE_URL" -c "
INSERT INTO schedules (name, cron_expr, enabled)
VALUES ('heartbeat', '@every 1m', true);"

psql -d "$NEXUSCORE_DATABASE_URL" -c 'SELECT name, cron_expr, enabled FROM schedules;'
```

**That last line is the point.** One row back means both statements ran. No
`schedules` table, or an empty result, means they did not — §0.2 rule 5 — and
the Core will start with `schedules=0` and fire nothing, which reads as a broken
scheduler and is not one.

Restart the Core in BASH-C. It logs the schedule count, the zone it resolved, and
one line per schedule started:

```
level=INFO msg="scheduler: schedule started" schedule=… name=heartbeat cron="@every 1m" topic=scheduler.heartbeat.fired
level=INFO msg="scheduler: started" schedules=1 location=Europe/Prague reload_interval=0s
```

**Expected:** within a minute, `GET /api/v1/events` contains a
`scheduler.heartbeat.fired` event with `"source":"scheduler"` and a payload
naming the schedule, its id, its expression and the firing time — and the same
event arrives live on `GET /api/v1/events/stream`.

```bash
# BASH-B
curl -s -H "$AUTH" "$B/api/v1/events?limit=5" | grep -o 'scheduler.heartbeat.fired'
```

**To make it do something**, add a rule — this is the composition the two plans
exist for, and the Scheduler on its own is deliberately inert. Over the API this
time, because rules have one:

```bash
curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
  "name":"heartbeat -> notepadpp",
  "topic":"scheduler.heartbeat.fired",
  "action":{"kind":"publish","topic":"module.notepadpp.write_request"}}' \
  "$B/api/v1/rules"
```

Each firing should now produce **two** events: the `scheduler.heartbeat.fired`
one, and a `module.notepadpp.write_request` with `"source":"rules"` and the
*same* payload.

**Checking the timezone.** `0 7 * * *` means seven o'clock in
`NEXUSCORE_SCHEDULER_TIMEZONE`, defaulting to the host's local zone. Set it to
something obviously different (`NEXUSCORE_SCHEDULER_TIMEZONE=UTC`) and confirm
the startup log's `location=` says so. An unknown zone is refused at boot with
the variable named, not silently ignored.

| Symptom | Known cause |
| --- | --- |
| Core refuses to boot | `0004_schedules.sql` not applied. Unlike tasks, the scheduler fails the whole boot on a missing table |
| Boots, but logs `schedules=0` | The table is there and the `INSERT` is not. Almost always §0.2 rule 5; the `SELECT` above says which |
| Nothing fires | The name must be lowercase letters, digits and hyphens — it becomes the topic |
| Schedule edited, old behaviour | No reload. Restart, or `NEXUSCORE_SCHEDULER_RELOAD_INTERVAL=30s` |
| Fires at the wrong hour | `location=` in the startup log is not the zone you assumed |

**Two things worth knowing before you rely on this.** A Core that is down when a
schedule was due simply misses that firing — there is no catch-up and no record
that it was missed. And a schedule pointed (via a rule) at
`module.ai.completion_request` is unattended recurring spend: the rule engine's
limits apply, but `NEXUSCORE_RULES_MAX_ACTIONS_TOTAL` is a process-lifetime
ceiling, so a long-running Core with a daily schedule will reach it eventually
and stop firing with only a log line to say so. `docs/ROADMAP.md` part 4.

### 8.3 Task manager, by hand

`taskcheck` proves the RPC and the store against a real gRPC connection. This
proves the *deployment* — that a task a module reports is readable afterwards.

**There is no tasks API**, and there is a second reason this section is short:
**no module reports task status yet**. `modules/ai` is the obvious first caller
and building it is Part F's work, so until then the only way to create a task
against a running Core is a client of your own speaking `CoreService`. What you
can verify today is the schema and the read path.

```bash
# BASH-B
psql -d "$NEXUSCORE_DATABASE_URL" -v ON_ERROR_STOP=1 -f deploy/migrations/0005_tasks.sql

psql -d "$NEXUSCORE_DATABASE_URL" -c "
SELECT id, module_id, kind, status, error, updated_at
  FROM tasks ORDER BY updated_at DESC LIMIT 20;"

# What is still running, per module — the question the feature exists for.
psql -d "$NEXUSCORE_DATABASE_URL" -c "
SELECT module_id, status, count(*)
  FROM tasks GROUP BY module_id, status ORDER BY module_id;"
```

Zero rows is the expected result today, and is not a failure: nothing writes a
task yet. `(0 rows)` under a printed header means the table is there and the
read path works. `psql: warning: extra command-line argument …` means neither
was tested — §0.2 rule 5.

**To confirm the missing-table behaviour is what it claims**, start a Core
against a database *without* `0005_tasks.sql` applied. It should boot, serve and
pass `/healthz` exactly as before; only a module that calls `ReportTaskStatus`
sees an error, and only that module. This is the difference from
`NEXUSCORE_SCHEDULER_ENABLED`, which fails the whole boot against a database
missing `0004_schedules.sql`.

**Three things worth knowing before you rely on this.** Nothing reaps a task, so
a module that dies mid-job leaves its task `running` for ever and nothing marks
it stale. A task changing status publishes **nothing** on the bus, so no rule can
react to a failed job. And with `memstore` the finished-task cap
(`DefaultMaxTasks`, 10,000) evicts terminal tasks only — a Core with 10,000
simultaneously unfinished jobs grows instead of forgetting live work, which is
deliberate and is also the honest symptom of a module that stopped reporting
completion. `docs/ROADMAP.md` part 5.

### 8.4 Workflows, by hand

`workflowcheck` proves the engine offline. This proves the *deployment* — that a
workflow created against a running Core runs its steps in order and records the
run, and that a run interrupted by a restart comes back `failed` rather than
`running` (which is §7's check 4, from the other side).

**Workflows have a full API.** Create one, then trigger it:

```bash
# BASH-B
curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
  "name":"note then announce",
  "trigger":"webhook.deploy",
  "trigger_field":"action",
  "trigger_equals":"released",
  "steps":[
    {"name":"write the note","module_id":"notepadpp","action":"write"},
    {"name":"say so","module_id":"telegram","action":"send"}
  ]}' "$B/api/v1/workflows"

curl -s -H "$AUTH" "$B/api/v1/workflows"        # it is there
```

**A step names a module and a verb; it does not name a topic.** The engine
composes `module.<module_id>.<action>_request` itself
(`workflows.RequestTopic`), so `"module_id":"notepadpp","action":"write"`
publishes on `module.notepadpp.write_request`. Writing `"topic":…` instead is
refused with the shape it wanted, because the decoder rejects unknown fields —
and `"action":"write_request"` is refused too, by name, since it would compose
`…write_request_request`. The topic is derived rather than stored so that a step
cannot address anything that is not a module request; a step that could publish
anywhere is the rule engine with extra steps.

Trigger it with a signed webhook, exactly as in 8.1 but on `webhook.deploy` with
`"action":"released"`. Then read the run — **substituting a real id**, which the
first command prints:

```bash
curl -s -H "$AUTH" "$B/api/v1/workflows/runs"          # newest first
curl -s -H "$AUTH" "$B/api/v1/workflows/runs/run-1"    # one run; use the id above
curl -s -H "$AUTH" "$B/api/v1/workflows/stats"
```

**Expected:** one run, `status: "done"`, `"step":2,"step_count":2`, and both
request topics in `GET /api/v1/events` carrying the triggering payload
unchanged. The workflow engine sequences; it does not transform.

**A run record counts steps; it does not list them.** `runs/{id}` answers with
`step` and `step_count` — "stopped on step 3 of 5" — and no per-step detail, by
decision (`workflows.Run`). What each step did is in the events it published,
which are already in the event store; that is where to look, not in the run.

**And `stats` counts this process, not the table.** `started`, `completed`,
`failed` are the engine's counters since boot, so a Core that has just restarted
reports zeros while `runs` lists last week's failures — including any run the
restart abandoned, which is marked `failed` by the *store* at boot and never
passes through the engine. Two different questions:

```console
$ curl -s -H "$AUTH" "$B/api/v1/workflows/stats"
{"started":0,"completed":0,"failed":0,"refused":0,"in_flight":0,"max_concurrent_runs":16}

$ curl -s -H "$AUTH" "$B/api/v1/workflows/runs?status=failed"
[{"id":"011bc913…","status":"failed","error":"core restarted while this run was in flight…"}]
```

Neither is wrong. `refused` is the one worth watching live — it is the answer to
"why did my workflow not run".

| Symptom | Known cause |
| --- | --- |
| `503` from `/api/v1/workflows` | `NEXUSCORE_WORKFLOWS_ENABLED` not set on the Core in BASH-C |
| `invalid JSON body: expected {"trigger":…,"steps":[{"module_id":…,"action":…}]}` | A step named a `topic`. Steps name a module and a verb; see above. The decoder rejects unknown fields, so one wrong key fails the whole body and nothing is created — `GET /workflows` returning `[]` right after a POST is this |
| `{"error":"no run with that id"}` | `<id>` was pasted literally. Take the id from `GET /workflows/runs` |
| A step reports success against a stopped module | **[KB-34](KNOWN_BUGS.md#kb-34), open by decision.** A step with no `result_topic` is fire-and-forget and cannot mean more than "the request was sent". Do not "fix" it by making `result_topic` required — that removes four of five modules from every workflow |
| A step spends money without a cap | **[KB-33](KNOWN_BUGS.md#kb-33), open.** The workflow engine publishes without going through `rules.Engine`'s budget |
| Run stuck at `running` after a restart | §7 check 4 failed. That is the defect |

**Teardown for all of §8** — Ctrl+C the Core in BASH-C. Closing that window
takes its exported variables with it, which is the advantage of keeping the Core
in its own shell: there is nothing for §5 or §9 to inherit.

**Then delete what §8 stored, in BASH-B.** This is not tidiness. Everything above
lives in the *database*, so it survives the Ctrl+C and loads again in **§9**,
which uses the same one — and §8.2's heartbeat schedule keeps firing there once a
minute into a rule whose payload has no `content`, so §9's Core log fills with

```
notepadpp: dropping event …: write request: content is required
```

one line per surviving rule per minute, for as long as §9 runs. The events are
refused correctly ([KB-49](KNOWN_BUGS.md#kb-49) working); the cost is that §9's
log — the only place §9 reports anything — becomes unreadable. Running §8.1 or
§8.2 twice leaves *duplicate* rules, and the flood multiplies with them.

```bash
# BASH-B
psql -d "$NEXUSCORE_DATABASE_URL" -c "
DELETE FROM rules     WHERE name IN ('github opened -> notepadpp', 'heartbeat -> notepadpp');
DELETE FROM schedules WHERE name = 'heartbeat';
DELETE FROM workflows WHERE name = 'note then announce';"

psql -d "$NEXUSCORE_DATABASE_URL" -c 'SELECT count(*) AS rules FROM rules;
                                      SELECT count(*) AS schedules FROM schedules;'
```

Both counts should be `0` before you start §9. Workflow *runs* are left alone —
a run is a record of something that happened, and §7 reads them.

---

## 9 — The scenario, for real (B6)

**Terminals:** BASH-A for the preflight, BASH-C for the Core, BASH-B for the two
rules. Plus Notepad++, Obsidian, Discord and Telegram — the real ones.
**Leaves Core and four modules running, deliberately.**

Everything at once, and the only section whose last step cannot be a script.
[ORDER_OF_WORK.md B6](ORDER_OF_WORK.md) is done when **you type `foo` in a
Discord channel and the bot says `bar`, because of a note you saved in
Notepad++**.

That final step is irreducibly human, and not for the boring reason. The engine
ignores any message whose author is a bot (SCENARIO_SPEC §6) — a deliberate
guard against two Cores in one channel talking to each other for ever. So a
harness that sent the message as the bot would be exercising a path the design
switches off. Somebody has to type.

**Prerequisites:** §1 green, §4 green (both bots live), and a Windows host with
Notepad++ and Obsidian installed. Nothing from §5 or §8 still listening on 8080,
**and nothing §8 stored still in the database** — §8's teardown deletes it, and
if you skipped that, do it now. §8 and §9 share one PostgreSQL, so a rule or a
schedule left behind runs here too, and the first thing you will notice is §9's
log scrolling with events you did not cause.

### 9.1 Preflight

Everything *before* the human step is checkable in advance. Two of B6's four
traps are silent when you meet them live — the module starts, the bot connects,
and nothing arrives — and those two are the reason the preflight exists.

```bash
# BASH-A
. scripts/manual/credentials.sh
export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
export NEXUSCORE_NOTEPADPP_FOLDER_PATH="$HOME/NexusNotes"
export NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/ObsidianVault"
mkdir -p "$NEXUSCORE_NOTEPADPP_FOLDER_PATH" "$NEXUSCORE_OBSIDIAN_VAULT_PATH"

./scripts/manual/b6_preflight.sh
```

**`$HOME`, and `mkdir -p`, both on purpose.** In Git Bash `$HOME` is
`/c/Users/<your name>`, so the block above is correct when pasted verbatim —
which the version that said `/c/Users/you/…` was not, and it produced two `is
not a folder` failures that read like a defect. **Neither module creates its
folder**, and that is deliberate: a vault path with a typo in it would be
silently created empty, Obsidian would watch a folder nothing writes to, and B6
would appear to run while testing nothing. The refusal is what catches the typo,
so the `mkdir` is the operator's own visible line. Use your real vault instead
if you have one — the only requirement is that the two paths are different
folders.

It sends nothing and inserts nothing. The one thing it writes is a dot-prefixed
probe file in each folder, removed immediately, because "is this folder
writable" cannot be answered on Windows by looking.

| Trap | Symptom if you meet it live instead | Silent? |
| --- | --- | --- |
| Migrations not applied ([KB-16](KNOWN_BUGS.md#kb-16)) | Core starts cleanly, then the first write fails and blames whichever module wrote first | **yes** |
| Telegram privacy mode on | Group messages never arrive at all | **yes** |
| Discord Message Content intent off | The gateway closes with **4014** and the module fails to start, naming it. The module asks for the intent at identify, so it cannot run degraded — see [KB-57](KNOWN_BUGS.md#kb-57) for why the preflight used to claim otherwise, and fail a working bot | no |
| Both folder modules on one folder ([KB-9](KNOWN_BUGS.md#kb-9)) | The second module refuses to start, and says which one holds it | no |

**Expect** — a `PASS` line per check, then
`== b6_preflight: N passed, 0 failed — ready for B6 ==` and the exact command to
start Core.

- A missing prerequisite is a **refusal — exit 2**, not a failure.
- A **`SKIP` exits 1 and says "Not ready"**. B6 needs every check; a skipped one
  is not a passed one.

### 9.2 Start it

**Generate the secrets key exactly once, first:**

```bash
[ -f ~/.nexuscore-b6-key ] || openssl rand -base64 32 > ~/.nexuscore-b6-key
chmod 600 ~/.nexuscore-b6-key
```

**Never generate it inline in the start command.** Every restart would produce a
new key, and a new key cannot read anything the old one wrote: the bot tokens you
stored become unrecoverable and both chat modules fail to start with a decrypt
error that looks like a corrupt secrets file. There is no recovery — that is
KB-17, and it is by design. For a real deployment set it once and keep it where
you keep passwords.

Take the command the preflight printed. In outline, from BASH-C at the
repository root — `$EXE` keeps this one block for Windows and Linux alike:

```bash
# BASH-C
EXE="$(go env GOEXE)"; mkdir -p bin
for m in notepadpp obsidian discord telegram; do go build -o "bin/$m$EXE" "./modules/$m"; done
go build -o "bin/nexuscore$EXE" ./core/cmd/nexuscore

export NEXUSCORE_ADMIN_TOKEN='b6-token'
export NEXUSCORE_WEBHOOK_SECRET='b6-secret'
export NEXUSCORE_SECRETS_KEY="$(cat ~/.nexuscore-b6-key)"   # generated once, above
export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
export NEXUSCORE_RULES_ENABLED=true
export NEXUSCORE_SCENARIO_ENABLED=true
export NEXUSCORE_MODULES='notepadpp,obsidian,discord,telegram'
export NEXUSCORE_MODULE_NOTEPADPP_COMMAND="./bin/notepadpp$EXE"
export NEXUSCORE_MODULE_OBSIDIAN_COMMAND="./bin/obsidian$EXE"
export NEXUSCORE_MODULE_DISCORD_COMMAND="./bin/discord$EXE"
export NEXUSCORE_MODULE_TELEGRAM_COMMAND="./bin/telegram$EXE"
export NEXUSCORE_NOTEPADPP_FOLDER_PATH="$HOME/NexusNotes"
export NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/ObsidianVault"
"./bin/nexuscore$EXE"
```

**Expect `discord` and `telegram` to fail to start on this first run**, with

```
discord:  open gateway (…): websocket: close 4004: Authentication failed.
telegram: secret "telegram.bot_token" is not set; store the bot token in Core
          (PUT /api/v1/secrets/telegram.bot_token) before starting this module
```

That is not a defect and it is not §4 having lied to you. **The bot tokens go in
the secrets store, not the environment** ([SETUP.md](SETUP.md) §4). §4's
`NEXUSCORE_*_BOT_TOKEN` variables are read by the *harnesses*; a module under
Core reads its own credential from the secrets store and cannot see them. So the
same token has to be put in a second place, once, against the Core that is now
running — and it can only be done now, because storing a secret is an API call:

```bash
# BASH-B, with Core up. read -rs keeps the token out of your shell history.
read -rs -p 'Discord bot token: '  D; echo
read -rs -p 'Telegram bot token: ' T; echo
curl -s -X PUT -H "$AUTH" -H 'Content-Type: application/json' \
     -d "{\"value\":\"${D:?nothing was typed}\"}" "$B/api/v1/secrets/discord.bot_token"
curl -s -X PUT -H "$AUTH" -H 'Content-Type: application/json' \
     -d "{\"value\":\"${T:?nothing was typed}\"}" "$B/api/v1/secrets/telegram.bot_token"

curl -s -H "$AUTH" "$B/api/v1/secrets"                 # keys only, never values
curl -s -X POST -H "$AUTH" "$B/api/v1/modules/discord/start"
curl -s -X POST -H "$AUTH" "$B/api/v1/modules/telegram/start"
curl -s -H "$AUTH" "$B/api/v1/modules"                 # both now "running"
```

No restart is needed: `POST /api/v1/modules/{name}/start` retries a module that
failed, which is what that route is for. **A `4004` after storing the token means
the token is wrong**, not missing — Discord distinguishes the two and §4's
harness would have passed with a different one, since it reads the environment.

### 9.3 The two transfer rules

```bash
# BASH-B
export B='http://localhost:8080' AUTH='Authorization: Bearer b6-token'
curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
  "name":"a saved file is read","topic":"module.notepadpp.file_changed",
  "field":"op","equals":"created",
  "action":{"kind":"publish","topic":"module.notepadpp.read_request"}}' "$B/api/v1/rules"
curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
  "name":"what was read is written to the vault","topic":"module.notepadpp.read_result",
  "action":{"kind":"publish","topic":"module.obsidian.write_request"}}' "$B/api/v1/rules"
```

### 9.3a A file that was already in the folder

**By default a folder module announces nothing about files that were already
there when it started.** Not as `created`, not at all. Save a note, restart
Core, and that note is invisible to every rule until you touch it again — which
is why deleting the file and saving it afresh appears to "fix" the module, and
why the first rule above never fires for it.

That is deliberate, and `folderkit.WalkExisting` says why: *"A census is not a
creation, and calling it one would make every rule written for 'a new file
appeared' fire for the entire folder on every restart"* — which, wired to the
second rule, means rewriting every note into the vault on every boot.

**The quick answer is to make the save a creation:**

```bash
# BASH-B
rm -f "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:?}/bot rules.txt"    # then save it again
```

**The real answer needs two things, and one alone does nothing.** First the
module has to be asked for a census, which is off by default:

```bash
# BASH-C, added to §9.2's block, before starting Core
export NEXUSCORE_NOTEPADPP_ANNOUNCE_EXISTING=1
```

It publishes one `file_changed` per file already present, with `op: existing`,
at every Start — `notepadpp: announcing N file(s) already present as op=existing`
in the log. For a renamed instance the variable is
`NEXUSCORE_<ID>_ANNOUNCE_EXISTING`.

Then a rule that matches that op, because the first rule does not:

```bash
# BASH-B — scenario-test.sh step 12 is this same rule
curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
  "name":"a note already present is read at boot","topic":"module.notepadpp.file_changed",
  "field":"op","equals":"existing",
  "action":{"kind":"publish","topic":"module.notepadpp.read_request"}}' "$B/api/v1/rules"
```

**Order matters and is easy to get wrong.** The census is published inside the
module's Start. §9 runs on PostgreSQL, where Core loads its rules *before* it
starts modules — so create the rule, then **restart Core**, and the census
arrives to a rule that is already waiting. Create the rule against a Core that
is already running and nothing happens: the census fired minutes ago. If you do
not want to restart everything, restart just the module:

```bash
# BASH-B
curl -s -o /dev/null -X POST -H "$AUTH" "$B/api/v1/modules/notepadpp/stop"
sleep 2
curl -s -X POST -H "$AUTH" "$B/api/v1/modules/notepadpp/start"
sleep 3
curl -s -H "$AUTH" "$B/api/v1/events?limit=20" | grep -o 'module.notepadpp.read_result' | wc -l
```

**Verified end to end**: with the variable unset, a file already in the folder
produced no event and never reached the vault; with it set and the rule in place
before the restart, the census fired, the read followed, and the file arrived in
the vault with its bytes.

**Turn it off again when §9 is done.** Every restart re-reads every file in the
folder and rewrites all of them into the vault — fine for B6's two notes, a
thousand writes a boot for a real folder:

```bash
psql -d "$NEXUSCORE_DATABASE_URL" -c \
  "DELETE FROM rules WHERE name = 'a note already present is read at boot';"
```

### 9.3a Watching it, without the dashboard

§9 has no browser in it, and every check below otherwise asks you to look at
Notepad++, Obsidian or Discord. **Open a fourth terminal and watch the bus
instead** — this is the dashboard's event panel, in a shell, and it is the one
view that shows the whole chain rather than its endpoints:

```bash
# BASH-D
export B='http://localhost:8080' AUTH='Authorization: Bearer b6-token'
curl -sN -H "$AUTH" "$B/api/v1/events/stream"
```

It prints `: ok` immediately — that is the stream opening, and a Core that
prints nothing there is not connected ([KB-54](KNOWN_BUGS.md#kb-54)). Then one
`data:` line per event as it happens. For only the topics B6 is about:

```bash
# BASH-D
curl -sN -H "$AUTH" "$B/api/v1/events/stream" \
  | grep --line-buffered -o '"topic":"[^"]*"' | uniq
```

`--line-buffered` matters: without it `grep` holds its output in a 4 KiB buffer
and the stream looks dead for minutes at a time.

**The chain B6 is testing, in the order it should appear.** Saving the note
produces `module.notepadpp.file_changed`; rule 1 turns that into
`module.notepadpp.read_request`; the module answers `module.notepadpp.read_result`;
rule 2 turns *that* into `module.obsidian.write_request`, and the scenario engine
reads the same `read_result` to load the scenario. Five topics, one save. Seeing
which one is missing is the difference between "B6 does not work" and a named
failure — and none of it is visible in the folders.

### 9.4 The note, and the human step

Save this in the Notepad++ folder as `bot rules.txt`. **Save it fresh.** If a
file of that name is already there from an earlier attempt, delete it first —
a file that was already in the folder when the module started is announced by
nothing at all, and §9.3a is the whole story:

```bash
# BASH-B — make the save a creation, whatever happened before
rm -f "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:?}/bot rules.txt"
```

```
# bot rules

input "foo"
output "bar"

require "quote"
store "quotes"
```

Then check, in this order. Steps 1 and 5 are commands — run them from BASH-B:

```bash
# BASH-B — step 1: the scenario loaded, sourced from the note
curl -s -H "$AUTH" "$B/api/v1/scenarios"
```

1. That lists the scenario, with `"source":"notepadpp:bot rules.txt"`. An empty
   `[]` means the chain in §9.3a stopped somewhere; the stream says where.
2. The same note appears in the Obsidian vault — that is B1's transfer.
3. **Type `foo` in the Discord channel.** The bot answers `bar`.
4. Type something containing `quote`. The note in Notepad++ gains a line:
   `  { …what you typed… }`. That is B5.

```bash
# BASH-B — step 5: the replies and captures, counted
curl -s -H "$AUTH" "$B/api/v1/scenarios/stats"
```

**Do not paste steps 1–4 as a block.** They are prose, and the backticks in a
rendered list are markdown, not shell — pasted into bash, a backtick is command
substitution, so the line runs the `curl` and then tries to execute its output
as a command (`bash: []: command not found`). The two fenced blocks above are
the runnable halves; that is the only reason they are fenced separately.

**Expect the note to grow.** B5 appends every capture back into it, one `{ … }`
line per matched message. That is the feature, not a leak.

**Reading a failure**

| Symptom | Known cause |
| --- | --- |
| The note never appears in `/api/v1/scenarios` | The first transfer rule is missing, or the save produced an `op` it does not match. Watch `/api/v1/events` for what actually arrived: `modified` is Notepad++'s delete-and-rewrite save setting. **No event at all means the file was already in the folder when the module started** — §9.3a, and the quickest answer is to delete it and save again |
| Scenario loaded, bot silent | Message Content intent (§4.3), or the bot is not in that channel. `/api/v1/scenarios/stats` shows whether a reply was refused by the engine's own limit |
| Bot answers in Discord but not Telegram | Privacy mode (§4.4) |
| Capture stored but the note gains no line | The note was deleted or renamed. The append is refused with `cannot append to …` in the log — **[KB-53](KNOWN_BUGS.md#kb-53)**: nothing unloads a scenario when its note goes away, so it keeps matching |
| The note grows every second | Two folder modules on one folder, or the write guard is not suppressing. The preflight's KB-9 check should have caught the first |
| One module failed to start | The log names the reason per module. A folder claim conflict says which module holds the folder and where the marker is |

### 9.5 Every door, in and out, and how to know it worked

**Doors 1 and 2 below have been run end to end** against a real Core with both
folder modules — the file arrived in the vault with its bytes and all four
topics appeared. Doors 3 and 4 need the live bots, which is the half only you
can run.

§9.4 proves one path — a note becomes a scenario and a bot answers. **This
proves each door on its own**, so that when the chain fails you know which half
is broken instead of which section is. Run it in BASH-B with the §9.3a stream
open in BASH-D.

**The doors.** Everything in this system arrives on a topic and leaves on a
topic; there is no other way in or out. That table *is* the test plan:

| Door | Arrives as | Leaves as | Payload |
| --- | --- | --- | --- |
| Notepad++ folder | `module.notepadpp.file_changed` | `module.notepadpp.write_request` | `{"path","op","size","hash"}` in, `{"path","content","append"}` out |
| Obsidian vault | `module.obsidian.note_changed` | `module.obsidian.write_request` | as above |
| Either folder, on demand | `module.<id>.read_result` | `module.<id>.read_request` | `{"path"}` out, `{"path","content","event_id"}` back |
| Discord | `module.discord.message_received` | `module.discord.send_request` | `{"channel_id","content","author_bot",…}` in, `{"channel_id","content"}` out |
| Telegram | `module.telegram.message_received` | `module.telegram.send_request` | `{"chat_id","content",…}` in, `{"chat_id","text"}` out |
| HTTP | `webhook.<source>` | — | whatever you signed and sent |
| AI | `module.ai.completion_result` | `module.ai.completion_request` | §8 and `modules/ai/README.md` |

**One technique makes all of it testable from a shell.** There is no HTTP route
that publishes an arbitrary topic — deliberately, [SETUP.md](SETUP.md) §3 — but
`POST /api/v1/webhooks/{source}` publishes `webhook.<source>`, and a rule
forwards a payload *unchanged*. So a webhook whose body is already a module's
request payload, plus a one-line rule, is a way to drive any outbound door by
hand. Set that up once:

**First, give BASH-B everything it needs — it inherits nothing.** §9.2's paths
were exported in BASH-C and §4's ids in BASH-A; neither reaches this window
(§0.2 rule 1), and an empty path variable is not an error you will see, it is a
write to the filesystem root. Set them here, and let the shell refuse if one is
still blank:

```bash
# BASH-B
export B='http://localhost:8080' AUTH='Authorization: Bearer b6-token'
export NEXUSCORE_NOTEPADPP_FOLDER_PATH="$HOME/NexusNotes"
export NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/ObsidianVault"
. scripts/manual/credentials.sh          # brings the two chat ids with it

: "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:?set it to the folder Core is watching}"
: "${NEXUSCORE_OBSIDIAN_VAULT_PATH:?set it to the vault Core is watching}"
ls -d "$NEXUSCORE_NOTEPADPP_FOLDER_PATH" "$NEXUSCORE_OBSIDIAN_VAULT_PATH"
```

**Both paths must be the same ones BASH-C started Core with.** A second folder
with the same name somewhere else will pass the `ls` and fail every door after
it, silently, because nothing is watching it.

```bash
# BASH-B. One rule per outbound door under test.
sign() { printf '%s' "$1" | openssl dgst -sha256 -hmac 'b6-secret' -hex | sed 's/^.*= //'; }
post() { curl -s -X POST -H "$AUTH" -H "X-NexusCore-Signature: $(sign "$2")" \
              -H 'Content-Type: application/json' -d "$2" "$B/api/v1/webhooks/$1"; echo; }

for d in npp-write obs-write npp-read dm tg; do
  case $d in
    npp-write) t=module.notepadpp.write_request ;;
    obs-write) t=module.obsidian.write_request  ;;
    npp-read)  t=module.notepadpp.read_request  ;;
    dm)        t=module.discord.send_request    ;;
    tg)        t=module.telegram.send_request   ;;
  esac
  curl -s -H "$AUTH" -X POST -H 'Content-Type: application/json' \
    -d "{\"name\":\"door $d\",\"topic\":\"webhook.$d\",
         \"action\":{\"kind\":\"publish\",\"topic\":\"$t\"}}" "$B/api/v1/rules" > /dev/null
done
curl -s -H "$AUTH" "$B/api/v1/rules" | grep -o '"name":"door ' | wc -l   # want: 5
```

**`grep -o … | wc -l`, not `grep -c`.** The API answers with the whole list on
one line, and `grep -c` counts *matching lines* — it prints `1` for five rules
and `1` for one. Every count in this section is written that way for that
reason; it is the same mistake as trusting an exit code, one layer down.

**Door 1 — write into the Notepad++ folder, and read it back.** The write is
outbound, the `file_changed` is inbound, and the read round-trip proves both
halves of the module rather than just its ears:

```bash
# BASH-B
post npp-write '{"path":"door-1.txt","content":"written by a webhook\n"}'
sleep 1
cat "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:?}/door-1.txt"  # the file, on disk
post npp-read  '{"path":"door-1.txt"}'
sleep 1
curl -s -H "$AUTH" "$B/api/v1/events?limit=20" | grep -o 'module.notepadpp.read_result' | wc -l
```

**Worked** when the `cat` prints `written by a webhook` and the count is `1`.
The `read_result` carries the file's *content*; `file_changed` carries only a
hash, which is the distinction §9.3's two rules exist to bridge and the single
most common reason a chain "runs" and writes empty files.

**Door 2 — the folder transfer, which is B1 itself.** Save a file by hand, in
the editor or from the shell, and watch it arrive in the vault:

```bash
# BASH-B
rm -f "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:?}/door-2.txt"   # so the save is a *creation*
printf 'from the folder to the vault\n' > "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:?}/door-2.txt"
sleep 2
ls "${NEXUSCORE_OBSIDIAN_VAULT_PATH:?}"                 # door-2.txt should be here
curl -s -H "$AUTH" "$B/api/v1/events?limit=20" | grep -o 'module\.[a-z]*\.[a-z_]*' | sort -u
```

**Worked** when `door-2.txt` is in the vault, its contents are the line you
wrote, and the topic list contains all four of

```
module.notepadpp.file_changed
module.notepadpp.read_request
module.notepadpp.read_result
module.obsidian.write_request
```

in that order of causation. A missing one names the broken link exactly: no
`read_request` means §9.3's first rule did not match — check the `op`, because a
Notepad++ save that rewrites the file reports `modified`, not `created` — and no
`module.obsidian.write_request` means the second rule did not. Note it is
*obsidian's* write topic that proves the transfer; `module.notepadpp.write_request`
in the list is door 1's own doing, not this.

**Door 3 — Discord and Telegram, outbound.** This is the half a script can
reach; it needs no human and proves the bot, the token and the channel id
together:

```bash
# BASH-B — put your own ids in these two variables first
CHAN="$NEXUSCORE_DISCORD_TEST_CHANNEL_ID"
CHAT="$NEXUSCORE_TELEGRAM_TEST_CHAT_ID"
post dm "{\"channel_id\":\"${CHAN:?set it, or take it from credentials.sh}\",\"content\":\"door 3: from NexusCore\"}"
post tg "{\"chat_id\":${CHAT:?set it too},\"text\":\"door 3: from NexusCore\"}"
```

**Worked** when both messages are *in the client*, by eye. Nothing else proves
it: `send_request` on the bus means the request was published, not delivered —
[KB-34](KNOWN_BUGS.md#kb-34) — so the event store cannot answer this one and the
module log is the next best witness.

**Door 4 — Discord and Telegram, inbound.** No shell can do this half. The
scenario engine ignores any message whose author is a bot
([SCENARIO_SPEC](SCENARIO_SPEC.md) §6), so a message sent by your own bot is
discarded by design and proves nothing. **Type it yourself**, then:

```bash
# BASH-B
curl -s -H "$AUTH" "$B/api/v1/events?limit=20" | grep -o '"topic":"module\.[a-z]*\.message_received"' | sort -u
```

**Worked** when your typed message is on the bus as `message_received`. If it is
not, the inbound half never started: for Discord that is the Message Content
intent (§4.3) or the bot not being in that channel, and it would have shown as a
`4014` at Start, not as silence.

**Then §9.4's human step is the only thing left**, and by now every part of it
has been proved separately — so if `foo` does not come back as `bar`, the
scenario is the only thing it can be, and `/api/v1/scenarios/stats` says whether
the engine refused the reply.

**Teardown for §9.5 — delete the five rules.** They are stored, so they outlive
the Core, and a `webhook.dm` rule left behind will forward anything to your
Discord channel:

```bash
# BASH-B
psql -d "$NEXUSCORE_DATABASE_URL" -c "DELETE FROM rules WHERE name LIKE 'door %';"
psql -d "$NEXUSCORE_DATABASE_URL" -c "SELECT count(*) AS doors_left FROM rules WHERE name LIKE 'door %';"
```

**Why this is not a script.** Doors 3 and 4 end in a human looking at a chat
client, and a `b6_doors.sh` that skipped them would report a green exit code
having tested the half that was never in doubt — §0.2 rule 4. The blocks above
are the runnable part; the eyes are the point.

**Teardown.** Ctrl+C the Core in BASH-C — that stops the four modules with it
through the job object (KB-7, verified by §3). Then confirm:

```powershell
Get-Process nexuscore,notepadpp,obsidian,discord,telegram -ErrorAction SilentlyContinue
```

**Anything still listed is a KB-7 regression**, and §3 is the section that
proves it. The folder claim markers (`.nexuscore-folder-owner`) are removed on a
clean stop and reclaimed automatically on the next start if they are not — you
never need to delete one by hand.

---

## Results on record

| § | Run | Host | Outcome |
| --- | --- | --- | --- |
| 4 | 2026-08-03 | Windows, `autotest.sh` under Git Bash | **PASS, live.** All three live halves contacted the real service. Discord: Gateway open with the Message Content intent enabled in the portal, message delivered to the channel. Telegram: polling healthy, message delivered to the chat. AI: local Ollama `llama3.2:latest` at `http://localhost:11434/v1` answered. Both messages were confirmed by eye in the client, which is the half `live send:` cannot report. |
| 4 | 2026-08-07 | Windows, Git Bash, one harness at a time (§4.2) | **PASS, live, all three.** Discord: `live: Gateway open, HealthCheck healthy`, `live send:` to channel 1533744649825550349. Telegram: `live: polling`, `live send:` to chat 653256234. AI: local Ollama `llama3.2:latest` answered `"NexusCore aicheck OK"`, and the injected-500 path returned a failed result with the key redacted. **Both bots delivered their messages to the channel and the chat, confirmed by eye** — the half no exit code covers, and what puts this section on record. The `no-token` and `bogus-token` halves passed too, so secret scope and clean failure are now exercised against real credentials. The run also found a defect in **this file**: 4.3's diagnostic was written in PowerShell, which cannot see tokens `credentials.sh` exports into bash, so it returned two `401`s against a token that was working in the same session. 4.3 is now bash-first with that trap named. |
| 5 | 2026-08-03 | Windows, Chrome, `web/mock/server.js` | **PASS, 9 of 9.** Including the two that matter most: killing the mock produced "unreachable" rather than a silent freeze, and restarting it re-established the stream. Empty states pass under `NEXUSCORE_MOCK_EMPTY=1` — the panels explain themselves rather than showing empty boxes. Check 2 was recorded as a failure and was not one; the checklist was wrong, see [KB-42](KNOWN_BUGS.md#kb-42). No component defect was found. |
| 5 | 2026-08-07 | Windows, browser, mock **and** a real Core | **PASS, 14 of 14 against the mock, and Part B against a real Core.** One defect, and it was Part B's whole purpose: the event-stream badge sat at `connecting…` against a Core that was connected and streaming correctly. That is [KB-54](KNOWN_BUGS.md#kb-54) — the Core wrote no body byte until the first event, so Vite's proxy held the response headers. Second drift between the mock and the Core after KB-43, found the second time anyone pointed the dashboard at a real Core. Fixed in `sse.go`; `defectcheck` now asserts it. |
| 6 | 2026-08-07 | Windows, Git Bash, Docker Desktop, postgres:16 | **BLOCKED at setup, no replication observed.** The offline half passed — all four refusals (`decision`, `refuses-role`, `refuses-store`, `refuses-peer`). The live half failed with `database A: module_records has no sync_scope column`, because §6 had been rewritten back to a pre-[KB-44](KNOWN_BUGS.md#kb-44) form whose host `psql … -f` applied no migrations at all. [KB-55](KNOWN_BUGS.md#kb-55). The section has been restored; **replication itself is still unobserved** and §6 needs a rerun. |
| 8 | 2026-08-07 | Windows, Git Bash, PostgreSQL | **PARTIAL — four document defects, no Core defect.** 8.1: the rule was created over the API and listed back; the webhook was refused `{"error":"unauthorized"}` because the section's `curl` omitted the admin token that [KB-12](KNOWN_BUGS.md#kb-12) requires, so *the rule was never seen to fire*. 8.2: the Core booted with `schedules=0` — the `INSERT` had gone into an interactive `psql` ([KB-55](KNOWN_BUGS.md#kb-55)), so nothing was scheduled. 8.3: same cause. 8.4: the documented workflow body names a `topic` per step where the API wants `module_id`+`action`, so it was refused and nothing was created — [KB-56](KNOWN_BUGS.md#kb-56). All four are fixed, and 8.1 and 8.4 have since been **replayed against a real Core**: the rule fires on a signed webhook (`budget` reads `actions:1`) and the workflow runs to `done` with both request topics published. **8.2 and 8.3 still need PostgreSQL and a rerun**; nothing has yet observed a schedule firing or a task row. |

| 9 | 2026-08-08 | Windows, Git Bash, PostgreSQL, live bots | **BLOCKED, no scenario reached.** Core, Notepad++ and Obsidian all started and claimed their folders. `discord` and `telegram` did not: §9.2 never said to put the bot tokens in the *secrets store*, so one was missing and one was stale — [KB-59](KNOWN_BUGS.md#kb-59). §8's rules, schedule and workflow were still in the shared database and filled the log with three correctly-refused writes a minute, which is the only output §9 has. §9.4's two check commands were inline in prose and ran as command substitution when pasted. All three fixed, plus a new §9.3a for watching the run from a terminal; **the human step has still never been reached** and §9 needs a full rerun. |

**Five of the nine have passed.** §1, §2 and §3 were run on 2026-07-31 and
2026-08-02 (see the *Verified by* column in [KNOWN_BUGS.md](KNOWN_BUGS.md) for
KB-16, KB-32 and KB-7), and §4 and §5 are green above. **§6 and §8 have been
attempted and not completed** — both were stopped by defects in this file rather
than in Core, both are fixed, and neither has observed the thing it exists to
observe: no row has been seen to replicate, and no stored rule or schedule has
been seen to fire against a running Core. **§9 has now been attempted and was
blocked before its first check**; §7 has never been run at all.

**Three sections' worth of failure came from two document defects.** That is the
argument for rerunning §6 and §8 before trusting either — a section that fails
in its setup has tested nothing, and reads exactly like a section that tested
something and found it broken.

**What §4 still does not cover, after that run.**

- **The inbound half of Discord and Telegram.** Both harnesses open a
  connection, report health, and send. Neither waits for a message to arrive,
  so `onMessage` and the Telegram polling handler have never been observed
  turning a real inbound message into a bus event. That is a gap in the
  harness, not in the credentials — see `ROADMAP.md`. **§9 closes it**, because
  the scenario only works if an inbound message becomes an event.
- **`NEXUSCORE_DISCORD_INBOUND=false`.** The send-only path is covered by unit
  tests in `modules/discord`, not by a live run. The run on record used the
  default, with the privileged intent enabled.
- **A paid AI provider.** Ollama is free and local, so nothing about billing,
  rate limits, or a provider's error shapes was exercised. KB-28 stays open on
  reasoning alone.

**§5 note — the mock's heartbeat ignores module status.** Stopping `echo` in the
rail does not stop `module.echo.tick` arriving every five seconds, because
`web/mock/server.js` publishes it from an unconditional `setInterval` that never
consults the module map. The rail and the stream are both behaving correctly;
the mock is the thing being inconsistent. Do not read it as a start/stop
failure.

---

## Cleanup — what is obsolete, checked rather than assumed

> **Done — 2026-08-08.** All five steps were run; the files are gone and
> `DOC_CLEANUP_PLAN.md` is in `docs/history/`. Steps 2 and 4 are **not**
> idempotent (`git rm --cached` and `git mv` both fail on a path that is already
> gone), so do not run this block again. It is kept because the table under it
> is the evidence that each file was dead — which is the part worth having if
> anybody ever wonders where they went.
>
> The `./autotest.sh` at the end of the block failed twice on that run, and
> **neither failure came from this cleanup**: both were `NEXUSCORE_*` variables
> still exported in the window (§0.2 rule 3), one from §9.2 and two from §6.
> [KB-60](KNOWN_BUGS.md#kb-60) has the proof and the fix.

Run this once, from the repository root, in **BASH-A**. Every line below was
verified before it went in; the reasoning is under the block.

```bash
# 1. (The stale git lock, if a git command was interrupted, is cleared by the
#     block at the top of this file.)

# 2. Untrack seven files that are committed, gitignored, and dead.
#    .gitignore does not untrack; git rm --cached does. Files stay on disk.
git rm --cached -q \
  core/cmd/schedulercheck/main.go.7180201889864981545 \
  core/internal/rules/engine_test.go.2074424045975247909 \
  core/internal/sync/manager.go.6350934098874004579 \
  core/internal/sync/manager_test.go.4541697262787734592 \
  modules/discord/module.go.2818951641180475179 \
  modules/discord/discord \
  tmp-watch/mail.txt

# 3. Remove them, and every build artifact, from disk.
rm -f  core/cmd/schedulercheck/main.go.[0-9]* \
       core/internal/rules/engine_test.go.[0-9]* \
       core/internal/sync/manager*.go.[0-9]* \
       modules/discord/module.go.[0-9]*
rm -rf tmp-watch/
rm -f  nexuscore defectcheck notepadpp                    # ~37 MB of built binaries
find . -name '*-go-tmp-umask' -not -path './web/node_modules/*' -delete
rm -f  web/vite.config.js.timestamp-*.mjs
rm -f  modules/discord/discord

# 4. Archive the completed cleanup plan rather than deleting it (see below).
git mv DOC_CLEANUP_PLAN.md docs/history/DOC_CLEANUP_PLAN.md

# 5. Undo the package-lock an npm install rewrote.
git checkout -- web/package-lock.json

./autotest.sh   # nothing above is referenced by any code path
```

**Why each is obsolete, and how that was established.**

| Removed | Evidence it is dead |
| --- | --- |
| Five `*.go.<digits>` files (2,586 lines) | Go's failed-atomic-write leftovers. Diffed against their live siblings: every line unique to the stale copy is a **superseded** version, nothing lost. The discord one still contains `const moduleID = "discord"` — the compile-time constant **KB-45 removed** — so a grep for `moduleID` returns the defect as if it were live code. That is the active harm, not the disk space. |
| `tmp-watch/mail.txt` | `grep -rn tmp-watch` over `*.go` and `*.sh` returns **nothing**. Named only in docs, and only as junk to remove. |
| `modules/discord/discord`, nine `*-go-tmp-umask` | Build output and Go's umask probes. Regenerated by `go build`. |
| `nexuscore`, `defectcheck`, `notepadpp` at the root | `go build` with no `-o` drops the binary in the working directory. ~37 MB, gitignored, rebuilt by `autotest.sh`. |
| `web/vite.config.js.timestamp-*.mjs` | vite writes these beside the config and removes them after; a build interrupted by a filesystem it cannot delete on leaves them. |

**What was checked and is *not* obsolete — do not add these to the command.**

| Kept | Why |
| --- | --- |
| `smoke-test.sh` | Referenced by `autotest.sh` and fifteen documents. Still a step in the suite. |
| `docs/history/*` | Cited **by bare filename** in `KNOWN_BUGS.md`'s *Where these came from* table — `AUDIT.md`, `PLAN_BDEFGH_MERGE.md`, `PLAN_I_MERGE.md`. A grep for the *path* finds nothing and would have said "unreferenced"; a grep for the *names* finds the provenance of two dozen register entries. |
| `web/dist/` | Already gitignored (`web/.gitignore:2`) and untracked. Nothing to do. |
| `deploy/credentials.env` | The template `credentials.sh --check` writes. Gitignored, and you are meant to fill it in for §4. |
| `DOC_CLEANUP_PLAN.md` | **Moved, not deleted.** Its four parts are done and independently verified — `TESTING.md` really is 1,633 → 568 lines, `FIXING.md` no longer contradicts itself, `SETUP.md` gained the multi-instance section. But its own last checkbox is unticked, and it holds two *"I measured and my assumption was wrong"* findings about `ROADMAP.md` that exist nowhere else. Those are now quoted at the top of `ROADMAP.md`, which is where the wrong assumption would be made; the file goes to `history/`, which its own rules name as the destination for anything superseded. |

## What could not be done from a Claude session, and must be done here

Everything in this list was written, reasoned about and — where anything at all
could be exercised — checked against stubs. **None of it has met the real
thing.** It is here rather than in a commit message because a blocked session's
honest output is the work plus an explicit statement of what is unverified
([FIXING.md](FIXING.md) §4), and because this is the list somebody works
through.

Ordered by what blocks the most.

| # | What | Why it could not be done | Who unblocks it | Section |
| --- | --- | --- | --- | --- |
| 2 | **`git checkout -- web/package-lock.json`** | An `npm install` chasing the web build rewrote it; the sandbox cannot delete on the mounted folder | you, one command | — |
| 3 | **§9 — B6 itself.** No live run of the scenario has ever happened | Needs a Windows host, two bot tokens, PostgreSQL and the real editors — all phase 0 | you | [§9](#9--the-scenario-for-real-b6) |
| 4 | **`scripts/manual/b6_preflight.sh` against real services.** Its refusals, version and migration checks, folder checks and both API parsers were exercised against stubs reproducing the documented response shapes — including Discord `flags` with bit 18, bit 19 and neither | No PostgreSQL, no Discord, no Telegram | you | [§9.1](#91-preflight) |
| 5 | **§3 — Windows job objects (KB-7).** The one path with no automated coverage anywhere | Linux sandbox. WSL does not count: it runs the Unix path | you, a Windows box | [§3](#3--windows-process-reaping) |
| 6 | **§6 and §7** — replication and restart recovery | Need PostgreSQL, and §6 needs two | you | [§6](#6--two-node-replication), [§7](#7--restart-and-crash-recovery) |
| 7 | **§8.1 and §8.4 as rewritten.** The rule and workflow walkthroughs now use the HTTP API instead of raw SQL. The routes are exercised by `scenario-test.sh`; **these exact `curl` invocations are not** | Needs a Core on Postgres | you | [§8](#8--driving-the-stored-components-by-hand) |
| 8 | **§5 — every dashboard component.** `npm run build` cannot run in the sandbox either: `npm install` fixes rollup's per-platform binary, and then vite fails emptying `dist/` because the sandbox cannot delete on the mounted folder. Expected to pass on Windows; it is `autotest.sh` step 19's only red line | No browser, no DOM in `node --test` | you | [§5](#5--the-dashboard-in-a-browser) |
| 9 | **B4's dashboard panel.** Deliberately not built: rules, workflows and scenarios all have full APIs and no panel, and writing UI that cannot be rendered or tested is the confident-wrong-fix case | Same as 7 | you, or a session with a browser | `ORDER_OF_WORK.md` B4 |
| 10 | **[KB-53](KNOWN_BUGS.md#kb-53)** — a deleted note keeps answering. Registered, not fixed; the harm B5 could have caused is closed | In scope but out of the block's scope; it is a design change, not a bug fix | anyone, ~15 lines | [§9.4](#94-the-note-and-the-human-step) |
| 11 | **A module instance named exactly `api`** would collide with `scenario.APISource`'s prefix and its captures would silently never write back | Needs a naming rule in Core for a scenario-package reason | anyone, if it ever matters | — |
| 12 | **The 4x capture multiplication seen on Windows.** A 2026-08-07 run produced 8 capture lines where 2 were expected. Step 12 tolerating a Core that did not die is proven and fixed, and it put steps 13-15 in a two-watchers-on-one-folder state (KB-9) — but that it produces *exactly* 4 is **not explained**. Step 15 now prints the loaded-scenario count, the engine stats and whether the old Core is still up, so the next Windows run names the cause | Cannot reproduce on Linux | you, next Windows run | [§9](#9--the-scenario-for-real-b6) |
| 13 | **The spaced/reordered reply payload seen on Windows.** `{"text": "bar", "content": "bar", …}` — Go's `json.Marshal` on a map emits sorted keys and no spaces, so that string did not come from the engine's reply path. The assertion is now whitespace-tolerant and prints how many `send_request` events it saw, which is the missing datum | Cannot reproduce on Linux | you, next Windows run | [§9](#9--the-scenario-for-real-b6) |

**Nothing in this list is marked done anywhere.** If you find a document that
claims otherwise, that document is wrong and this table is right.

## When you have run these

**In order. The first two are the ones that decay if you leave them.**

**1. Write down what you ran, while you still remember it.** A row in *Results
on record* above: section, date, host, and what actually happened. "Windows 11,
2026-08-05" ages honestly; "verified" does not. Record a section that failed in
its *setup* as blocked, not as a failure — §6 and §8 above are the worked
example, and the difference matters, because a section that never started has
tested nothing and reads exactly like one that tested something and found it
broken.

**2. Update *Verified by* in [KNOWN_BUGS.md](KNOWN_BUGS.md)** for anything a run
closed — `manual: scripts/manual/<file>` naming the file, never `defectcheck`
for something `defectcheck` cannot reach. An entry claiming a check that does
not exist is worse than one honestly marked unverified;
[FIXING.md](FIXING.md) §4 is the rule.

**3. Anything a run found, fix as a defect with a check, not as a note.** Three
of the last six entries in the register were found here and were defects in
*this file* rather than in Core. That is the normal outcome, not a strange one:
these sections are the only part of the system nothing else executes. If the
finding is in a document, ask what could have caught it — KB-56's answer was
forty lines in `defectcheck` that post the documents' own JSON bodies to a real
server, and it would have caught the defect the day it was written.

**4. Re-run `./autotest.sh`.** Twenty steps, and step 17 is `defectcheck`, which
is where any check added in step 3 now lives. A manual run that ends without the
automated suite passing has moved the problem rather than closed it.

**5. Then, and only then, [ORDER_OF_WORK.md](ORDER_OF_WORK.md).** That file is
what happens next; this one is what has to be true first. B6 (§9) is its last
item, and §9 is the last section here for the same reason — it is the only one
whose final step is a person looking at a screen.

**What "done with the manual tests" actually means.** Not that every section
passed once. It means every section has a row above with a date and a host, and
every row's outcome is either a pass or an entry in the register saying why not.
Six of the nine have been run at least once. **§7 and §9 have never been run at
all**, and §6 and §8 have never completed — those four are the whole remaining
gap, and no automated run can close any of them.
