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
#   4. go test      — unit + integration tests (store, grpcmodule, proxy loop,
#                     Plan C CORS preflight for admin routes)
#   5. grpc e2e     — build ping, run pingcheck (real cross-process gRPC loop)
#   6. discord e2e  — build discord, run discordcheck (Plan D module contract)
#   7. telegram e2e — build telegram, run telegramcheck (Plan E module contract)
#   8. ai e2e       — build ai, run aicheck (Plan F module contract + the full
#                     completion_request -> completion_result loop, offline)
#   9. obsidian e2e — build obsidian, run obsidiancheck (Plan G module contract +
#                     the full watch/write loop against a real folder, offline)
#  10. notepadpp e2e— build notepadpp, run notepadppcheck (Plan H module contract
#                     + the full watch/write loop against a real folder, offline)
#  11. http smoke   — smoke-test.sh (admin API + CORS preflight), if curl + openssl
#  12. web dash     — Plan C dashboard: npm unit tests + production build, if npm
#
# Optional: set NEXUSCORE_DATABASE_URL (with 0001_init.sql and
# 0002_module_records.sql applied) to also run the pgstore integration test in
# step 4 — otherwise it self-skips.
#
# Optional: set NEXUSCORE_DISCORD_BOT_TOKEN (and optionally
# NEXUSCORE_DISCORD_TEST_CHANNEL_ID) to also run step 6's live Discord checks
# against the real Gateway — otherwise they self-skip and step 6 stays offline.
# Likewise NEXUSCORE_TELEGRAM_BOT_TOKEN (and optionally
# NEXUSCORE_TELEGRAM_TEST_CHAT_ID) for step 7's live Telegram checks, and
# NEXUSCORE_AI_TEST_BASE_URL + NEXUSCORE_AI_TEST_MODEL +
# NEXUSCORE_AI_TEST_API_KEY for step 8's live provider check.
#
# Steps 9 and 10 have no live half to opt into and never skip: those two
# modules' outside dependency is the filesystem, so each harness creates a real
# folder and the whole loop runs offline by construction.
#
# Needs: go 1.22+. curl + openssl are only needed for step 11.
# Exit code is 0 only if every check passed.
set -u

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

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
  if "$@" >/tmp/autotest.out 2>&1; then ok "$name"; else bad "$name"; sed 's/^/      /' /tmp/autotest.out; fi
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
if go build -o "$BINDIR/ping$EXE" nexuscore/modules/ping >/tmp/autotest.out 2>&1 \
   && go build -o "$BINDIR/pingcheck$EXE" nexuscore/core/cmd/pingcheck >>/tmp/autotest.out 2>&1; then
  if "$BINDIR/pingcheck$EXE" -ping "$BINDIR/ping$EXE" >/tmp/autotest.out 2>&1; then
    ok "pingcheck end-to-end"; grep -E '^(bus|store|module|PASS)' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "pingcheck end-to-end"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  bad "pingcheck build"; sed 's/^/      /' /tmp/autotest.out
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
if go build -o "$BINDIR/discord$EXE" nexuscore/modules/discord >/tmp/autotest.out 2>&1 \
   && go build -o "$BINDIR/discordcheck$EXE" nexuscore/core/cmd/discordcheck >>/tmp/autotest.out 2>&1; then
  if "$BINDIR/discordcheck$EXE" -discord "$BINDIR/discord$EXE" >/tmp/autotest.out 2>&1; then
    ok "discordcheck end-to-end"; grep -E '^(no-token|bogus-token|live|PASS)' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "discordcheck end-to-end"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  bad "discordcheck build"; sed 's/^/      /' /tmp/autotest.out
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
if go build -o "$BINDIR/telegram$EXE" nexuscore/modules/telegram >/tmp/autotest.out 2>&1 \
   && go build -o "$BINDIR/telegramcheck$EXE" nexuscore/core/cmd/telegramcheck >>/tmp/autotest.out 2>&1; then
  if "$BINDIR/telegramcheck$EXE" -telegram "$BINDIR/telegram$EXE" >/tmp/autotest.out 2>&1; then
    ok "telegramcheck end-to-end"; grep -E '^(no-start|no-token|bogus-token|live|PASS)' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "telegramcheck end-to-end"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  bad "telegramcheck build"; sed 's/^/      /' /tmp/autotest.out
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
if go build -o "$BINDIR/ai$EXE" nexuscore/modules/ai >/tmp/autotest.out 2>&1 \
   && go build -o "$BINDIR/aicheck$EXE" nexuscore/core/cmd/aicheck >>/tmp/autotest.out 2>&1; then
  if "$BINDIR/aicheck$EXE" -ai "$BINDIR/ai$EXE" >/tmp/autotest.out 2>&1; then
    ok "aicheck end-to-end"; grep -E '^(no-start|no-config|no-key|round-trip|failure|live|PASS)' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "aicheck end-to-end"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  bad "aicheck build"; sed 's/^/      /' /tmp/autotest.out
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
if go build -o "$BINDIR/obsidian$EXE" nexuscore/modules/obsidian >/tmp/autotest.out 2>&1 \
   && go build -o "$BINDIR/obsidiancheck$EXE" nexuscore/core/cmd/obsidiancheck >>/tmp/autotest.out 2>&1; then
  if "$BINDIR/obsidiancheck$EXE" -obsidian "$BINDIR/obsidian$EXE" >/tmp/autotest.out 2>&1; then
    ok "obsidiancheck end-to-end"; grep -E '^(no-start|no-config|watch|subfolder|write|no-echo|containment|vault-gone|clean-stop|PASS)' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "obsidiancheck end-to-end"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  bad "obsidiancheck build"; sed 's/^/      /' /tmp/autotest.out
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
if go build -o "$BINDIR/notepadpp$EXE" nexuscore/modules/notepadpp >/tmp/autotest.out 2>&1 \
   && go build -o "$BINDIR/notepadppcheck$EXE" nexuscore/core/cmd/notepadppcheck >>/tmp/autotest.out 2>&1; then
  if "$BINDIR/notepadppcheck$EXE" -notepadpp "$BINDIR/notepadpp$EXE" >/tmp/autotest.out 2>&1; then
    ok "notepadppcheck end-to-end"; grep -E '^(no-start|no-config|watch|subfolder|write|no-echo|containment|folder-gone|clean-stop|PASS)' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "notepadppcheck end-to-end"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  bad "notepadppcheck build"; sed 's/^/      /' /tmp/autotest.out
fi
rm -rf "$BINDIR"

step "11. http smoke test"
if command -v curl >/dev/null && command -v openssl >/dev/null; then
  if ./smoke-test.sh >/tmp/autotest.out 2>&1; then
    ok "smoke-test.sh"; grep -E '^(PASS|FAIL|== )' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "smoke-test.sh"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  echo "SKIP  smoke-test.sh (needs curl + openssl)"
fi

step "12. web dashboard (Plan C)"
# The web/ dashboard is a standalone Vite + React app that talks to the Core
# only over HTTP/SSE. Verify its own unit tests (SSE frame parser + payload
# formatting) and that it builds to a static bundle. Self-skips without npm or
# without web/, exactly like step 11 self-skips without curl/openssl.
if ! command -v npm >/dev/null 2>&1; then
  echo "SKIP  web dashboard (needs npm)"
elif [ ! -d web ]; then
  echo "SKIP  web dashboard (web/ not present)"
else
  if [ ! -d web/node_modules ]; then
    echo "      installing web deps (first run only)…"
    ( cd web && npm install --no-audit --no-fund --loglevel=error ) >/tmp/autotest.out 2>&1
  fi
  if [ -d web/node_modules ]; then
    if ( cd web && npm test ) >/tmp/autotest.out 2>&1; then
      ok "web unit tests (npm test)"; grep -E '^# (tests|pass|fail)' /tmp/autotest.out | sed 's/^/      /'
    else
      bad "web unit tests (npm test)"; sed 's/^/      /' /tmp/autotest.out
    fi
    if ( cd web && npm run build ) >/tmp/autotest.out 2>&1; then
      ok "web build (npm run build)"; grep -E 'built in|dist/' /tmp/autotest.out | sed 's/^/      /'
    else
      bad "web build (npm run build)"; sed 's/^/      /' /tmp/autotest.out
    fi
  else
    bad "web npm install (node_modules missing after install)"; sed 's/^/      /' /tmp/autotest.out
  fi
fi

echo
echo "========================================"
echo "  TOTAL: $pass passed, $fail failed"
echo "========================================"
[ "$fail" -eq 0 ]
