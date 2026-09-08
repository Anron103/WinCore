# SETUP — getting NexusCore working end to end

Step by step, from an empty shell to a Core with Discord, Telegram, Obsidian,
Notepad++ and the web dashboard attached. Every command here was run against a
real Core while writing this file; the outputs quoted are the ones it produced.

Read [§0](#0-what-actually-works-today) first. Two of the six modules have a
half that **cannot be reached from a running system today**, and knowing that
before you start saves an afternoon of thinking you configured it wrong.

> **Where everything lives:** [README.md](README.md) has the index of all ten
> documents. It is the only copy — a nav table repeated in every file drifts,
> and these five had already stopped listing `FIXING.md`, `FIXED_BUGS.md` and
> `MANUAL_TESTS.md`.

---

## 0. What actually works today

Be clear about the shape of the system before configuring it. Core is an event
bus with an HTTP admin API; modules are separate processes that talk to it over
gRPC. Every module has an **outbound** half (it puts events on the bus) and most
have an **inbound** half (it acts on events published by someone else).

| Module | Outbound — works today | Inbound — works today? |
| --- | --- | --- |
| `discord` | ✅ `module.discord.message_received` | ✅ `module.discord.send_request` — via a rule |
| `telegram` | ✅ `module.telegram.message_received` | ✅ `module.telegram.send_request` — via a rule |
| `obsidian` | ✅ `module.obsidian.note_changed` | ✅ `module.obsidian.write_request` — via a rule |
| `notepadpp` | ✅ `module.notepadpp.file_changed` | ✅ `module.notepadpp.write_request` — via a rule |
| `ai` | — (it has no outbound half of its own) | ✅ `module.ai.completion_request` — via a rule |
| `echo` | ✅ republishes everything as `echo.<topic>` | — |

"Via a rule" means: turn the rule engine on with
`NEXUSCORE_RULES_ENABLED=true`, then `POST /api/v1/rules` saying which incoming
topic (and optionally which payload field) should produce which request topic.
There is a worked example a few paragraphs below. Two things to know first: the engine is
**off by default** on purpose, and it caps itself at 60 actions per minute by
default — see below.

**So what works end to end right now:** Core boots, every module starts,
messages arriving in Discord and Telegram become events, changes in a watched
folder become events, all of it lands in the store, and all of it shows up live
in the web dashboard. That is a real, useful observability pipeline and it works
today.

**And now something can happen on a clock, not only in reaction to something.**
`NEXUSCORE_SCHEDULER_ENABLED=true` turns on the scheduler: a row in the
`schedules` table (a name and a cron expression) fires
`scheduler.<name>.fired` on the bus, and a rule matching that topic turns it
into any of the requests above. "Summarise yesterday's notes every morning at
seven" is one schedule plus one rule. Two caveats before you build on it: there
is **no schedules API**, so it needs `pgstore` — `memstore` starts empty at
every boot, so a `memstore` Core with the scheduler on never fires anything —
and a Core that is down when a schedule was due simply misses that firing,
with no catch-up. §3 has the configuration and `MANUAL_TESTS.md` §8.2 the worked
example.

**What bridges the two halves:** a rule. `CoreService.PublishEvent` still
refuses any topic outside the calling module's own `module.<its id>.` prefix —
that boundary is intact — and the only HTTP publish route is still
`POST /api/v1/webhooks/{source}`, hard-wired to `webhook.<source>`. The rule
engine runs *inside* Core, so it is the one component that may legitimately
turn one topic into another:

```console
$ curl -s -X POST -H "$AUTH" -H 'Content-Type: application/json' -d '{
    "name":"webhook -> notepadpp",
    "topic":"webhook.notepadpp",
    "action":{"kind":"publish","topic":"module.notepadpp.write_request"}}' \
    $U/api/v1/rules
{"id":"rule-1", ... ,"enabled":true}

$ curl -s -X POST -H "$AUTH" -H "X-NexusCore-Signature: $SIG" \
    -d '{"path":"from-webhook.txt","content":"can a webhook drive a write?"}' \
    $U/api/v1/webhooks/notepadpp
{"id":"63cf1065618ba2c0ee9aca761376507c","topic":"webhook.notepadpp"}

$ ls /tmp/nx/npp3/
from-webhook.txt
```

**Three things to know before you switch it on.**

- **It is off by default.** A rule can publish onto *any* topic, which is a
  capability nothing else in a running Core has. `NEXUSCORE_RULES_ENABLED=true`.
- **It caps itself at 60 actions per minute.** One rule pointing a folder
  watcher at `module.ai.completion_request` is otherwise an unbounded spend
  path, and a folder restore is thousands of events. Tune with
  `NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE`; check
  `GET /api/v1/rules/budget` when a rule stops firing. `KNOWN_BUGS.md` **KB-2**.
- **With `memstore` (the default) rules do not survive a restart.** They are
  configuration, and the in-memory store discards them with everything else.
  Rules in production means `NEXUSCORE_DATABASE_URL` and
  `deploy/migrations/0003_rules.sql`.

**And one loop to avoid.** Do not write a rule answering
`module.obsidian.note_changed` with a `module.notepadpp.write_request` while
both modules watch the same folder — it runs forever, and the engine's
chain-depth bound cannot stop it because the chain leaves the engine on every
pass. `KNOWN_BUGS.md` **KB-9**.

---

## 1. Prerequisites

- **Go 1.22+**. The repo is a Go *workspace* (`go.work`), so build from the repo
  root, always.
- **curl** and **openssl** for the verification steps below.
- **Node 18+ / npm** only if you want the web dashboard.
- **Docker**, or a PostgreSQL you already run — *only* if you want anything to
  survive a restart. See the paragraph below, because this is the one
  prerequisite whose absence is invisible until later.

```bash
go version          # go1.22 or newer
./autotest.sh       # 21 steps; do this before configuring anything
```

**On the database, stated plainly, because the rest of this file used to imply
it away.** The default store is in-memory and the default secrets backend falls
back to a file, so Core installs with nothing else — and every caveat in §3
about a migration file is what that costs. `memstore` forgets rules and captures
at every restart, and the scheduler has no API, so a `memstore` Core with the
scheduler on fires nothing at all. The observability pipeline is genuinely
complete without a database; anything that has to outlive the process is not.

**Let the binary tell you where you stand**, rather than reading four sections
to find out:

```bash
go build -o nexuscore nexuscore/core/cmd/nexuscore
./nexuscore setup -check      # reports Docker, PostgreSQL and the secrets backend; changes nothing
```

Then, once a database is running, the same command without `-check` applies all
seven migrations, generates the admin token and webhook secret, and writes
`nexuscore.json` beside the binary — after which §3 through §5 are already done
and you can go straight to connecting modules:

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
./nexuscore setup -database-url "postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable"
```

It never overwrites a value that is already in the settings file, so running it
again after adding a database is safe and will not rotate the token your
dashboard is using. The schema half of that command has not yet been run against
a live server by anyone — [KB-16](KNOWN_BUGS.md#kb-16) carries what is verified
and what is not.

If `autotest.sh` fails, fix that first — it is the single gate, and a failure
there means the problem is not your configuration.

---

## 2. Build the binaries

Core and every out-of-process module are separate programs. Build them all into
`bin/`, which is already in `.gitignore`:

```bash
mkdir -p bin
go build -o bin/nexuscore ./core/cmd/nexuscore
go build -o bin/discord   ./modules/discord
go build -o bin/telegram  ./modules/telegram
go build -o bin/ai        ./modules/ai
go build -o bin/obsidian  ./modules/obsidian
go build -o bin/notepadpp ./modules/notepadpp
```

On Windows, add `.exe` to every output name — Go's spawner needs the real
filename:

```powershell
go build -o bin\nexuscore.exe .\core\cmd\nexuscore
go build -o bin\notepadpp.exe .\modules\notepadpp
# …and the rest
```

> **Build one package at a time with `-o`.** `go build ./modules/notepadpp`
> without `-o` drops a binary named `notepadpp` in your current directory.
> The repo root has been cleaned of these more than once; `git status` after
> a build is the cheap way to notice.

---

## 3. Configure Core

Core reads everything from the environment. Two variables are **required** and
Core refuses to start without them:

| Variable | Required | Default | What it is |
| --- | --- | --- | --- |
| `NEXUSCORE_ADMIN_TOKEN` | **yes** | — | Bearer token for every API route except `GET /healthz` |
| `NEXUSCORE_WEBHOOK_SECRET` | **yes** | — | HMAC-SHA256 key for the webhook route |
| `NEXUSCORE_LISTEN_ADDR` | no | `:8080` | HTTP listen address |
| `NEXUSCORE_CORS_ORIGINS` | no | `*` | Allowlist for the dashboard's origin |
| `NEXUSCORE_DATABASE_URL` | no | — | PostgreSQL DSN; unset means in-memory |
| `NEXUSCORE_MODULES` | no | `echo` | Comma-separated module ids to register |
| `NEXUSCORE_SECRETS_KEY` | see §4 | — | base64 32-byte key for the file secrets backend |
| `NEXUSCORE_SECRETS_PATH` | no | machine-wide config dir | Where the encrypted secrets file lives. Set it to keep a test Core out of your real credential store |
| `NEXUSCORE_SECRETS_FORCE_FILE` | no | `false` | Skip the OS-keyring probe and use the encrypted file. Set it on a headless server, in CI, and in any harness |
| `NEXUSCORE_CONFIG_FILE` | no | `nexuscore.json` beside the binary | Settings file read at boot; an environment variable always wins over it |
| `NEXUSCORE_HEALTH_INTERVAL` | no | 30s | How often Core asks each module whether it is actually working; negative turns polling off |
| `NEXUSCORE_RULES_ENABLED` | no | `false` | Turn on the in-Core rule engine (see below) |
| `NEXUSCORE_RULES_RELOAD_INTERVAL` | no | off | e.g. `30s` — also re-read rules on this interval |
| `NEXUSCORE_RULES_MAX_ACTIONS_PER_MINUTE` | no | 60 | Actions across all rules per rolling minute; negative means unlimited |
| `NEXUSCORE_RULES_MAX_ACTIONS_TOTAL` | no | unlimited | Actions across all rules for the life of the process — the half a per-minute window cannot provide |
| `NEXUSCORE_SCHEDULER_ENABLED` | no | `false` | Turn on the in-Core scheduler (see below) |
| `NEXUSCORE_SCHEDULER_RELOAD_INTERVAL` | no | off | e.g. `30s` — also re-read schedules on this interval |
| `NEXUSCORE_SCHEDULER_TIMEZONE` | no | host local | e.g. `Europe/Prague` — what `0 7 * * *` means |
| `NEXUSCORE_WORKFLOWS_ENABLED` | no | `false` | Turn on the in-Core workflow engine (see below) |
| `NEXUSCORE_WORKFLOWS_RELOAD_INTERVAL` | no | off | e.g. `30s` — also re-read workflows on this interval |
| `NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` | no | `16` | Runs in flight at once; negative means unlimited |
| `NEXUSCORE_SCENARIO_ENABLED` | no | `false` | Turn on the in-Core scenario engine: notes that tell bots what to answer |
| `NEXUSCORE_SCENARIO_MAX_REPLIES_PER_MINUTE` | no | 30 | Scenario actions per rolling minute — replies *and* captures; negative means unlimited |
| `NEXUSCORE_SCENARIO_MAX_ACTIONS_TOTAL` | no | unlimited | Scenario actions for the life of the process |
| `NEXUSCORE_ROLE` | no | `client-only` | This node's role: `client-only`, `server`, or `server+aggregate` |
| `NEXUSCORE_PEERS` | no | none | Comma-separated **PostgreSQL connection strings** for the peer Cores' databases |
| `NEXUSCORE_SYNC_ENABLED` | no | `false` | Replicate `module_records` between nodes (see below) |

**Why the rule engine is off by default,** when nothing else here is: a rule
can republish an event onto **any** topic, including a module's inbound
`*_request` topics that nothing else in a running Core can reach. That is the
capability the system has been missing (`KNOWN_BUGS.md` **KB-1**) and it is
also the one that can spend money without asking (**KB-2**). Switch it on when
you mean to. With it off, no rule is loaded and none is evaluated, whatever the
`rules` table contains.

Two things to know before switching it on. **There is a rules API** —
`GET/POST/PUT/DELETE /api/v1/rules` behind the admin token, which is the normal
way to write one and works on `memstore` too, though `memstore` forgets the rule
at the next restart because a rule is configuration. SQL against the `rules`
table also works. And with `pgstore`, `deploy/migrations/0003_rules.sql` has to
be applied like the other two. `MANUAL_TESTS.md` §8.1 is the worked example.

**Why the scheduler is off by default,** for a different reason: a schedule can
only publish into `scheduler.<its name>.fired`, which nothing acts on until a
rule says so — so unlike the rule engine, the capability is not what needs your
consent. It is off because switching it on against a `NEXUSCORE_DATABASE_URL`
that has not had `deploy/migrations/0004_schedules.sql` applied is a boot
failure, and an upgrade should not break a running Core by default.

**Why the task manager has no switch at all,** unlike either of those: a task
record causes nothing to happen, and nothing loads tasks at startup, so neither
argument above applies. Opting in belongs to the *module* — a module reports by
calling `CoreService.ReportTaskStatus`, and one that never calls it has no tasks
and needs no configuration from you. A Core pointed at a database **without**
`deploy/migrations/0005_tasks.sql` still boots and serves; only a module that
reports sees an error, and only that module. Apply the migration if you want
task reporting to work, and note that **no module reports yet** and there is no
route to read a task back, so today that means `psql`. `MANUAL_TESTS.md` §8.3.

The same "no API yet" caveat applies to schedules: one gets into the store with
SQL against the `schedules` table, so `memstore` can never have one. A schedule
is a name and a cron expression —

```sql
INSERT INTO schedules (name, cron_expr, enabled)
VALUES ('nightly-summary', '0 7 * * *', true);
```

— and it fires on `scheduler.nightly-summary.fired`, which is the topic a rule
matches to make something happen. Standard five-field cron plus `@daily`,
`@hourly` and `@every 90m`; the name must be lowercase letters, digits and
hyphens because it *is* the topic. `MANUAL_TESTS.md` §8.2 is the worked example, and
`core/internal/scheduler/README.md` has the dialect in full.

**Why the workflow engine is off by default,** and it is the first thing here
for which *both* of the reasons above apply at once. It has the rule engine's
capability — a step publishes onto a module's inbound `*_request` topic — and
the scheduler's migration problem, since switching it on against a
`NEXUSCORE_DATABASE_URL` without `deploy/migrations/0007_workflows.sql` is a
boot failure.

A workflow is a trigger plus an ordered list of steps, each naming a module and
an action, with a condition on whether to run given how the previous step went.
**There is a workflows API** — `GET/POST/PUT/DELETE /api/v1/workflows` plus the
read-only `GET /api/v1/workflows/runs` and `/stats` — so unlike schedules, no
SQL is needed:

```bash
curl -sS -X POST localhost:8080/api/v1/workflows \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"summarise a PR, then file it",
       "trigger":"webhook.github","trigger_field":"action","trigger_equals":"opened",
       "steps":[
         {"module_id":"ai","action":"completion",
          "result_topic":"module.ai.completion_result",
          "result_field":"ok","result_failure_value":"false"},
         {"module_id":"obsidian","action":"write"},
         {"module_id":"discord","action":"send","condition":"on_failure"}]}'
```

Three things to know before you rely on it, all of them documented rather than
surprises:

- **A step against Discord, Telegram, Obsidian or Notepad++ always reports
  success.** Those four publish no result event, so the most the engine can
  observe is that the request reached the bus. Only the AI module answers today.
  `KNOWN_BUGS.md` **KB-34**.
- **Workflow steps are not counted by the rule engine's spend limits.**
  `NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` bounds concurrency, not spend.
  **KB-33**.
- **A run interrupted by a restart is abandoned, not resumed**, and recorded as
  failed on the step it reached. The engine cannot know whether the step it was
  waiting on happened, so re-running it would risk duplicating a side effect
  that already landed.

`MANUAL_TESTS.md` §8.4 is the worked example.

**`NEXUSCORE_ROLE` declares what this machine is in a multi-node deployment** —
`client-only` (the default: runs modules for you, keeps nothing for anyone
else), `server` (the always-on box others reach), or `server+aggregate` (a
server that also holds the merged view of what the others have). A misspelt
role is a **boot failure** naming the variable and the three valid values,
deliberately: a typo that fell back to the default would demote a server to a
client, and the symptom of that is data nobody kept. **Changing it takes a
restart** — multi-node behaviour here is config-driven rather than negotiated,
so there is nothing to renegotiate at runtime.

**`NEXUSCORE_PEERS` is a list of PostgreSQL connection strings, not host:port.**
That surprises people who read the older documentation, so it is worth being
plain about: the way nodes replicate is PostgreSQL logical replication, so the
endpoint that has to be reachable is the peer's **database** —

```bash
export NEXUSCORE_PEERS='postgres://nexuscore@10.0.0.2:5432/nexuscore,host=10.0.0.3 port=5432 dbname=nexuscore user=nexuscore'
```

— and a `host:port` entry is refused at boot rather than failing much later
inside PostgreSQL. Core dials none of them itself; the local PostgreSQL server
makes the replication connection.

**`NEXUSCORE_SYNC_ENABLED` is what actually replicates anything,** and it is off
by default. With it on, `module_records` rows travel between nodes by
`sync_scope`: `module-match` (the default — the row goes wherever its module
runs), `global` (every participating node keeps it), or `local-only` (it never
leaves the node that wrote it, whatever the roles are). A `server+aggregate`
node receives everything either kind of row can be, including rows for modules
it does not run, which is the difference between the two server roles.

Before switching it on, four things have to be true, and each of them is a boot
failure naming itself if it is not:

1. the role is not `client-only`;
2. `NEXUSCORE_DATABASE_URL` is set — `memstore` cannot replicate to anything;
3. `deploy/migrations/0006_module_records_sync.sql` has been applied **on every
   node**, publisher and subscriber alike;
4. PostgreSQL runs with `wal_level = logical`, on every node. That is a
   `postgresql.conf` change and a **PostgreSQL** restart, not a Core restart.
   `deploy/docker-compose.dev.yml` already sets it.

Two things about it that surprise people. Replication is **forward-only**: a
new subscription carries changes from the moment it exists and does not copy
history, because there is no conflict resolution here to sort out a row that
exists on both sides. And **no module can choose a scope yet** — the gRPC
contract has no field for it — so every module-written row is `module-match`,
and `global` or `local-only` today means an `UPDATE` against the table.

`ARCHITECTURE.md` §7 has the reasoning, `core/internal/sync/ddl.go` the exact
DDL, and `OPERATIONS.md` what to do when a node stops receiving.

Generate real values — do not ship the examples:

```bash
export NEXUSCORE_ADMIN_TOKEN="$(openssl rand -hex 32)"
export NEXUSCORE_WEBHOOK_SECRET="$(openssl rand -hex 32)"
export NEXUSCORE_LISTEN_ADDR="127.0.0.1:8080"
export NEXUSCORE_CORS_ORIGINS="http://localhost:5173"   # the dashboard's dev origin
```

```powershell
$env:NEXUSCORE_ADMIN_TOKEN     = -join ((1..32) | ForEach-Object { '{0:x2}' -f (Get-Random -Max 256) })
$env:NEXUSCORE_WEBHOOK_SECRET  = -join ((1..32) | ForEach-Object { '{0:x2}' -f (Get-Random -Max 256) })
$env:NEXUSCORE_LISTEN_ADDR     = "127.0.0.1:8080"
```

**Bind to `127.0.0.1`, not `:8080`,** unless you have deliberately decided
otherwise. `:8080` listens on every interface, and the admin token is the only
thing between a reachable port and someone starting and stopping your modules.
See `OPERATIONS.md`, *Security surface*.

---

## 4. Set up the secrets backend

Discord, Telegram and AI read their credentials from Core over gRPC. Core keeps
them in an OS keyring when there is one, and in an encrypted file when there is
not.

**On a desktop with a keyring** (Windows Credential Manager, macOS Keychain,
Linux with a running `gnome-keyring`/`kwallet`) there is nothing to do: Core
probes the keyring with a real write/read/delete round trip at boot and uses it
if it works.

**On a headless machine, or if the probe fails,** set an encryption key:

```bash
export NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)"
```

Confirm which one you got after starting Core — `secrets_backend` in
`GET /api/v1/config` reports `keyring`, `file` or `unavailable`:

```console
$ curl -s -H "$AUTH" $U/api/v1/config
{"cors_origins":"*","database":"memory","listen_addr":"127.0.0.1:8099","secrets_backend":"file"}
```

> **`NEXUSCORE_SECRETS_KEY` is not recoverable.** Lose it and every secret in
> the file is unreadable — there is no escrow, no derivation from a passphrase,
> no recovery. Back it up wherever you keep your other unrecoverable keys.
> `unavailable` means Core is running but every module that needs a credential
> will fail to start with the probe error until you fix it.

---

## 5. Start Core with no modules, and confirm it is healthy

Before adding anything, get a clean baseline with no modules at all.

**This is fiddlier than it looks.** The default module list is `echo`, and you
do not want it (`KNOWN_BUGS.md` **KB-5**) — but setting the variable to the
empty string does *not* disable it, because Core treats empty as unset and falls
back to the default. Verified:

```console
$ NEXUSCORE_MODULES="" ./bin/nexuscore
$ curl -s -H "$AUTH" $U/api/v1/modules
[{"name":"echo","status":"running"}]        # not what you asked for

$ NEXUSCORE_MODULES=" " ./bin/nexuscore     # a single space
$ curl -s -H "$AUTH" $U/api/v1/modules
[]                                           # this is the one that works
```

A lone `,` works too. Neither is a documented sentinel; they work because the
parser skips blank entries after the empty-means-default check has already
happened. Use a space, and know that it is a quirk you are relying on:

```bash
export NEXUSCORE_MODULES=" "
./bin/nexuscore
```

In a second terminal:

```bash
U=http://127.0.0.1:8080
AUTH="Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN"

curl -s $U/healthz                        # {"status":"ok","uptime_sec":2}
curl -s -H "$AUTH" $U/api/v1/config       # how it is wired
curl -s -H "$AUTH" $U/api/v1/modules      # []
```

If `/healthz` answers and `/api/v1/config` does not, your token is wrong —
`{"error":"unauthorized"}` is the only symptom you will get.

---

## 6. Connect Discord

**6.1 Create the bot.** In the [Discord developer
portal](https://discord.com/developers/applications): New Application → Bot →
copy the token. Then, on the same Bot page, enable the **Message Content**
privileged intent. Without it Discord delivers an empty `content` for most
messages and the module will look broken while working perfectly.

**6.2 Invite it to a server** with the `bot` scope and permission to read the
channels you care about.

**6.3 Store the token in Core** — under exactly `discord.bot_token`. The module
reads it over gRPC at `Start`; it is never read from an environment variable, a
config file, or a command-line argument:

```bash
read -rs -p 'Discord bot token: ' TOKEN; echo    # not in your shell history
curl -X PUT "$U/api/v1/secrets/discord.bot_token" \
  -H "$AUTH" -H 'Content-Type: application/json' \
  -d "{\"value\":\"${TOKEN:?nothing was typed}\"}"          # -> 204
```

**6.4 Register the module and restart Core.** The module list is read at boot,
so this needs a restart — there is no "add a module to a running Core":

```bash
export NEXUSCORE_MODULES="discord"
export NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord
./bin/nexuscore
```

**6.5 Verify.** Post a message in a channel the bot can see, then:

```bash
curl -s -H "$AUTH" "$U/api/v1/events?limit=5" \
  | python3 -c 'import sys,json,base64
for e in json.load(sys.stdin):
    p=base64.b64decode(e["payload"]).decode() if e.get("payload") else ""
    print(e["source"], e["topic"], p)'
```

You want a `module.discord.message_received`. If you get nothing, check
`/api/v1/modules` — a `failed` status carries the module's own error message,
and a missing or wrong token says so plainly (without ever echoing the token).

**What you cannot do yet:** make the bot *send*. `module.discord.send_request`
is implemented and tested, and nothing in a running system can publish it. §0.

---

## 7. Connect Telegram

**7.1 Create the bot.** Message [@BotFather](https://t.me/BotFather), send
`/newbot`, copy the token.

**7.2 If you want group messages,** either make the bot a group administrator
or turn **Group Privacy** off in BotFather (`/setprivacy` → Disable). Otherwise
Telegram only delivers commands and replies, which is the single most common
"my bot sees nothing" cause.

**7.3 Store the token** under exactly `telegram.bot_token`:

```bash
read -rs -p 'Telegram bot token: ' TOKEN; echo
curl -X PUT "$U/api/v1/secrets/telegram.bot_token" \
  -H "$AUTH" -H 'Content-Type: application/json' \
  -d "{\"value\":\"${TOKEN:?nothing was typed}\"}"
```

**7.4 Register and restart:**

```bash
export NEXUSCORE_MODULES="discord,telegram"
export NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord
export NEXUSCORE_MODULE_TELEGRAM_COMMAND=./bin/telegram
./bin/nexuscore
```

**7.5 Verify.** Send the bot a direct message and look for
`module.telegram.message_received` the same way as §6.5.

No public HTTPS endpoint and no inbound port are needed: the module long-polls
`getUpdates`. Note that a token may have only one consumer — a registered
webhook and a poller conflict (Telegram answers `409`), so if the bot was
previously on a webhook, delete it first.

---

## 8. Connect Obsidian

There is nothing to install and nothing to configure inside Obsidian. A vault
*is* a folder of Markdown files, so the module watches the folder:

```bash
export NEXUSCORE_MODULES="obsidian"
export NEXUSCORE_MODULE_OBSIDIAN_COMMAND=./bin/obsidian
export NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/Obsidian/MyVault"
./bin/nexuscore
```

**No secret is involved** — a vault path is configuration, not a credential.

**Verify** (Obsidian does not even have to be running):

```console
$ echo "hello from a note" > "$NEXUSCORE_OBSIDIAN_VAULT_PATH/liveness.md"
$ sleep 3 && curl -s -H "$AUTH" "$U/api/v1/events?limit=5" | …
obsidian module.obsidian.note_changed {"path":"liveness.md","op":"created","size":18,"hash":"debe7981…"}
```

There is **no default path**, deliberately: guessing at a vault folder and
watching the wrong one is worse than refusing to start. A missing path, a path
that does not exist, and a path that is not a directory are each a clean `Start`
failure that names what is wrong, and Core keeps running without the module.

`.obsidian/`, `.trash/` and anything else dot-prefixed are ignored in both
directions — not watched, not writable.

---

## 9. Connect Notepad++

Same shape, and — at this tier, deliberately — Notepad++ itself is never
contacted. Notepad++ has no inbound network control API, so the module watches
the folder you edit rather than the editor. **Windows is the target.**

```powershell
$env:NEXUSCORE_MODULES = "notepadpp"
$env:NEXUSCORE_MODULE_NOTEPADPP_COMMAND = ".\bin\notepadpp.exe"
$env:NEXUSCORE_NOTEPADPP_FOLDER_PATH = "C:\Users\you\Documents\notes"
.\bin\nexuscore.exe
```

**Verify** — save any file in that folder from Notepad++ (or any other program)
and look for `module.notepadpp.file_changed`:

```console
notepadpp module.notepadpp.file_changed {"path":"liveness.txt","op":"created","size":18,"hash":"bffc61ff…"}
```

**What it can and cannot see:** it sees what Notepad++ *saves*. It does not see
open tabs, unsaved edits or the cursor. That is the tier, not a defect — see
`modules/notepadpp/README.md`, *Out of scope*, for what a tier-2 plugin DLL
would take.

> **Do not point `obsidian` and `notepadpp` at the same folder.** Nothing stops
> you, and if you do, every save produces two events on two topics and each
> module will announce the other's writes — the self-write guards are
> per-process. `KNOWN_BUGS.md` **KB-9**.

---

## 10. Connect the AI module

The AI module is provider-agnostic and speaks the OpenAI-compatible completion
API, so it works against OpenAI, a local Ollama/llama.cpp server, or anything
else with that shape.

```bash
read -rs -p 'AI api key: ' KEY; echo
curl -X PUT "$U/api/v1/secrets/ai.api_key" \
  -H "$AUTH" -H 'Content-Type: application/json' -d "{\"value\":\"${KEY:?nothing was typed}\"}"

export NEXUSCORE_MODULES="ai"
export NEXUSCORE_MODULE_AI_COMMAND=./bin/ai
export NEXUSCORE_AI_BASE_URL="https://api.openai.com/v1"
export NEXUSCORE_AI_MODEL="gpt-4o-mini"
./bin/nexuscore
```

**Verify:** `/api/v1/modules` shows `ai` as `running`. That is as far as you can
get from outside — the module answers `module.ai.completion_request` and nothing
in a running system can publish one. §0 and `KNOWN_BUGS.md` **KB-1**.

**Before you wire this to a folder watcher,** read `KNOWN_BUGS.md` **KB-2**: the
AI module answers every request it sees with no quota and no budget cap, and a
folder is an unbounded source of triggers. Restoring a folder from backup would
bill you for every file in it.

---

## 11. Connect the web dashboard

The dashboard is a standalone Vite + React app that talks to Core only over
HTTP/SSE. It needs no Go and knows nothing about any module.

```bash
cd web
npm install
npm run dev          # http://localhost:5173, proxies /api and /healthz to :8080
```

Open it and paste your `NEXUSCORE_ADMIN_TOKEN` on the entry screen. You get the
module rail, the live event stream, the secrets list and the config view.

Point it elsewhere with `NEXUSCORE_CORE_URL` if Core is not on `:8080`. For a
production build, `npm run build` writes a static bundle to `dist/` — serve it
from anywhere, and add that origin to `NEXUSCORE_CORS_ORIGINS`.

Two things worth knowing:

- **The secrets list only shows keys written through the API.** A credential you
  put into the OS keyring out of band will not appear. It is not a bug.
- **Close the dashboard tab before a planned restart.** One open SSE connection
  holds Core's shutdown for the full 10-second budget, after which modules get
  SIGINT instead of a graceful stop. `KNOWN_BUGS.md` **KB-6**.

If `npm run build` fails with a missing `@rollup/rollup-*` package, your
`node_modules` was installed on a different OS: `rm -rf node_modules && npm install`.

---

## 12. Everything at once

A complete, working configuration with all six modules. This is what a real
deployment looks like:

```bash
#!/usr/bin/env bash
set -eu

# The three below are the only lines you must replace. ${VAR:?} makes the shell
# refuse to run with them unset, rather than starting a Core whose admin token
# is the literal placeholder — which boots cleanly and 401s every request.
export NEXUSCORE_ADMIN_TOKEN="${NEXUSCORE_ADMIN_TOKEN:?put your token here, or export it first}"
export NEXUSCORE_WEBHOOK_SECRET="${NEXUSCORE_WEBHOOK_SECRET:?put your webhook secret here}"
export NEXUSCORE_SECRETS_KEY="${NEXUSCORE_SECRETS_KEY-}"   # only if there is no OS keyring
export NEXUSCORE_LISTEN_ADDR="127.0.0.1:8080"
export NEXUSCORE_CORS_ORIGINS="http://localhost:5173"

export NEXUSCORE_MODULES="discord,telegram,ai,obsidian"
export NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord
export NEXUSCORE_MODULE_TELEGRAM_COMMAND=./bin/telegram
export NEXUSCORE_MODULE_AI_COMMAND=./bin/ai
export NEXUSCORE_MODULE_OBSIDIAN_COMMAND=./bin/obsidian

export NEXUSCORE_AI_BASE_URL="https://api.openai.com/v1"
export NEXUSCORE_AI_MODEL="gpt-4o-mini"
export NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/Obsidian/MyVault"

exec ./bin/nexuscore
```

Add `notepadpp` on Windows. Store `discord.bot_token`, `telegram.bot_token` and
`ai.api_key` **before** the first start — a module that starts without its
secret is a `failed` module.

Verified boot, with two folder watchers running:

```console
level=INFO msg="nexuscore: using memstore (in-memory — nothing persists across restarts…)"
level=INFO msg="nexuscore: module registered" module=obsidian out_of_process=true
level=INFO msg="nexuscore: module registered" module=notepadpp out_of_process=true
obsidian:  ModuleService listening on 127.0.0.1:43155, CoreService at 127.0.0.1:33661
obsidian:  started; watching /tmp/nx/vault (1 folders), publishing module.obsidian.note_changed…
notepadpp: started; watching /tmp/nx/npp (1 folders), publishing module.notepadpp.file_changed…
level=INFO msg="nexuscore: listening" addr=127.0.0.1:8099
```

```console
$ curl -s -H "$AUTH" $U/api/v1/modules
[{"name":"obsidian","status":"running"},{"name":"notepadpp","status":"running"}]
```

---

## 13. Running two of the same module

Two Telegram bots with different commands. A work Discord bot and a personal
one. Two AI modules on different providers. One binary, several instances, each
with its own credentials.

**Give each instance its own id.** The id is not a label — it becomes the
module's event namespace (`module.<id>.`), its secret namespace (`<id>.`) and
part of its environment variable names, so choosing it is choosing all three.
Lowercase letters, digits and hyphens; it must start with a letter.

**13.1 Name the instances and point each at the same binary:**

```bash
export NEXUSCORE_MODULES="tg-alerts,tg-support"
export NEXUSCORE_MODULE_TG_ALERTS_COMMAND=./bin/telegram
export NEXUSCORE_MODULE_TG_SUPPORT_COMMAND=./bin/telegram
```

The variable name is the id upper-cased with every character outside `[A-Z0-9]`
replaced by `_`, so `tg-alerts` reads `NEXUSCORE_MODULE_TG_ALERTS_COMMAND`.

**13.2 Store one token per instance,** under that instance's own prefix:

```bash
read -rs -p 'tg-alerts bot token: ' A; echo
curl -X PUT "$U/api/v1/secrets/tg-alerts.bot_token" \
  -H "$AUTH" -H 'Content-Type: application/json' -d "{\"value\":\"${A:?nothing was typed}\"}"
read -rs -p 'tg-support bot token: ' S; echo
curl -X PUT "$U/api/v1/secrets/tg-support.bot_token" \
  -H "$AUTH" -H 'Content-Type: application/json' -d "{\"value\":\"${S:?nothing was typed}\"}"
```

Not `telegram.bot_token`. Each instance reads `<its own id>.bot_token` and Core
refuses to hand it anything else — that scoping is what keeps the two apart.

**13.3 Start Core and check both.** Each publishes into its own namespace:

```bash
curl -s -H "$AUTH" "$U/api/v1/events?limit=20"
# module.tg-alerts.message_received   source: tg-alerts
# module.tg-support.message_received  source: tg-support
```

**13.4 Address one instance, not both.** A rule names the instance:

```json
{"name":"support replies","topic":"webhook.helpdesk",
 "action":{"kind":"publish","topic":"module.tg-support.send_request"}}
```

`module.telegram.send_request` now addresses nothing at all. There is no
instance called `telegram` unless you named one that.

### Which settings are per-instance, and which are not

| Module | Second instance useful? | Why |
| --- | --- | --- |
| Telegram, Discord, AI | **Yes** | Everything that differs per instance is a secret, and secrets are already scoped by id |
| Obsidian, Notepad++ | **Not yet** | The watched path comes from one `NEXUSCORE_OBSIDIAN_VAULT_PATH` / `NEXUSCORE_NOTEPADPP_FOLDER_PATH`, so both instances would watch the same folder and fight over writes |

Two folder watchers on one folder is [KB-9](KNOWN_BUGS.md#kb-9), and nothing
stops you configuring it. Do not, until those paths become `<id>.`-scoped.

### One Core, not two

Running the second bot by starting Core twice is the wrong instinct, and Core
now refuses it:

```
another NexusCore is already running this configuration: node "laptop",
pid 8123 on laptop listening on 127.0.0.1:8080, running since 2026-08-04T12:34:03Z.
       Stop it, or run this one with a different NEXUSCORE_NODE_ID and NEXUSCORE_LISTEN_ADDR.
```

Two Cores from one configuration do not fail — they *work twice*: both copies
spawn both bots, both bots answer every message, and nothing says why. Put both
instances in one `NEXUSCORE_MODULES` list instead.

| Variable | Default | What it does |
| --- | --- | --- |
| `NEXUSCORE_NODE_ID` | the hostname | Names this Core. Two Cores that are *meant* to differ need different ids. |
| `NEXUSCORE_INSTANCE_LOCK` | beside the config dir, keyed by node id | Where the lock lives. `none` disables it. |

A lock left behind by a Core that crashed or was closed to the tray is
reclaimed automatically once its process is gone — you do not need to delete
anything. `KNOWN_BUGS.md` [KB-46](KNOWN_BUGS.md#kb-46) has the reasoning.

**Prove it works:** `./scenario-test.sh` runs exactly this — two instances of
one binary with separate credentials, a rule reaching one and not the other,
and a second Core being refused — in 16 checks against a throwaway Core.

---

## 14. The configuration rules, in one place

Two naming schemes, and mixing them up is the most common configuration
mistake:

| Shape | Whose it is | Example |
| --- | --- | --- |
| `NEXUSCORE_MODULE_<NAME>_COMMAND` / `_ADDR` | **Core's**, *about* a module | `NEXUSCORE_MODULE_OBSIDIAN_COMMAND` |
| `NEXUSCORE_<MODULE_ID>_<SETTING>` | **the module's**, *for* itself | `NEXUSCORE_OBSIDIAN_VAULT_PATH` |

- `_COMMAND` means **Core spawns it**. `_ADDR` means **Core dials one you are
  running yourself**. Set one or the other, not both.
- **Secrets go in the secrets store, never in the environment.** Bot tokens and
  API keys are read over `CoreService.GetSecret` under `<module>.<name>`.
- **Folder paths and base URLs go in the environment**, at spawn time. They are
  configuration, not credentials.
- **All of it is read at spawn time.** Changing any of it needs a Core restart.
  There is no live reconfiguration.
- **The module id is the instance.** Core tells each spawned process which id
  it was registered under (`NEXUSCORE_MODULE_ID`), and every namespace the
  module touches follows from it. You never set that variable yourself — see
  §13 for running several instances of one module.
- **A module that fails to start does not take Core down.** It is marked
  `failed` with its own error message and everything else keeps running.

---

## 15. When it does not work

| Symptom | First thing to check |
| --- | --- |
| Core exits 1 at boot | A bad module *spec*, not a module failure. `NEXUSCORE_MODULES` naming something with no `_COMMAND`/`_ADDR`, a duplicate entry, or `_COMMAND` set for the built-in `echo`. `OPERATIONS.md` §2 has the exact error strings |
| `{"error":"unauthorized"}` on everything but `/healthz` | Wrong `NEXUSCORE_ADMIN_TOKEN`. Note the webhook route needs it too |
| Module status `failed` | Read the `error` field — modules report their own cause, and never leak the credential |
| Status `running` but nothing happens | `running` only means `Start` returned nil. Drive the module and watch `/api/v1/events`; that is the only real check. `KNOWN_BUGS.md` **KB-3** |
| Discord messages arrive with empty `content` | The Message Content privileged intent is off. §6.1 |
| Telegram sees nothing in groups | Group Privacy is on. §7.2 |
| A `start` call wedged a module | You started one that was already running. Only a Core restart clears it. **This is the trap most likely to cost you an hour** — `KNOWN_BUGS.md` **KB-4** |
| Events double, store grows fast | `echo` is in `NEXUSCORE_MODULES`. `KNOWN_BUGS.md` **KB-5** |
| Module processes left running after Core exits | Core does not always take its children with it. `KNOWN_BUGS.md` **KB-7** |
| Everything looks right, nothing is written | You are hitting the trigger gap. §0 |

---

## 16. What to do next

In the order that gets the most working system soonest:

1. **Fix the trigger gap** (`KNOWN_BUGS.md` **KB-1**). One Core change makes
   three modules' inbound halves usable and turns a monitoring pipeline into an
   automation one. Everything below is smaller.
2. **Add spend and rate controls at the same time** (**KB-2**). Do not wire a
   folder watcher to a paid API without them.
3. **Guard `Manager.Start`** (**KB-4**). Small, self-contained, removes the
   sharpest operational edge.
4. **Poll `HealthCheck`** (**KB-3**). Five modules already answer it truthfully
   and nothing asks; the dashboard is ready to display the result.
5. **Drop `echo` from the default module list and bound `memstore`** (**KB-5**).

`ROADMAP.md` has the full list with the design reasoning behind each.
