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
#   7. http smoke   — smoke-test.sh (admin API + CORS preflight), if curl + openssl
#   8. web dash     — Plan C dashboard: npm unit tests + production build, if npm
#
# Optional: set NEXUSCORE_DATABASE_URL (with 0001_init.sql and
# 0002_module_records.sql applied) to also run the pgstore integration test in
# step 4 — otherwise it self-skips.
#
# Optional: set NEXUSCORE_DISCORD_BOT_TOKEN (and optionally
# NEXUSCORE_DISCORD_TEST_CHANNEL_ID) to also run step 6's live Discord checks
# against the real Gateway — otherwise they self-skip and step 6 stays offline.
#
# Needs: go 1.22+. curl + openssl are only needed for step 7.
# Exit code is 0 only if every check passed.
set -u

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

PKGS="nexuscore/core/... nexuscore/proto/... nexuscore/modules/ping/... nexuscore/modules/discord/..."
FMT_DIRS="core proto modules"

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
run "cross-compile linux"    env GOOS=linux   go build nexuscore/core/... nexuscore/modules/ping/... nexuscore/modules/discord/...
run "cross-compile windows"  env GOOS=windows go build nexuscore/core/... nexuscore/modules/ping/... nexuscore/modules/discord/...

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

step "7. http smoke test"
if command -v curl >/dev/null && command -v openssl >/dev/null; then
  if ./smoke-test.sh >/tmp/autotest.out 2>&1; then
    ok "smoke-test.sh"; grep -E '^(PASS|FAIL|== )' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "smoke-test.sh"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  echo "SKIP  smoke-test.sh (needs curl + openssl)"
fi

step "8. web dashboard (Plan C)"
# The web/ dashboard is a standalone Vite + React app that talks to the Core
# only over HTTP/SSE. Verify its own unit tests (SSE frame parser + payload
# formatting) and that it builds to a static bundle. Self-skips without npm or
# without web/, exactly like step 7 self-skips without curl/openssl.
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
