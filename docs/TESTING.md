# TESTING — the automated suite

What `./autotest.sh` runs, what it skips, and what a green run still does not
prove. Anything a script cannot reach is [MANUAL_TESTS.md](MANUAL_TESTS.md).

**Run it from the repository root.** `defectcheck` opens source files by relative
path and reports a missing file as a regression from anywhere else.

```bash
./autotest.sh          # 22 steps; exit 0 only if all of them pass
```

Needs Go 1.22+. `curl` and `openssl` are needed only for step 18, `npm` only for
step 19, and a Windows host with `powershell` only for step 22; all three steps
skip themselves when what they need is absent.

## The 22 steps

| # | Step | Skips when |
| --- | --- | --- |
| 1 | `gofmt` | — |
| 2 | `go vet` | — |
| 3 | `go build` — host, `GOOS=linux`, `GOOS=windows` | — |
| 4 | `go test` — every package | pgstore tests, without `NEXUSCORE_DATABASE_URL` — or when it names an address nothing answers at ([KB-62](KNOWN_BUGS.md#kb-62)) |
| 5 | `pingcheck` — the gRPC loop end to end | — |
| 6 | `discordcheck` | live half, without `NEXUSCORE_DISCORD_BOT_TOKEN` |
| 7 | `telegramcheck` | live half, without `NEXUSCORE_TELEGRAM_BOT_TOKEN` |
| 8 | `aicheck` | live half, without `NEXUSCORE_AI_TEST_*` |
| 9 | `obsidiancheck` | — |
| 10 | `notepadppcheck` | — |
| 11 | `rulescheck` | — |
| 12 | `schedulercheck` | — |
| 13 | `taskcheck` | — |
| 14 | `clustercheck` | — |
| 15 | `synccheck` | two-node half, without `NEXUSCORE_SYNC_TEST_DB_A`/`_B` |
| 16 | `workflowcheck` | — |
| 17 | `defectcheck` — the register, executed | 9 entries declared NOT CHECKED, each with its reason |
| 18 | `smoke-test.sh` — 26 assertions over HTTP | without `curl` or `openssl` |
| 19 | web — `node --test`, then `vite build` | without `npm` |
| 20 | `scenario-test.sh` — the system as a whole, 42 checks | — |
| 21 | `onecheck` — one binary, shipping configuration, end to end | — |
| 22 | `windows_test.ps1` — KB-7's job object on a real Windows host | off Windows, or without `powershell` |

**Step 21 is the only one that runs what ships.** Every other step configures
its way around the part it is testing — a Core binary in a temp directory, a
`NEXUSCORE_MODULE_*_COMMAND` pointing at it, a Vite dev server for the
dashboard. All twenty can pass while the single executable an operator unzips
does not start. `onecheck` boots that binary with a settings file, asserts a
note already on disk becomes a bot reply, and leaves the Core log in
`test-logs/`.

**Step 22 is the only one that is platform-specific.** Windows has no SIGTERM,
so `taskkill /F`, closing the console and ending the task from Task Manager are
the ordinary ways Core dies there, and none of them runs any Go code on the way
out — only the kernel-enforced job object can stop a module being orphaned. It
was a manual script until it went stale unnoticed and spent an unknown period
proving nothing ([KB-63](FIXED_BUGS.md#kb-63)); running it in the suite is what
stops that twice.

**Each check's detail is in its own package doc**, next to the code it drives:
`core/cmd/<name>check/main.go`. That is the only copy — this file says which
step and what it skips; the harness says what it asserts and why.

## Turning the skipped halves on

**PostgreSQL** — adds the pgstore integration tests in step 4 (events, records,
rules, schedules, tasks, workflows, runs, and the Sync Manager's publications).
Migrations `0001_init.sql` through `0007_workflows.sql` must all be applied.

```bash
export NEXUSCORE_DATABASE_URL='postgres://nexuscore@127.0.0.1:5432/nexuscore?sslmode=disable'
```

**Live bots and AI** — steps 6, 7 and 8. `scripts/manual/credentials.sh` reads
`deploy/credentials.env` and exports what each needs; sourcing it is how the
tokens stay out of your shell history. [MANUAL_TESTS.md](MANUAL_TESTS.md) §4 is
the long version, including the two settings that make a live bot silent rather
than failed.

**Two databases** — the half of step 15 that actually replicates. Two local
clusters on different ports are enough; they do not have to be two machines.

```bash
export NEXUSCORE_SYNC_TEST_DB_A='postgres://nexuscore@127.0.0.1:5432/nexuscore?sslmode=disable'
export NEXUSCORE_SYNC_TEST_DB_B='postgres://nexuscore@127.0.0.1:5433/nexuscore?sslmode=disable'
```

Both need `wal_level = logical` and all seven migrations.

- **`127.0.0.1` is correct only for clusters native to the host.** In containers
  it is not: `CREATE SUBSCRIPTION` is resolved by the *other* server, from inside
  its own container, where `127.0.0.1` is that container. Use
  [MANUAL_TESTS.md](MANUAL_TESTS.md) §6 verbatim for Docker —
  [KB-44](KNOWN_BUGS.md#kb-44) cost a run to that exact line.
- **Set but unreachable is a `SKIP`, not a `FAIL`.** A variable left pointing at
  a container §6's teardown has deleted is a stale pointer, not a replication
  defect; reporting it as one cost an hour and [KB-60](KNOWN_BUGS.md#kb-60). A
  database that answers and then misbehaves still fails.

## What a green run still does not prove

Nine register entries are unreachable offline, three module harnesses skip their
live half without credentials, and replication is not exercised at all. That
difference is exactly the size of [MANUAL_TESTS.md](MANUAL_TESTS.md), and it is
not a gap in the suite — it is a gap in what any run on one Linux box with no
database, no container runtime and no API keys can observe.

Per check, the gaps that are **not** closed by supplying credentials:

| Check | Not proved |
| --- | --- |
| `rulescheck` | A rule reaching the store in a *running* Core is covered by `scenario-test.sh` step 4 over the API; nothing here exercises a rule loaded from `pgstore` at boot |
| `schedulercheck` | There is no schedules API, so a schedule can only reach the store as a hand-written row. [MANUAL_TESTS.md](MANUAL_TESTS.md) §8.2 is the procedure |
| `taskcheck` | No real module reports task status from its own process — the caller here is in-process, so what is untested is a module *choosing* to report, not the contract. There is no tasks API either; §8.3 is the procedure |
| `clustercheck` | Anything involving a second node — that is `synccheck`'s job. This proves the configuration is parsed, held and reported |
| `synccheck` | Two nodes on two *machines*; three or more nodes; a peer on a different PostgreSQL major version; sustained write load. Nothing about events either — they have no `sync_scope`, so nothing replicates them |
| all module checks | The **inbound** half of Discord and Telegram. Both harnesses connect, report health and send; neither waits for a real message to arrive. [MANUAL_TESTS.md](MANUAL_TESTS.md) §9 closes it |

**`clustercheck`'s no-dial assertion survived Plan M and was not inverted.** The
Sync Manager made replication real, and Core still dials no peer: replication is
PostgreSQL's own, set up with DDL against the local database, and the peer
address is a connection string the *server* resolves. A Core that opened a socket
to a peer would be a different design.
