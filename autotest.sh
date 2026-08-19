#!/usr/bin/env bash
# autotest.sh — the full NexusCore test suite in one command, runnable at any
# time from a second terminal:
#
#   ./autotest.sh
#
# It runs, and reports PASS/FAIL for, every automated check in the repo:
#   1. gofmt        — formatting is clean
#   2. go vet       — static analysis across all workspace modules
#   3. go build     — host + cross-compile for linux and windows
#   4. go test      — unit + integration tests (store, rules, grpcmodule, proxy
#                     loop, Plan C CORS preflight for admin routes)
#   5. grpc e2e     — run pingcheck against the Core binary (real cross-process
#                     gRPC loop; the module is `nexuscore module ping`)
#   6. discord e2e  — run discordcheck (Plan D module contract)
#   7. telegram e2e — run telegramcheck (Plan E module contract)
#   8. ai e2e       — run aicheck (Plan F module contract + the full
#                     completion_request -> completion_result loop, offline)
#   9. obsidian e2e — run obsidiancheck (Plan G module contract +
#                     the full watch/write loop against a real folder, offline)
#  10. notepadpp e2e— run notepadppcheck (Plan H module contract
#                     + the full watch/write loop against a real folder, offline)
#  11. rules e2e   — run rulescheck (Plan I rule engine: matching, actions,
#                     reload, chain bound, and Publish never blocking)
#  12. scheduler e2e— run schedulercheck (Plan J scheduler: firing on a cron
#                     entry, the topic convention, targeted reload, a firing
#                     that fails without stopping the rest, and clean Stop)
#  13. tasks e2e   — run taskcheck (Plan K task manager: a module opening and
#                     advancing a task over the real gRPC contract, task
#                     scoping, and a silent module being unaffected)
#  14. cluster e2e — run clustercheck (Plan L cluster manager:
#                     role and peers from configuration, a bad role refused at
#                     boot, the Manager read-only, and a started Core dialling
#                     none of its configured peers)
#  15. sync e2e    — run synccheck (Plan M sync manager: the
#                     replication decision, three configurations that must be
#                     refused at boot, and — given two databases — what actually
#                     crosses between two live nodes and what does not)
#  16. workflows e2e— run workflowcheck (Plan N workflow engine: steps dispatched
#                     on the existing module request topics, a confirmed step
#                     gating the next, correlation, per-step timeouts, branching,
#                     in-progress run state, and a restart abandoning what was
#                     in flight)
#  17. defects     — run defectcheck (docs/KNOWN_BUGS.md, executed: every fixed
#                     defect stays fixed, every open one is still real)
#  18. http smoke   — smoke-test.sh (admin API + CORS preflight), if curl + openssl
#  19. web dash     — Plan C dashboard: npm unit tests + production build, if npm
#  20. scenarios    — scenario-test.sh: the system as a whole, 42 checks
#  21. one binary   — onecheck: the shipping configuration, end to end
#  22. win reaping  — windows_test.ps1: KB-7's job object, on Windows with
#                     powershell; skips everywhere else
#
# Optional: set NEXUSCORE_DATABASE_URL (with every file in deploy/migrations
# applied — 0001_init.sql through 0007_workflows.sql) to also run the pgstore
# integration tests in step 4: events, module records, rules, schedules, tasks,
# workflows and their runs, and the Sync Manager's publications. Otherwise they
# self-skip.
#
# Optional: set NEXUSCORE_SYNC_TEST_DB_A and NEXUSCORE_SYNC_TEST_DB_B to two
# **separate** databases, both migrated and both running wal_level = logical, to
# run step 15's two-node half — the only thing in this suite that proves
# replication rather than the decision behind it. Without them step 15 runs its
# offline half and says what it skipped. Two local clusters are enough; they do
# not have to be two machines.
#
# Optional: set NEXUSCORE_DISCORD_BOT_TOKEN (and optionally
# NEXUSCORE_DISCORD_TEST_CHANNEL_ID) to also run step 6's live Discord checks
# against the real Gateway — otherwise they self-skip and step 6 stays offline.
# Likewise NEXUSCORE_TELEGRAM_BOT_TOKEN (and optionally
# NEXUSCORE_TELEGRAM_TEST_CHAT_ID) for step 7's live Telegram checks, and
# NEXUSCORE_AI_TEST_BASE_URL + NEXUSCORE_AI_TEST_MODEL +
# NEXUSCORE_AI_TEST_API_KEY for step 8's live provider check.
#
# Steps 9-14, 16 and 17 have no live half to opt into and never skip: the two
# folder modules' outside dependency is the filesystem, so each harness creates
# a real folder, and the rule engine, the scheduler, the task manager and the
# workflow engine have no outside dependency at all — the scheduler's only one
# is the clock, and taskcheck's is a loopback port. workflowcheck plays the
# module half itself, on the real bus, so it needs no module binary either.
# clustercheck spawns a real Core and owns the one address it watches. All of
# them run offline by construction.
#
# Step 15 is the exception, and it is the plan's own: a Sync Manager cannot be
# verified with one node any more than pgstore could be verified without a
# PostgreSQL. Its offline half still never skips.
#
# Needs: go 1.22+. curl + openssl are only needed for step 18.
# Exit code is 0 only if every check passed.
set -u

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

# Every step captures its command's output here, and the file is per-run.
#
# It used to be one fixed path under /tmp, which fails in a way that is
# worse than failing: on a shared machine, or with a leftover from a run by
# another user (or by root, or by a container), the redirect is refused, the
# command never runs, the step is reported FAIL — and the diagnostic printed
# underneath it is *the previous run's output*. A green tree reads as broken and
# then lies about why. Two runs at once produce the same thing non-
# deterministically, each overwriting the other's evidence.
#
# mktemp makes the name unique per run and the trap removes it on any exit path,
# including Ctrl+C. docs/KNOWN_BUGS.md KB-29.
OUT="$(mktemp "${TMPDIR:-/tmp}/autotest.XXXXXXXX")" || {
  echo "autotest: could not create a temporary file in ${TMPDIR:-/tmp}" >&2
  exit 1
}
trap 'rm -f "$OUT"' EXIT INT TERM

PKGS="nexuscore/core/... nexuscore/proto/... nexuscore/deploy/... nexuscore/modules/ping/... nexuscore/modules/discord/... nexuscore/modules/telegram/... nexuscore/modules/ai/... nexuscore/modules/obsidian/... nexuscore/modules/notepadpp/..."
FMT_DIRS="core proto modules deploy"

# The modules built for each cross-compile target. They differ by exactly one
# entry: modules/notepadpp is Plan H's Notepad++ module and Notepad++ only runs
# natively on Windows, so GOOS=windows is the target it is expected to build for
# and GOOS=linux is deliberately not claimed. Nothing in it is Windows-specific
# at this tier — it is a plain fsnotify folder watcher — so it still builds on
# the host and its unit tests still run wherever this script does; that is what
# keeps it in steps 1-4 and 10 rather than beside them.
XC_LINUX="nexuscore/core/... nexuscore/modules/ping/... nexuscore/modules/discord/... nexuscore/modules/telegram/... nexuscore/modules/ai/... nexuscore/modules/obsidian/..."
XC_WINDOWS="$XC_LINUX nexuscore/modules/notepadpp/..."

pass=0; fail=0
ok()   { echo "PASS  $1"; pass=$((pass+1)); }
bad()  { echo "FAIL  $1"; fail=$((fail+1)); }
step() { echo; echo "== $1 =="; }

run() { # run "name" cmd...
  local name="$1"; shift
  if "$@" >"$OUT" 2>&1; then ok "$name"; else bad "$name"; sed 's/^/      /' "$OUT"; fi
}

step "1. gofmt"
unformatted="$(gofmt -l $FMT_DIRS 2>/dev/null)"
if [ -z "$unformatted" ]; then ok "gofmt clean"; else bad "gofmt: unformatted files:"; echo "$unformatted" | sed 's/^/      /'; fi

step "2. go vet"
run "go vet $PKGS" go vet $PKGS

step "3. go build (host + cross-compile)"
run "build host"             go build $PKGS
run "cross-compile linux"    env GOOS=linux   go build $XC_LINUX
run "cross-compile windows"  env GOOS=windows go build $XC_WINDOWS

step "4. go test"
run "go test $PKGS" go test $PKGS

step "5. grpc end-to-end (pingcheck)"
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"   # ".exe" on Windows, "" elsewhere — Go's spawner needs it
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/pingcheck$EXE" nexuscore/core/cmd/pingcheck >>"$OUT" 2>&1; then
  if "$BINDIR/pingcheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "pingcheck end-to-end"; grep -E '^(bus|store|module|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "pingcheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "pingcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "6. discord module end-to-end (discordcheck)"
# Plan D's module, driven through grpcmodule and a real module.Manager. What
# it asserts is offline by default — the bot token comes from Core over
# CoreService.GetSecret under exactly "discord.bot_token", a missing token is
# a clean Start failure that Core survives with the module marked failed, no
# token reaches the error Core receives, and Stop leaves no process behind.
# Discord itself is only contacted when NEXUSCORE_DISCORD_BOT_TOKEN is set;
# discordcheck self-skips that part otherwise, like the pgstore test does
# without NEXUSCORE_DATABASE_URL.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/discordcheck$EXE" nexuscore/core/cmd/discordcheck >>"$OUT" 2>&1; then
  if "$BINDIR/discordcheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "discordcheck end-to-end"; grep -E '^(no-token|bogus-token|live|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "discordcheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "discordcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "7. telegram module end-to-end (telegramcheck)"
# Plan E's module, driven through grpcmodule and a real module.Manager. What it
# asserts is offline by default — HealthCheck reports unhealthy before Start
# (polling, not process liveness), the bot token comes from Core over
# CoreService.GetSecret under exactly "telegram.bot_token", a missing token is a
# clean Start failure that Core survives with the module marked failed, no token
# (nor its secret half — Telegram puts it in the request path) reaches the error
# Core receives, and Stop leaves no process behind. Telegram itself is only
# contacted when NEXUSCORE_TELEGRAM_BOT_TOKEN is set; telegramcheck self-skips
# that part otherwise, like step 6 does for Discord.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/telegramcheck$EXE" nexuscore/core/cmd/telegramcheck >>"$OUT" 2>&1; then
  if "$BINDIR/telegramcheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "telegramcheck end-to-end"; grep -E '^(no-start|no-token|bogus-token|live|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "telegramcheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "telegramcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "8. ai module end-to-end (aicheck)"
# Plan F's module, driven through grpcmodule and a real module.Manager. Unlike
# steps 6 and 7 this covers the *whole* loop offline, because the module is
# provider-agnostic: aicheck serves a fake OpenAI-compatible endpoint on
# loopback, points the module at it, publishes module.ai.completion_request on
# Core's real bus and requires module.ai.completion_result back — on the bus and
# in the store, correlated with the request. It also asserts HealthCheck is
# unhealthy before Start, that a missing NEXUSCORE_AI_BASE_URL and a missing
# ai.api_key are each clean Start failures Core survives, that a provider 500
# becomes a failed result event rather than silence, and that an API key the
# provider echoes back never reaches that event. A real provider is contacted
# only when NEXUSCORE_AI_TEST_BASE_URL / _MODEL / _API_KEY are set; aicheck
# self-skips that part otherwise, like steps 6 and 7 do.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/aicheck$EXE" nexuscore/core/cmd/aicheck >>"$OUT" 2>&1; then
  if "$BINDIR/aicheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "aicheck end-to-end"; grep -E '^(no-start|no-config|no-key|round-trip|failure|live|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "aicheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "aicheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "9. obsidian module end-to-end (obsidiancheck)"
# Plan G's module, driven through grpcmodule and a real module.Manager. Unlike
# steps 6-8 there is nothing to opt into: this module's outside dependency is
# the filesystem, so obsidiancheck creates a real vault folder in the OS temp
# directory and drives the whole loop against it. It asserts HealthCheck is
# unhealthy before Start; that a missing and an unusable
# NEXUSCORE_OBSIDIAN_VAULT_PATH are each clean Start failures Core survives;
# that a change made in the vault by anything else becomes a
# module.obsidian.note_changed event on Core's real bus and in the store,
# including in a folder created after Start; that a module.obsidian.write_request
# writes the note atomically and publishes nothing back (the self-write guard,
# without which any note-driven rule loops forever) while a later external edit
# of that same note is published; that a request naming a path outside the vault
# writes nothing; that HealthCheck goes unhealthy when the vault disappears; and
# that Stop leaves no module process behind.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/obsidiancheck$EXE" nexuscore/core/cmd/obsidiancheck >>"$OUT" 2>&1; then
  if "$BINDIR/obsidiancheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "obsidiancheck end-to-end"; grep -E '^(no-start|no-config|watch|subfolder|write|no-echo|containment|vault-gone|clean-stop|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "obsidiancheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "obsidiancheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "10. notepadpp module end-to-end (notepadppcheck)"
# Plan H's module, driven through grpcmodule and a real module.Manager. Like
# step 9 there is nothing to opt into: this module's outside dependency is the
# filesystem, so notepadppcheck creates a real folder in the OS temp directory
# and drives the whole loop against it. Notepad++ itself is never involved —
# at this tier the module is deliberately a plain folder watcher, which is also
# why this step runs on a Linux host even though Windows is the target.
# It asserts HealthCheck is unhealthy before Start; that a missing and an
# unusable NEXUSCORE_NOTEPADPP_FOLDER_PATH are each clean Start failures Core
# survives; that a change made in the folder by anything else becomes a
# module.notepadpp.file_changed event on Core's real bus and in the store,
# including in a folder created after Start; that a
# module.notepadpp.write_request writes the file atomically and publishes
# nothing back (the self-write guard, without which any file-driven rule loops
# forever) while a later external edit of that same file is published; that a
# request naming a path outside the watched folder writes nothing; that
# HealthCheck goes unhealthy when the folder disappears; and that Stop leaves no
# module process behind.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/notepadppcheck$EXE" nexuscore/core/cmd/notepadppcheck >>"$OUT" 2>&1; then
  if "$BINDIR/notepadppcheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "notepadppcheck end-to-end"; grep -E '^(no-start|no-config|watch|subfolder|write|no-echo|containment|folder-gone|clean-stop|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "notepadppcheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "notepadppcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "11. rule engine end-to-end (rulescheck)"
# Plan I's rule engine. Unlike steps 5-10 there is no module and no process
# boundary: the engine is Core code, so rulescheck stands up the real event bus
# and the real memstore in one process and drives the engine against them.
# Nothing to opt into and nothing to skip. It asserts that a topic-pattern rule
# republishes the payload byte-for-byte on its action topic — on the bus and in
# the store, so the event history matches what the stream announced; that a
# payload field condition narrows one topic to one of three payloads; that a
# disabled rule is stored, listed and never fires; that Reload() picks up a
# rule created after start and drops one deleted; that the optional reload
# interval does the same with nobody calling Reload; that a self-feeding rule
# (its action topic matches its own pattern) stops at the chain-depth bound
# instead of running forever; that Publish never blocks even with the engine
# wedged inside a slow action, which is the plan's one hard constraint; that a
# notify action reaches its callback; and that Close stops evaluation.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/rulescheck$EXE" nexuscore/core/cmd/rulescheck >"$OUT" 2>&1; then
  if "$BINDIR/rulescheck$EXE" >"$OUT" 2>&1; then
    ok "rulescheck end-to-end"
    grep -E '^(topic-match|field-match|disabled|reload|poll|chain-depth|non-blocking|notify|clean-stop|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "rulescheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "rulescheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "12. scheduler end-to-end (schedulercheck)"
# Plan J's scheduler. Like step 11 there is no module and no process boundary:
# the scheduler is Core code, so schedulercheck stands up the real event bus and
# the real memstore in one process and drives it against them. Nothing to opt
# into and nothing to skip — its only outside dependency is the clock, which is
# also why it is the one harness here that spends most of its time waiting.
#
# It asserts that a stored schedule becomes a cron entry and that entry becomes
# an event on exactly the topic the convention promises ("scheduler.<name>.fired"),
# with the schedule's name, id, expression and firing time in the payload and a
# distinct event id each time; that the event is persisted as well as published,
# so the history matches what the stream announced; that a rule on "scheduler.*"
# turns a firing into a module request, which is the composition the plan's
# Constraints describe and the one thing neither package proves alone; that a
# disabled schedule is stored, listed and never fires; that Reload restarts
# **only** the affected timer, leaving an unchanged schedule's next firing time
# exactly where it was — the plan's step 4, and the difference between a reload
# and a day's delay; that the optional poll picks up a schedule with nobody
# calling Reload; that a firing whose store write fails *and* one whose store
# write panics each leave the other schedules running, which is the plan's one
# hard constraint; that a name which would redraw the topic namespace and an
# interval below the one-second floor are both refused on write; and that Stop
# cancels every timer and the poll with nothing firing after it.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/schedulercheck$EXE" nexuscore/core/cmd/schedulercheck >"$OUT" 2>&1; then
  if "$BINDIR/schedulercheck$EXE" >"$OUT" 2>&1; then
    ok "schedulercheck end-to-end"
    grep -E '^(fires|persisted|rule-answers|disabled|reload|poll|contained|validation|clean-stop|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "schedulercheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "schedulercheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "13. task manager end-to-end (taskcheck)"
# Plan K's task manager. It sits between the two harness shapes above: the store
# is Core code like the rule engine's, but the feature only exists because a
# *module* can reach it, so a check that never crossed the wire would prove the
# store works and leave the contract untested. taskcheck therefore stands up the
# real bus, the real memstore and a real module.Manager, registers real
# grpcmodule.Proxy instances with no spawn command (the supported "the module
# process is managed out of band" shape), and calls CoreService over a genuine
# gRPC connection with the generated client stubs. Everything on Core's side is
# the real thing; only the caller is local, which is the "fake caller" Plan K
# sanctions building against while no module reports task status yet. Nothing to
# opt into and nothing to skip — its only outside dependency is a loopback port.
#
# It asserts that a module with no task id opens a task and Core assigns the id,
# the owner and the timestamps; that reporting against that id moves the same
# task rather than opening a second one, pending -> running -> done, into the
# store the Core is actually using; that a failed report carries its reason and
# any later status clears it, so a task can never read "running" while holding
# the previous attempt's error; that a module cannot move another module's task
# and is told NotFound rather than PermissionDenied, so nothing leaks about
# tasks it does not own; that the proto3 zero-value status is refused rather
# than defaulted to "pending" and writes nothing; that ListTasks narrows by
# module and by status, newest first; and the plan's one hard constraint — that
# a module which never reports task status starts, publishes, saves records and
# runs with no task ever created.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/taskcheck$EXE" nexuscore/core/cmd/taskcheck >"$OUT" 2>&1; then
  if "$BINDIR/taskcheck$EXE" >"$OUT" 2>&1; then
    ok "taskcheck end-to-end"
    grep -E '^(opens|advances|failure|scoping|status-req|filters|silent|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "taskcheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "taskcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "14. cluster manager end-to-end (clustercheck)"
# Plan L's cluster manager. It is the first part here with no second process on
# the other side of anything — the networking is explicitly Part M's — so the
# harness is shaped around what can still be proved with one node: the parsing
# is driven in process, and the two claims that need the wired-up program are
# driven against a real Core binary this step builds and spawns.
#
# It asserts that an unset NEXUSCORE_ROLE is client-only with no peers, so a
# single-node Core needs no configuration to be correct; that all three roles
# load with case and spacing tolerated and no synonym accepted, because a second
# name for a role is a second vocabulary; that an unrecognized role stops the
# Core at boot with the variable and the three valid values named and the
# listener never opened, since a typo that silently demoted a server to a client
# would surface only as data nobody kept; that NEXUSCORE_PEERS splits like the
# CORS allowlist but refuses a repeated address, and that each peer arrives with
# its role and last-seen unknown rather than guessed; that the Manager hands out
# a copy of its peer list and carries no mutator at all, which is "changing role
# requires a restart" written where it cannot rot; that the running Core logs
# its role and its peers before it serves; and the part's hard constraint — that
# a fully started Core with two peers configured, one of them a listener this
# harness owns and watches, connects to neither.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/clustercheck$EXE" nexuscore/core/cmd/clustercheck >>"$OUT" 2>&1; then
  if "$BINDIR/clustercheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "clustercheck end-to-end"
    grep -E '^(default|roles|rejects|peers|read-only|startup|no-dial|boot-refused|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "clustercheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "clustercheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "15. sync manager end-to-end (synccheck)"
# Plan M's Sync Manager, and the first check here that cannot prove its subject
# on its own — the plan says so rather than this discovering it. Replication
# needs a second node the way pgstore needed a real PostgreSQL, so the harness
# is in two halves and only the first always runs.
#
# The offline half needs nothing but the Core binary this step builds. It
# asserts the decision the whole part exists to make — that a server+aggregate
# node keeps a row for a module it does not run, which a server node does not,
# so the third role has behaviour rather than a second spelling — and that no
# publication is even capable of selecting a local-only row. Then it starts
# three Cores that must refuse to start: a client-only node asked to sync, a
# memstore node asked to sync, and a node whose peer address is the "host:port"
# form Part L's own documentation used, now that a peer address is a database.
# Each must name what is wrong and never open its listener, because a node told
# to replicate that quietly did not is one whose missing data nobody notices.
#
# The two-node half runs when NEXUSCORE_SYNC_TEST_DB_A and
# NEXUSCORE_SYNC_TEST_DB_B are both set to *separate* PostgreSQL 15+ databases
# with deploy/migrations applied and wal_level = logical. It starts two real
# Core processes, one against each, with one module in common and one each that
# the other does not run, and lets them build their own publications and
# subscriptions. Then it writes rows on A and watches B: the shared module's row
# arrives, the publisher-only module's does not, a global row arrives whatever B
# runs, and neither local-only row arrives at all. It restarts B and requires
# the subscription to be reported unchanged — one re-created on every boot would
# silently lose whatever happened in the gap — restarts it again as
# server+aggregate and requires the module it does not run to start arriving,
# and finally runs the same node with sync switched off and requires that it
# creates nothing. It also plants a password in an unreachable peer, which
# proves two things at once: one peer being down does not stop the others, and
# no peer's credential reaches the log.
#
# Without those two variables the harness prints SKIP and says what went
# unchecked, rather than passing quietly.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/synccheck$EXE" nexuscore/core/cmd/synccheck >>"$OUT" 2>&1; then
  if "$BINDIR/synccheck$EXE" -core "$BINDIR/nexuscore$EXE" >"$OUT" 2>&1; then
    ok "synccheck end-to-end"
    grep -E '^(decision|refuses-|publishes|peer-secret|subscribes|replicates|filtered|local-only|idempotent|aggregate|sync-off|SKIP|PASS| )' "$OUT" | sed 's/^/      /'
  else
    bad "synccheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "synccheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "16. workflow engine end-to-end (workflowcheck)"
# Plan N's workflow engine. Like steps 11 and 12 there is no module and no
# process boundary — the engine is Core code — but unlike them a step is a
# *conversation*, so workflowcheck plays the module half itself: it subscribes
# to a module's request topic on the real bus and answers on the result topic
# using the correlation convention modules/ai/payload.go implements (event_id
# echoes the request event's id). That is the only way to prove the thing the
# plan is actually about, which is that a step waits for the right answer and
# the next step depends on it. Nothing to opt into and nothing to skip.
#
# It asserts that a trigger match starts a run and dispatches its steps on
# "module.<id>.<action>_request" — the topics modules already implement, which
# is the plan's first constraint and the reason no second control path exists;
# that the triggering payload is carried through byte-for-byte, the same bargain
# a rule action makes; that a confirmed step gates the next one, with ok:false
# stopping the chain and ok:true continuing it; that a result answering a
# *different* request does not end the wait, so two runs asking one module
# cannot take each other's answers; that a module nothing is listening for is a
# failed step within its timeout rather than a hang, which is the plan's fourth
# constraint; that an on_failure branch and an "always" step both run while the
# run still reads failed, because compensation happening does not mean the
# failure did not; that the run record says "step 2 of 3" *while* it is on step
# 2, which is what makes plan N step 5 mean anything after a crash; that a run
# left in flight by a previous process is abandoned as failed with the step it
# reached preserved — the documented policy, not resumed and not forgotten;
# that a wedged run blocks neither Publish nor another workflow and that Close
# cancels it rather than waiting out its timeout, which is the plan's second
# constraint; and that the engine ignores its own events, so a workflow
# triggering on "module.*" does not feed itself forever.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/workflowcheck$EXE" nexuscore/core/cmd/workflowcheck >"$OUT" 2>&1; then
  if "$BINDIR/workflowcheck$EXE" >"$OUT" 2>&1; then
    ok "workflowcheck end-to-end"
    grep -E '^(fire-forget|confirmed|correlation|timeout|branching|in-progress|restart|non-blocking|clean-stop|self-trigger|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "workflowcheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "workflowcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "17. known defects (defectcheck)"
# docs/KNOWN_BUGS.md, executed. Every entry there makes a factual claim about
# how this system behaves, and claims rot — some were written against an older
# Core, some were fixed in passing, some were inherited from a superseded
# document nobody re-checked. This provokes each one on purpose.
#
# Two kinds of check, and both can fail:
#   FIXED — the defect must not happen any more. A failure means a fix was undone.
#   OPEN  — the defect must still happen. A failure means it was fixed somewhere
#           and KNOWN_BUGS.md now overstates what is broken, which is as
#           misleading as understating it.
#
# Defects that need a real PostgreSQL, a real Windows host or a real network
# are printed as NOT CHECKED with the reason rather than silently omitted.
#
# Four of the checks read repository files rather than running Core: KB-29 and
# KB-30 are defects *in the tooling and the prose*, and the reason those two
# rotted for as long as they did is that nothing executed them. A claim in
# OPERATIONS.md that contradicts core/internal/api is now a failing check.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/defectcheck$EXE" nexuscore/core/cmd/defectcheck >"$OUT" 2>&1; then
  if "$BINDIR/defectcheck$EXE" >"$OUT" 2>&1; then
    ok "defectcheck"; grep -E '^(KB-|PASS|NOT CHECKED)' "$OUT" | sed 's/^/      /'
  else
    bad "defectcheck"; sed 's/^/      /' "$OUT"
  fi

  # KB-35, and it has to be asserted from outside defectcheck because it is
  # about what defectcheck does when it cannot find the repository at all.
  #
  # Four checks read repository files by relative path. When the go.work walk
  # failed, those reads ran in whatever directory the process started in and
  # their "no such file" was printed under `KB-29 FIXED FAIL` — which reads as
  # *a fix was undone*. Three green fixes looked like regressions. That is
  # KB-29's own defect (a harness that fails a green tree and blames the wrong
  # thing) inside the tool that adjudicates KB-29.
  #
  # So: run it somewhere with no repository above it and require a refusal —
  # exit 2, distinct from 1 = "a check did not hold" — that names the fix.
  ELSEWHERE="$(mktemp -d)"
  REPO_ROOT="$PWD"   # captured before any cd; $PWD inside the subshell is ELSEWHERE
  ( cd "$ELSEWHERE" && env -u NEXUSCORE_REPO_ROOT "$BINDIR/defectcheck$EXE" ) >"$OUT" 2>&1
  rc=$?
  if [ "$rc" -eq 2 ] && grep -q 'NEXUSCORE_REPO_ROOT' "$OUT" && ! grep -q 'FIXED FAIL' "$OUT"; then
    ok "defectcheck refuses to run without a repository root, instead of reporting fake regressions"
  else
    bad "defectcheck outside the repo: exit $rc, want 2 with an actionable message and no FAIL lines"
    sed 's/^/      /' "$OUT"
  fi

  # And the escape hatch works, so the refusal is not a dead end.
  ( cd "$ELSEWHERE" && NEXUSCORE_REPO_ROOT="$REPO_ROOT" "$BINDIR/defectcheck$EXE" ) >"$OUT" 2>&1 \
    && ok "defectcheck honours NEXUSCORE_REPO_ROOT from an unrelated directory" \
    || { bad "defectcheck with NEXUSCORE_REPO_ROOT set"; sed 's/^/      /' "$OUT"; }
  rm -rf "$ELSEWHERE"
else
  bad "defectcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "18. http smoke test"
if command -v curl >/dev/null && command -v openssl >/dev/null; then
  if ./smoke-test.sh >"$OUT" 2>&1; then
    ok "smoke-test.sh"; grep -E '^(PASS|FAIL|== )' "$OUT" | sed 's/^/      /'
  else
    bad "smoke-test.sh"; sed 's/^/      /' "$OUT"
  fi
else
  echo "SKIP  smoke-test.sh (needs curl + openssl)"
fi

step "19. web dashboard (Plan C)"
# The web/ dashboard is a standalone Vite + React app that talks to the Core
# only over HTTP/SSE. Verify its own unit tests (SSE frame parser + payload
# formatting) and that it builds to a static bundle. Self-skips without npm or
# without web/, exactly like step 18 self-skips without curl/openssl.
if ! command -v npm >/dev/null 2>&1; then
  echo "SKIP  web dashboard (needs npm)"
elif [ ! -d web ]; then
  echo "SKIP  web dashboard (web/ not present)"
else
  if [ ! -d web/node_modules ]; then
    echo "      installing web deps (first run only)…"
    ( cd web && npm install --no-audit --no-fund --loglevel=error ) >"$OUT" 2>&1
  fi
  if [ -d web/node_modules ]; then
    if ( cd web && npm test ) >"$OUT" 2>&1; then
      ok "web unit tests (npm test)"; grep -E '^# (tests|pass|fail)' "$OUT" | sed 's/^/      /'
    else
      bad "web unit tests (npm test)"; sed 's/^/      /' "$OUT"
    fi
    if ( cd web && npm run build ) >"$OUT" 2>&1; then
      ok "web build (npm run build)"; grep -E 'built in|dist/' "$OUT" | sed 's/^/      /'
    else
      bad "web build (npm run build)"; sed 's/^/      /' "$OUT"
    fi
  else
    bad "web npm install (node_modules missing after install)"; sed 's/^/      /' "$OUT"
  fi
fi

step "20. whole-system scenarios (scenario-test.sh)"
# Every step above starts one component and proves one contract. This one
# starts the whole thing and asks what an operator asks: can two bots built
# from one module template run side by side with separate credentials; does an
# inbound event reach one named instance and not the other; is a second copy of
# this Core refused; does a lock left by a process that died block the next
# start.
#
# It exists because both KB-45 and KB-46 were invisible to every other step.
# Each component was correct on its own terms; what was wrong was the agreement
# between them — Core enforced a module's namespace from configuration while
# the module answered from a compile-time constant, and nothing owned the
# question "am I already running". A suite made only of unit and per-component
# checks cannot see either.
if [ -x ./scenario-test.sh ]; then
  if ./scenario-test.sh >"$OUT" 2>&1; then
    ok "scenario-test.sh"; grep -E '^(PASS|==)' "$OUT" | sed 's/^/      /'
  else
    bad "scenario-test.sh"; sed 's/^/      /' "$OUT"
  fi
else
  echo "SKIP  scenario-test.sh (not present or not executable)"
fi

echo

step "21. one executable, end to end (onecheck)"
# The only step that runs the *shipping* configuration: one binary, no module
# binaries, no NEXUSCORE_MODULE_*_COMMAND, no Vite, and a settings file instead
# of an environment. Everything else here configures its way around whichever
# part it is testing, so all twenty can pass while the thing an operator
# actually unzips does not start.
#
# It leaves a Core log in test-logs/, because the failure it catches is a module
# that did not come up and the reason is always in the log.
BINDIR="$(mktemp -d)"
EXE="$(go env GOEXE)"
if go build -o "$BINDIR/nexuscore$EXE" nexuscore/core/cmd/nexuscore >"$OUT" 2>&1 \
   && go build -o "$BINDIR/onecheck$EXE" nexuscore/core/cmd/onecheck >>"$OUT" 2>&1; then
  if "$BINDIR/onecheck$EXE" -core "$BINDIR/nexuscore$EXE" -logs "$PWD/test-logs" >"$OUT" 2>&1; then
    ok "onecheck end-to-end"
    grep -E '^(boots|settings|dashboard|auth|modules|scenario|reply|transfer|log|PASS)' "$OUT" | sed 's/^/      /'
  else
    bad "onecheck end-to-end"; sed 's/^/      /' "$OUT"
  fi
else
  bad "onecheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

echo

step "22. windows process reaping (windows_test.ps1)"
# KB-7's Windows half: the job object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
# that takes a spawned module down with a force-killed Core. Nothing else here
# can see it — Windows has no SIGTERM, so `taskkill /F`, closing the console and
# ending the task from Task Manager are the *normal* ways Core dies there, and
# they are exactly the paths no Go code runs on.
#
# It was a manual script for as long as the suite ran on Linux, and it went
# stale unnoticed: it built `ping.exe` from a package that had become a library,
# so it failed at its second check and proved nothing for however long that was
# (KB-63). Running it here is what stops that happening twice.
#
# Skips off Windows, and skips without powershell, like steps 18 and 19 skip
# without curl and npm.
if [ "$(go env GOOS)" != "windows" ]; then
  echo "SKIP  windows_test.ps1 (GOOS=$(go env GOOS); the job object needs a Windows host)"
elif ! command -v powershell >/dev/null 2>&1; then
  echo "SKIP  windows_test.ps1 (powershell is not on PATH)"
elif [ ! -f ./scripts/manual/windows_test.ps1 ]; then
  echo "SKIP  windows_test.ps1 (not present)"
else
  if powershell -ExecutionPolicy Bypass -File ./scripts/manual/windows_test.ps1 >"$OUT" 2>&1; then
    ok "windows_test.ps1"; grep -E '^(PASS|==)' "$OUT" | sed 's/^/      /'
  else
    bad "windows_test.ps1"; sed 's/^/      /' "$OUT"
  fi
fi

echo "========================================"
echo "  TOTAL: $pass passed, $fail failed"
echo "========================================"
[ "$fail" -eq 0 ]
