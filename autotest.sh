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
#   5. grpc e2e     — build ping, run pingcheck (real cross-process gRPC loop)
#   6. discord e2e  — build discord, run discordcheck (Plan D module contract)
#   7. telegram e2e — build telegram, run telegramcheck (Plan E module contract)
#   8. ai e2e       — build ai, run aicheck (Plan F module contract + the full
#                     completion_request -> completion_result loop, offline)
#   9. obsidian e2e — build obsidian, run obsidiancheck (Plan G module contract +
#                     the full watch/write loop against a real folder, offline)
#  10. notepadpp e2e— build notepadpp, run notepadppcheck (Plan H module contract
#                     + the full watch/write loop against a real folder, offline)
#  11. rules e2e   — run rulescheck (Plan I rule engine: matching, actions,
#                     reload, chain bound, and Publish never blocking)
#  12. scheduler e2e— run schedulercheck (Plan J scheduler: firing on a cron
#                     entry, the topic convention, targeted reload, a firing
#                     that fails without stopping the rest, and clean Stop)
#  13. tasks e2e   — run taskcheck (Plan K task manager: a module opening and
#                     advancing a task over the real gRPC contract, task
#                     scoping, and a silent module being unaffected)
#  14. defects     — run defectcheck (docs/KNOWN_BUGS.md, executed: every fixed
#                     defect stays fixed, every open one is still real)
#  15. http smoke   — smoke-test.sh (admin API + CORS preflight), if curl + openssl
#  16. web dash     — Plan C dashboard: npm unit tests + production build, if npm
#
# Optional: set NEXUSCORE_DATABASE_URL (with 0001_init.sql,
# 0002_module_records.sql, 0003_rules.sql, 0004_schedules.sql and 0005_tasks.sql
# applied) to also run the pgstore integration tests in step 4 — events, module
# records, rules, schedules and tasks — otherwise they self-skip.
#
# Optional: set NEXUSCORE_DISCORD_BOT_TOKEN (and optionally
# NEXUSCORE_DISCORD_TEST_CHANNEL_ID) to also run step 6's live Discord checks
# against the real Gateway — otherwise they self-skip and step 6 stays offline.
# Likewise NEXUSCORE_TELEGRAM_BOT_TOKEN (and optionally
# NEXUSCORE_TELEGRAM_TEST_CHAT_ID) for step 7's live Telegram checks, and
# NEXUSCORE_AI_TEST_BASE_URL + NEXUSCORE_AI_TEST_MODEL +
# NEXUSCORE_AI_TEST_API_KEY for step 8's live provider check.
#
# Steps 9-14 have no live half to opt into and never skip: the two
# folder modules' outside dependency is the filesystem, so each harness creates
# a real folder, and the rule engine, the scheduler and the task manager have no
# outside dependency at all — the scheduler's only one is the clock, and
# taskcheck's is a loopback port. All of them run offline by construction.
#
# Needs: go 1.22+. curl + openssl are only needed for step 15.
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

PKGS="nexuscore/core/... nexuscore/proto/... nexuscore/modules/ping/... nexuscore/modules/discord/... nexuscore/modules/telegram/... nexuscore/modules/ai/... nexuscore/modules/obsidian/... nexuscore/modules/notepadpp/..."
FMT_DIRS="core proto modules"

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
if go build -o "$BINDIR/ping$EXE" nexuscore/modules/ping >"$OUT" 2>&1 \
   && go build -o "$BINDIR/pingcheck$EXE" nexuscore/core/cmd/pingcheck >>"$OUT" 2>&1; then
  if "$BINDIR/pingcheck$EXE" -ping "$BINDIR/ping$EXE" >"$OUT" 2>&1; then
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
if go build -o "$BINDIR/discord$EXE" nexuscore/modules/discord >"$OUT" 2>&1 \
   && go build -o "$BINDIR/discordcheck$EXE" nexuscore/core/cmd/discordcheck >>"$OUT" 2>&1; then
  if "$BINDIR/discordcheck$EXE" -discord "$BINDIR/discord$EXE" >"$OUT" 2>&1; then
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
if go build -o "$BINDIR/telegram$EXE" nexuscore/modules/telegram >"$OUT" 2>&1 \
   && go build -o "$BINDIR/telegramcheck$EXE" nexuscore/core/cmd/telegramcheck >>"$OUT" 2>&1; then
  if "$BINDIR/telegramcheck$EXE" -telegram "$BINDIR/telegram$EXE" >"$OUT" 2>&1; then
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
if go build -o "$BINDIR/ai$EXE" nexuscore/modules/ai >"$OUT" 2>&1 \
   && go build -o "$BINDIR/aicheck$EXE" nexuscore/core/cmd/aicheck >>"$OUT" 2>&1; then
  if "$BINDIR/aicheck$EXE" -ai "$BINDIR/ai$EXE" >"$OUT" 2>&1; then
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
if go build -o "$BINDIR/obsidian$EXE" nexuscore/modules/obsidian >"$OUT" 2>&1 \
   && go build -o "$BINDIR/obsidiancheck$EXE" nexuscore/core/cmd/obsidiancheck >>"$OUT" 2>&1; then
  if "$BINDIR/obsidiancheck$EXE" -obsidian "$BINDIR/obsidian$EXE" >"$OUT" 2>&1; then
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
if go build -o "$BINDIR/notepadpp$EXE" nexuscore/modules/notepadpp >"$OUT" 2>&1 \
   && go build -o "$BINDIR/notepadppcheck$EXE" nexuscore/core/cmd/notepadppcheck >>"$OUT" 2>&1; then
  if "$BINDIR/notepadppcheck$EXE" -notepadpp "$BINDIR/notepadpp$EXE" >"$OUT" 2>&1; then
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

step "14. known defects (defectcheck)"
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
else
  bad "defectcheck build"; sed 's/^/      /' "$OUT"
fi
rm -rf "$BINDIR"

step "15. http smoke test"
if command -v curl >/dev/null && command -v openssl >/dev/null; then
  if ./smoke-test.sh >"$OUT" 2>&1; then
    ok "smoke-test.sh"; grep -E '^(PASS|FAIL|== )' "$OUT" | sed 's/^/      /'
  else
    bad "smoke-test.sh"; sed 's/^/      /' "$OUT"
  fi
else
  echo "SKIP  smoke-test.sh (needs curl + openssl)"
fi

step "16. web dashboard (Plan C)"
# The web/ dashboard is a standalone Vite + React app that talks to the Core
# only over HTTP/SSE. Verify its own unit tests (SSE frame parser + payload
# formatting) and that it builds to a static bundle. Self-skips without npm or
# without web/, exactly like step 15 self-skips without curl/openssl.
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

echo
echo "========================================"
echo "  TOTAL: $pass passed, $fail failed"
echo "========================================"
[ "$fail" -eq 0 ]
