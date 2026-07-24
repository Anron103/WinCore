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
#   4. go test      — unit + integration tests (store, grpcmodule, proxy loop)
#   5. grpc e2e     — build ping, run pingcheck (real cross-process gRPC loop)
#   6. http smoke   — smoke-test.sh (admin API), if curl + openssl are present
#
# Optional: set NEXUSCORE_DATABASE_URL (with 0001_init.sql and
# 0002_module_records.sql applied) to also run the pgstore integration test in
# step 4 — otherwise it self-skips.
#
# Needs: go 1.22+. curl + openssl are only needed for step 6.
# Exit code is 0 only if every check passed.
set -u

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

PKGS="nexuscore/core/... nexuscore/proto/... nexuscore/modules/ping/..."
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
run "cross-compile linux"    env GOOS=linux   go build nexuscore/core/... nexuscore/modules/ping/...
run "cross-compile windows"  env GOOS=windows go build nexuscore/core/... nexuscore/modules/ping/...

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

step "6. http smoke test"
if command -v curl >/dev/null && command -v openssl >/dev/null; then
  if ./smoke-test.sh >/tmp/autotest.out 2>&1; then
    ok "smoke-test.sh"; grep -E '^(PASS|FAIL|== )' /tmp/autotest.out | sed 's/^/      /'
  else
    bad "smoke-test.sh"; sed 's/^/      /' /tmp/autotest.out
  fi
else
  echo "SKIP  smoke-test.sh (needs curl + openssl)"
fi

echo
echo "========================================"
echo "  TOTAL: $pass passed, $fail failed"
echo "========================================"
[ "$fail" -eq 0 ]
