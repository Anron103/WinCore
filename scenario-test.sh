#!/usr/bin/env bash
# scenario-test.sh — the system as a whole, not as parts.
#
# WHY THIS EXISTS
#   Everything else in the suite tests one thing well. autotest.sh steps 5-16
#   each start one component and prove one contract; smoke-test.sh walks the
#   HTTP surface. All of it passes while the system as a whole cannot do the
#   thing it is for, because the failures that matter live *between* the parts:
#
#     - Two instances of one module template could not run at all, because
#       Core enforced the namespace from configuration and each module answered
#       "who am I" with a compile-time constant. Every unit test passed. KB-45.
#     - Two copies of one Core would both spawn the same modules and read the
#       same credentials, and nothing noticed. KB-46.
#
#   Neither is visible from inside one component. This script runs the whole
#   thing and asks the questions an operator asks.
#
# WHAT IT COVERS
#   1. Two instances of one binary, side by side, with separate identities
#   2. Per-instance secrets — one template, two credentials
#   3. Per-instance topics — neither instance can publish as the other
#   4. Storage round-trip — what went on the bus is readable afterwards
#   5. A rule driving a module: an inbound event becomes an outbound request
#   6. Instance locking: a second copy of one Core is refused, by name
#   7. Stale lock recovery: a dead holder does not block the next start
#   8. Backwards compatibility: an unnamed module still uses its historical id
#   9. A file saved in one folder arrives, with its bytes, in the other
#  10. A note written in that folder makes a bot answer what the note says
#
# REQUIRES
#   Go 1.22.x, curl, openssl, and a free port range around 8340. No database,
#   no Docker, no credentials — everything here runs offline against memstore.
#
# RUN, from the repository root
#   ./scenario-test.sh
#
# EXPECTED OUTPUT
#   A PASS line per check and `== scenario-test: N passed, 0 failed ==`.
#   Exit status is the number of failures.

set -uo pipefail

pass=0; fail=0
ok()   { echo "PASS  $1"; pass=$((pass+1)); }
bad()  { echo "FAIL  $1"; [ $# -gt 1 ] && echo "        $2"; fail=$((fail+1)); }
step() { echo; echo "== $1 =="; }

[ -f go.work ] || { echo "scenario-test: run me from the repository root" >&2; exit 2; }
for c in go curl openssl; do
  command -v "$c" >/dev/null 2>&1 || { echo "scenario-test: $c is not on PATH" >&2; exit 2; }
done

# Hermetic: every Core this script starts is configured on its own command line,
# and must not inherit anything. The header above says "no database … everything
# here runs offline against memstore" — this is what makes that true. A
# developer with NEXUSCORE_DATABASE_URL exported for MANUAL_TESTS §8 or §9 would
# otherwise hand it to all six Cores below; an unreachable or malformed URL
# makes Core log "nexuscore: fatal" and exit before binding its port, and every
# check then fails on a connection that never happened. smoke-test.sh carries
# the same guard for the same reason.
for v in $(env | sed -n 's/^\(NEXUSCORE_[A-Za-z0-9_]*\)=.*/\1/p'); do unset "$v"; done

# Nothing on loopback should ever traverse a proxy. A configured http_proxy makes
# curl reach the *proxy* for 127.0.0.1 and return its error page, so a request
# that should have failed with "connection refused" comes back looking like a
# successful HTTP exchange. That is one of the two ways this suite's port check
# reported seven ports busy on a machine with nothing listening on any of them.
# Loopback only, so a real proxy still serves the external calls that need it.
export no_proxy='127.0.0.1,localhost' NO_PROXY='127.0.0.1,localhost'

# Git Bash rewrites an environment value that looks like a POSIX path before a
# native Windows binary sees it, and a base64 key beginning with "/" looks like
# one. `openssl rand -base64 32` produces that about one key in sixty-four, and
# the Core it is handed to then reports
# `NEXUSCORE_SECRETS_KEY is not valid base64` over a key this script generated
# correctly — a run that fails on nothing, roughly one run in ten, and never the
# same step twice. Excluding the one variable is deliberate: every *other*
# NEXUSCORE_ value below really is a POSIX path that must be converted, and
# turning conversion off wholesale (MSYS_NO_PATHCONV=1) breaks all of them.
# Harmless everywhere else — MSYS2 is the only thing that reads it.
export MSYS2_ENV_CONV_EXCL='NEXUSCORE_SECRETS_KEY'

WORK="$(mktemp -d)"
BIN="$WORK/bin"; mkdir -p "$BIN"
CORE_PID=""
FOLDER_CORE_PID=""
INSTANCE_CORE_PID=""
OVERLAP_CORE_PID=""
# Every Core this script starts logs into $WORK, which used to be deleted with
# it — so the one artifact worth reading after a failure was the one thing the
# run destroyed. They are copied out first now, always and not only on failure:
# a passing run's log is what you compare the next failing one against.
LOGDIR="${NEXUSCORE_TEST_LOG_DIR:-$PWD/test-logs}"
cleanup() {
  for pid in "$CORE_PID" "$FOLDER_CORE_PID" "$INSTANCE_CORE_PID" "$OVERLAP_CORE_PID"; do
    [ -n "$pid" ] && kill "$pid" 2>/dev/null
    [ -n "$pid" ] && wait "$pid" 2>/dev/null
  done
  if mkdir -p "$LOGDIR/scenario-test" 2>/dev/null; then
    cp "$WORK"/*.log "$LOGDIR/scenario-test/" 2>/dev/null
    echo "logs: $LOGDIR/scenario-test"
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT INT TERM

EXE="$(go env GOEXE)"
TOKEN="scenario-admin-token"
AUTH="Authorization: Bearer $TOKEN"
PORT=8340
BASE="http://127.0.0.1:$PORT"

# Every port this run will bind, checked before anything is built or started.
#
# Without this the harness has the failure mode MANUAL_TESTS §5.3 describes for
# the web mock: a Core left behind by an earlier run still answers /healthz on
# 8340, step 1 polls it, gets 200, and reports "Core came up" — then every
# assertion afterwards runs against a Core with different configuration and
# different modules. The output is a scatter of unrelated failures with nothing
# naming the cause. Observed once as 33 passed / 5 failed on a tree that gives
# 42 / 0, which is the worst kind of result: not reproducible, and not the code.
#
# **Only a 200 from /healthz counts as busy**, which is the same question the
# rest of this file asks and the only one that matters here.
#
# The first version of this check asked a different question — "did curl exit 7
# (could not connect)?" — and treated anything else as occupied. That oracle is
# wrong. curl's exit code for an unused port is not 7 everywhere: a firewall
# that drops rather than refuses gives 28 (timeout), and an http_proxy in the
# environment makes curl reach the *proxy* successfully and return its error
# page, so it exits 0. Both report every port busy at once. That is exactly what
# happened: all seven "in use" on a Windows box where Get-NetTCPConnection showed
# nothing listening on any of them, and a green suite was blocked by its own
# guard. A check that fails when the tree is fine is worse than no check.
#
# --noproxy is belt and braces: nothing on 127.0.0.1 should ever go through a
# proxy, and if one is configured every curl in this file would otherwise take
# that detour.
busy=""
for off in 0 1 2 3 4 5 6; do
  p=$((PORT+off))
  code="$(curl -s -o /dev/null --noproxy '*' -m 2 -w '%{http_code}' \
          "http://127.0.0.1:$p/healthz" 2>/dev/null)"
  [ "$code" = "200" ] && busy="$busy $p($code)"
done
if [ -n "$busy" ]; then
  echo "scenario-test: a Core is already answering /healthz on:$busy" >&2
  echo "  This run needs $PORT-$((PORT+6)) to itself. Something answered 200 — almost" >&2
  echo "  always a Core left behind by an interrupted run of this script." >&2
  echo "  Unix:    pkill -f nexuscore" >&2
  echo "  Windows: Stop-Process -Name nexuscore,notepadpp,obsidian,ping -ErrorAction SilentlyContinue" >&2
  echo "  Running anyway would test whatever holds the port, not this tree." >&2
  exit 2
fi

step "0. build"
if go build -o "$BIN/nexuscore$EXE" nexuscore/core/cmd/nexuscore 2>"$WORK/build.log" \
   ; then
  ok "built the one binary: Core and every module"
else
  bad "build" "$(head -5 "$WORK/build.log")"
  echo "== cannot continue =="; exit 1
fi

api() { curl -s -m 10 -H "$AUTH" "$@"; }

# ---------------------------------------------------------------------------
step "1-4. two instances of one module template, side by side"
# The scenario: one binary, two configured names — "2-n bots for one app using
# the same module as a template". Each must get its own identity, its own
# secret namespace and its own topics.
NEXUSCORE_LISTEN_ADDR="127.0.0.1:$PORT" \
NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_NODE_ID="scenario" \
NEXUSCORE_INSTANCE_LOCK="$WORK/scenario.lock" \
NEXUSCORE_RULES_ENABLED=1 \
NEXUSCORE_MODULES="bot-alpha,bot-beta" \
NEXUSCORE_MODULE_BOT_ALPHA_COMMAND="$BIN/nexuscore$EXE module ping" \
NEXUSCORE_MODULE_BOT_BETA_COMMAND="$BIN/nexuscore$EXE module ping" \
  "$BIN/nexuscore$EXE" >"$WORK/core.log" 2>&1 &
CORE_PID=$!

up=no
for _ in $(seq 1 40); do
  [ "$(curl -s -o /dev/null -m 2 -w '%{http_code}' "$BASE/healthz" 2>/dev/null)" = "200" ] && { up=yes; break; }
  sleep 0.5
done
if [ "$up" = yes ]; then ok "Core came up with two instances of one template configured"
else bad "Core never answered /healthz" "$(tail -5 "$WORK/core.log")"; echo "== cannot continue =="; exit 1; fi

# Each instance publishes module.<its id>.started at Start. If identity were
# still compiled in, both would have tried module.ping.started and Core would
# have rejected both — which is exactly how this failed before KB-45.
#
# Poll, do not sample once. The listener opens *before* modules are started
# (KB-14, deliberately — so a slow module cannot make Core look down), so
# /healthz answering means the port is up and says nothing about whether any
# module has run yet. Checking immediately reports an empty store and blames
# the module. This harness got that wrong first, which is the whole argument
# for having it: the mistake is only possible when you look at the parts
# together.
events=""
for _ in $(seq 1 30); do
  events="$(api "$BASE/api/v1/events?limit=50")"
  if echo "$events" | grep -q 'module.bot-alpha.started' && echo "$events" | grep -q 'module.bot-beta.started'; then
    break
  fi
  sleep 0.5
done
for id in bot-alpha bot-beta; do
  if echo "$events" | grep -q "module.$id.started"; then
    ok "instance $id published into its own namespace (module.$id.*)"
  else
    bad "no module.$id.started event" \
        "two instances of one binary cannot both be themselves — see KB-45. Log: $(grep -o 'namespace[^"]*' "$WORK/core.log" | head -1)"
  fi
done

# Source is set by Core from the bound identity, never from the payload, so
# this is the check that the two instances are distinguishable downstream.
if echo "$events" | grep -q '"source":"bot-alpha"' && echo "$events" | grep -q '"source":"bot-beta"'; then
  ok "the store records each instance as its own source"
else
  bad "events do not carry distinct sources" "$(echo "$events" | head -c 300)"
fi

step "2. per-instance credentials — one template, two secrets"
for kv in "bot-alpha.api_key:alpha-secret-value" "bot-beta.api_key:beta-secret-value"; do
  k="${kv%%:*}"; v="${kv#*:}"
  code="$(api -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' \
          -d "{\"value\":\"$v\"}" "$BASE/api/v1/secrets/$k")"
  [ "$code" = "204" ] || bad "storing $k returned $code, want 204"
done
listed="$(api "$BASE/api/v1/secrets")"
if echo "$listed" | grep -q 'bot-alpha.api_key' && echo "$listed" | grep -q 'bot-beta.api_key'; then
  ok "each instance has its own credential namespace (<id>.api_key)"
else
  bad "per-instance secrets are not both present" "$listed"
fi
# The API lists names only. A value here would be a credential disclosure.
if echo "$listed" | grep -q 'alpha-secret-value'; then
  bad "GET /api/v1/secrets returned a value, not just names"
else
  ok "the secrets list returns names only, never a value"
fi

# And they went into this run's own file, not the machine-wide default.
#
# The default is "<user config dir>/nexuscore/secrets.enc", shared by every Core
# on the machine. Before NEXUSCORE_SECRETS_PATH was wired up, running this suite
# wrote bot-alpha/bot-beta credentials into the developer's real store — and
# because each run invents a fresh NEXUSCORE_SECRETS_KEY, the entries it left
# behind could never be decrypted again.
if [ -f "$WORK/secrets.enc" ]; then
  ok "the run's credentials went into its own file, not the machine-wide store"
else
  bad "no secrets file in this run's working directory" \
      "the credentials went somewhere else — most likely <user config dir>/nexuscore/secrets.enc, which is the developer's own"
fi

step "3. storage round-trip"
before="$(api "$BASE/api/v1/events?limit=200" | grep -o '"id"' | wc -l | tr -d ' ')"
sig="$(printf '%s' '{"scenario":"round-trip"}' | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
api -o /dev/null -X POST -H "X-NexusCore-Signature: $sig" -H 'Content-Type: application/json' \
    -d '{"scenario":"round-trip"}' "$BASE/api/v1/webhooks/scenario"
sleep 1
after="$(api "$BASE/api/v1/events?limit=200")"
if echo "$after" | grep -q 'webhook.scenario'; then
  ok "an event published over HTTP is stored and readable afterwards"
else
  bad "the webhook event did not reach the store" "had $before events before"
fi

step "4. a rule turns an inbound event into a module request"
# This is the whole point of the system: something arrives, and a module acts.
# The rule engine is the only component that can publish into a module's
# inbound namespace (KB-1), so this is the path a real deployment uses to make
# a bot reply to a message.
rule="$(api -X POST -H 'Content-Type: application/json' -d '{
  "name":"scenario: inbound drives bot-alpha",
  "topic":"webhook.scenario",
  "action":{"kind":"publish","topic":"module.bot-alpha.send_request"}}' "$BASE/api/v1/rules")"
rid="$(echo "$rule" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')"
if [ -n "$rid" ]; then ok "a rule was created over HTTP and is live immediately"
else bad "could not create a rule" "$rule"; fi

if [ -n "$rid" ]; then
  api -o /dev/null -X POST -H "X-NexusCore-Signature: $sig" -H 'Content-Type: application/json' \
      -d '{"scenario":"round-trip"}' "$BASE/api/v1/webhooks/scenario"
  sleep 1
  if api "$BASE/api/v1/events?limit=200" | grep -q 'module.bot-alpha.send_request'; then
    ok "the inbound event became a request addressed to one named instance"
  else
    bad "the rule did not produce module.bot-alpha.send_request" \
        "an event arrived and no module was asked to act on it"
  fi
  # And it addressed *one* of the two instances, not both. Addressing the
  # wrong one, or all of them, is the failure a shared namespace would cause.
  if api "$BASE/api/v1/events?limit=200" | grep -q 'module.bot-beta.send_request'; then
    bad "the rule also reached bot-beta" "instances are not isolated from each other"
  else
    ok "the other instance was not addressed — the two are isolated"
  fi
  api -o /dev/null -X DELETE "$BASE/api/v1/rules/$rid"
fi

step "5. module list reports both instances"
mods="$(api "$BASE/api/v1/modules")"
if echo "$mods" | grep -q 'bot-alpha' && echo "$mods" | grep -q 'bot-beta'; then
  ok "both instances are visible with their own status"
else
  bad "the module list does not show both instances" "$mods"
fi

# ---------------------------------------------------------------------------
step "6. a second copy of this Core is refused, by name"
# The scenario: someone starts the app twice, or a service manager restarts one
# that had not finished exiting. Both copies would run both bots.
out="$(NEXUSCORE_LISTEN_ADDR="127.0.0.1:$((PORT+1))" \
      NEXUSCORE_ADMIN_TOKEN="$TOKEN" NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
      NEXUSCORE_NODE_ID="scenario" NEXUSCORE_INSTANCE_LOCK="$WORK/scenario.lock" \
      NEXUSCORE_MODULES=none \
      "$BIN/nexuscore$EXE" 2>&1)"
rc=$?
if [ "$rc" -ne 0 ] && echo "$out" | grep -q "already running"; then
  ok "a second copy refused to start (exit $rc)"
else
  bad "a second copy started anyway (exit $rc)" "both would run the same modules with the same credentials"
fi
# The message is the whole feature: it must name what to stop.
#
# Compare against the pid in the **lock file**, not against `$!`. On Windows,
# bash (Git Bash/MSYS) reports its own job pid from `$!`, while Go's
# os.Getpid() returns the Win32 pid — different numbers for one process, so
# this check failed on Windows against a message that was entirely correct.
# The lock file is the record both the message and a human read, and it is the
# same number on every platform. Asserting message-vs-record is also the
# stronger check: it is what someone cross-references at 3am.
held_pid="$(sed -n 's/.*"pid"[: ]*\([0-9]*\).*/\1/p' "$WORK/scenario.lock" | head -1)"
if [ -n "$held_pid" ] && echo "$out" | grep -q "pid $held_pid"; then
  ok "the refusal names the pid holding the lock ($held_pid)"
else
  bad "the refusal does not name the holding pid" \
      "lock file records pid '${held_pid:-<unreadable>}'; message was: $(echo "$out" | head -c 240)"
fi

step "7. a dead holder does not block the next start"
# The scenario named directly: "process was ended but stayed in tray". A lock
# left by a process that is gone must be reclaimed, or the app never starts
# again without someone deleting a file — and that habit defeats check 6.
STALE="$WORK/stale.lock"
printf '{"pid":4194301,"node_id":"scenario","host":"gone","listen_addr":"127.0.0.1:1","started_at":"2026-01-01T00:00:00Z"}\n' > "$STALE"
out="$(NEXUSCORE_LISTEN_ADDR="127.0.0.1:$((PORT+2))" \
      NEXUSCORE_ADMIN_TOKEN="$TOKEN" NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
      NEXUSCORE_NODE_ID="scenario" NEXUSCORE_INSTANCE_LOCK="$STALE" \
      NEXUSCORE_MODULES=none \
      timeout 6 "$BIN/nexuscore$EXE" 2>&1)"
if echo "$out" | grep -q "instance lock held"; then
  ok "a lock owned by a dead process was reclaimed"
else
  bad "a stale lock blocked startup" "$(echo "$out" | head -c 300)"
fi

step "8. an unnamed module still uses its historical id"
# Backwards compatibility: a module started by hand, or by a Core that predates
# NEXUSCORE_MODULE_ID, must behave exactly as before rather than have no id.
unset_out="$(env -u NEXUSCORE_MODULE_ID NEXUSCORE_MODULE_ADDR=127.0.0.1:8349 \
             NEXUSCORE_CORE_ADDR=127.0.0.1:1 timeout 2 "$BIN/nexuscore$EXE" module ping 2>&1)"
if echo "$unset_out" | grep -q "ping:"; then
  ok "a module with no id given falls back to its own name"
else
  bad "a module with no NEXUSCORE_MODULE_ID did not start cleanly" "$(echo "$unset_out" | head -c 200)"
fi

# ---------------------------------------------------------------------------
step "9. a file saved in one folder arrives, with its bytes, in the other"
# The first hop of docs/SCENARIO_SPEC.md, and the one thing this system is
# asked for most plainly: write a file in the Notepad++ folder, get a note in
# the Obsidian vault with the same text in it.
#
# Why this check is *here* and not in either module's own tests: each module's
# payloads are correct on their own. What was wrong lived between them —
# file_changed publishes {path, op, size, hash} and write_request consumes
# {path, content}, so a rule wired straight between the two carried a payload
# with no content field at all and Obsidian wrote an **empty note**, with no
# error anywhere. No unit test could see it and none did. docs/SCENARIO_AUDIT.md
# §2.1.
#
# It uses two plain pass-through rules and no payload building, which is only
# possible because read_result names its fields the way write_request does. If
# a later change renames either one, this is the check that says so.
NOTES="$WORK/notes"; VAULT="$WORK/vault"
mkdir -p "$NOTES" "$VAULT"
FPORT=$((PORT+3))
fup=no
FBASE="http://127.0.0.1:$FPORT"
fapi() { curl -s -m 10 -H "$AUTH" "$@"; }

if true; then   # the folder modules are in the Core binary built in step 0
  ok "the folder modules are in the Core binary"

  NEXUSCORE_LISTEN_ADDR="127.0.0.1:$FPORT" \
  NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
  NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
  NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
  NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
  NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
  NEXUSCORE_NODE_ID="scenario-folders" \
  NEXUSCORE_INSTANCE_LOCK="$WORK/folders.lock" \
  NEXUSCORE_RULES_ENABLED=1 \
  NEXUSCORE_SCENARIO_ENABLED=1 \
  NEXUSCORE_MODULES="notepadpp,obsidian" \
  NEXUSCORE_NOTEPADPP_FOLDER_PATH="$NOTES" \
  NEXUSCORE_OBSIDIAN_VAULT_PATH="$VAULT" \
    "$BIN/nexuscore$EXE" >"$WORK/folders.log" 2>&1 &
  FOLDER_CORE_PID=$!

  fup=no
  for _ in $(seq 1 40); do
    [ "$(curl -s -o /dev/null -m 2 -w '%{http_code}' "$FBASE/healthz" 2>/dev/null)" = "200" ] && { fup=yes; break; }
    sleep 0.5
  done
  if [ "$fup" != yes ]; then
    bad "Core with the two folder modules never answered /healthz" "$(tail -5 "$WORK/folders.log")"
  else
    # Both modules must be running, or the rest of this step is measuring
    # nothing. Asked of /api/v1/modules and not of the event stream: unlike the
    # bots, a folder module publishes nothing at Start — its first event is the
    # first change it sees — so waiting for a "started" event here waits
    # forever against a module that is perfectly healthy. The module list is
    # the record Core keeps and a human reads.
    started=no
    for _ in $(seq 1 30); do
      mods="$(fapi "$FBASE/api/v1/modules")"
      echo "$mods" | grep -q '"name":"notepadpp","status":"running"' \
        && echo "$mods" | grep -q '"name":"obsidian","status":"running"' && { started=yes; break; }
      sleep 0.5
    done
    [ "$started" = yes ] && ok "both folder modules are running" \
      || bad "one of the folder modules is not running" "$(tail -8 "$WORK/folders.log")"

    # A saved file is announced, its contents are fetched, and the contents are
    # written into the vault. Two rules, each a plain republish.
    for r in \
      '{"name":"scenario: a saved file is read","topic":"module.notepadpp.file_changed","field":"op","equals":"created","action":{"kind":"publish","topic":"module.notepadpp.read_request"}}' \
      '{"name":"scenario: what was read is written to the vault","topic":"module.notepadpp.read_result","action":{"kind":"publish","topic":"module.obsidian.write_request"}}'
    do
      created="$(fapi -X POST -H 'Content-Type: application/json' -d "$r" "$FBASE/api/v1/rules")"
      echo "$created" | grep -q '"id"' || bad "could not create the transfer rule" "$created"
    done

    printf 'hello world\n' > "$NOTES/handoff.txt"

    got=""
    for _ in $(seq 1 40); do
      [ -f "$VAULT/handoff.txt" ] && got="$(cat "$VAULT/handoff.txt")" && [ -n "$got" ] && break
      sleep 0.5
    done

    if [ ! -f "$VAULT/handoff.txt" ]; then
      bad "nothing arrived in the vault" \
          "the saved file was never announced, never read, or never written. Core log: $(grep -i 'notepadpp\|obsidian\|rules' "$WORK/folders.log" | tail -3)"
    elif [ "$got" != "hello world" ]; then
      # This is the shape of the original defect: the note exists and is empty.
      bad "the note arrived with the wrong contents" \
          "wanted 'hello world', got '${got:-<empty>}' (${#got} bytes) — a payload reached Obsidian with no content field, and it wrote an empty note rather than refusing"
    else
      ok "the file's bytes arrived in the vault"
    fi
  fi
else
  bad "could not build the folder modules" "$(head -5 "$WORK/fbuild.log")"
fi

# ---------------------------------------------------------------------------
step "10. a note written in the folder makes a bot answer"
# The whole scenario in one check: save a note with directives in the Notepad++
# folder, and a message arriving at a bot is answered from it. Nothing is
# configured for this beyond the two transfer rules from step 9 — the note is
# the configuration. docs/SCENARIO_SPEC.md.
#
# The bot is the ping module registered as "bot-alpha" on the first Core, so
# this runs against the *first* Core, which already has that instance and the
# rules engine on. An inbound message is simulated the way check 4 drives a
# module: a webhook plus a rule, because nothing else in a running Core can
# publish into a module's inbound namespace (KB-1).
if [ "$fup" = yes ]; then
  # The note goes into the folder Core is already watching, and the step-9
  # rules turn it into a read_result the scenario engine compiles.
  cat > "$NOTES/bot rules.txt" <<'NOTE'
# bot rules

Anything not a directive is prose and is ignored.

input "foo"
output "bar"

require "tag"
store "quotes"
NOTE

  loaded=no
  for _ in $(seq 1 40); do
    grep -q 'scenario: loaded' "$WORK/folders.log" && { loaded=yes; break; }
    sleep 0.5
  done
  if [ "$loaded" != yes ]; then
    bad "the note never compiled into a scenario" \
        "$(grep -i scenario "$WORK/folders.log" | tail -3)"
  else
    ok "a note saved in the folder compiled into a live scenario"

    # An inbound message, delivered into the module's namespace by a rule.
    fapi -X POST -H 'Content-Type: application/json' -d '{
      "name":"scenario: webhook stands in for an inbound message",
      "topic":"webhook.msg",
      "action":{"kind":"publish","topic":"module.notepadpp.message_received"}}' \
      "$FBASE/api/v1/rules" >/dev/null
    msg='{"channel_id":"c1","content":"man go to foobir","author_bot":false}'
    msig="$(printf '%s' "$msg" | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
    fapi -o /dev/null -X POST -H "X-NexusCore-Signature: $msig" -H 'Content-Type: application/json' \
        -d "$msg" "$FBASE/api/v1/webhooks/msg"

    replied=no
    for _ in $(seq 1 20); do
      if fapi "$FBASE/api/v1/events?limit=100" | grep -q 'module.notepadpp.send_request'; then replied=yes; break; fi
      sleep 0.5
    done
    if [ "$replied" != yes ]; then
      bad "the bot did not answer" "no module.notepadpp.send_request was published"
    else
      # The payload is what matters: "bar" (built by the engine, present in no
      # inbound event) and the routing field carried through from the message.
      # Match on the payload with every space removed. What is being asserted is
      # that the reply *says* bar and *is addressed* to c1 — not how many spaces
      # a serialiser put after a colon. A Windows run produced
      # `{"text": "bar", "content": "bar", ...}` here and failed a check the
      # product had passed, which is the check being wrong about its own subject.
      raw="$(fapi "$FBASE/api/v1/events?limit=100")"
      body="$(echo "$raw" | tr '{' '\n' | grep 'send_request' | head -1 \
              | sed -n 's/.*"payload":"\([^"]*\)".*/\1/p' | base64 -d 2>/dev/null)"
      flat="$(printf '%s' "$body" | tr -d ' \n\t')"
      if echo "$flat" | grep -q '"content":"bar"' && echo "$flat" | grep -q '"channel_id":"c1"'; then
        ok "the answer says what the note said, addressed back to where the message came from"
      else
        bad "the answer is wrong" "decoded payload: ${body:-<undecodable>}
        If that payload looks right, the extraction picked the wrong event. Every
        send_request the Core has: $(echo "$raw" | tr '{' '\n' | grep -c 'send_request')"
      fi
    fi

    # And the capture: require "tag" filed the message under the scenario's own
    # module id, which is the only namespace a give can ever read.
    cap='{"channel_id":"c1","content":"they tagged as pawns","author_bot":false}'
    csig="$(printf '%s' "$cap" | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
    fapi -o /dev/null -X POST -H "X-NexusCore-Signature: $csig" -H 'Content-Type: application/json' \
        -d "$cap" "$FBASE/api/v1/webhooks/msg"
    sleep 2
    if grep -q 'scenario: capture was not stored' "$WORK/folders.log"; then
      bad "a capture failed to store" "$(grep 'capture was not stored' "$WORK/folders.log" | tail -1)"
    else
      ok "a require/store capture was accepted"
    fi
  fi
else
  bad "step 10 could not run" "the Core from step 9 never came up"
fi

# ---------------------------------------------------------------------------
step "11. two instances of one folder module get two folders"
# KB-45 made a module's *identity* configuration. Its *settings* stayed compiled
# in: every module read a constant like NEXUSCORE_NOTEPADPP_FOLDER_PATH, so two
# instances of one template read one value and watched **the same folder** —
# every save published twice, each instance seeing the other's writes as
# external edits. Confirmed by running it, not by reading the code.
#
# The assertion is behavioural rather than a log scrape: a file created in A
# must be announced by A and by nobody else.
IPORT=$((PORT+4))
IBASE="http://127.0.0.1:$IPORT"
mkdir -p "$WORK/fa" "$WORK/fb"
NEXUSCORE_LISTEN_ADDR="127.0.0.1:$IPORT" \
NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_NODE_ID="scenario-instances" \
NEXUSCORE_INSTANCE_LOCK="$WORK/instances.lock" \
NEXUSCORE_MODULES="notes-a,notes-b" \
NEXUSCORE_MODULE_NOTES_A_COMMAND="$BIN/nexuscore$EXE module notepadpp" \
NEXUSCORE_MODULE_NOTES_B_COMMAND="$BIN/nexuscore$EXE module notepadpp" \
NEXUSCORE_NOTES_A_FOLDER_PATH="$WORK/fa" \
NEXUSCORE_NOTES_B_FOLDER_PATH="$WORK/fb" \
NEXUSCORE_NOTEPADPP_FOLDER_PATH="$WORK/fa" \
  "$BIN/nexuscore$EXE" >"$WORK/instances.log" 2>&1 &
INSTANCE_CORE_PID=$!
# The template's own variable is set on purpose, pointing at A. It is what a
# deployment written before instances had settings looks like, so this also
# checks the fallback still works — and, more importantly, it is what makes the
# *behavioural* assertion below the one that fires when this regresses. Without
# it, a module that ignored its per-instance setting would simply fail to start,
# and the check would report "did not start" while the real fault is "read the
# wrong variable". A check that fails for the right reason and says the wrong
# thing is half a check.

iup=no
for _ in $(seq 1 40); do
  mods="$(curl -s -m 2 -H "$AUTH" "$IBASE/api/v1/modules" 2>/dev/null)"
  echo "$mods" | grep -q '"name":"notes-a","status":"running"' \
    && echo "$mods" | grep -q '"name":"notes-b","status":"running"' && { iup=yes; break; }
  sleep 0.5
done
if [ "$iup" != yes ]; then
  bad "two instances of the folder module did not both start" "$(tail -6 "$WORK/instances.log")"
else
  ok "two instances of one folder module started"
  printf 'only in a\n' > "$WORK/fa/only-a.txt"
  sleep 3
  evs="$(curl -s -m 5 -H "$AUTH" "$IBASE/api/v1/events?limit=100")"
  if ! echo "$evs" | grep -q 'module.notes-a.file_changed'; then
    bad "instance A did not announce a file in its own folder" "$(tail -4 "$WORK/instances.log")"
  elif echo "$evs" | grep -q 'module.notes-b.file_changed'; then
    bad "instance B announced a file in A's folder" \
        "both instances read one setting and watched one folder — every save is published twice"
  else
    ok "each instance watches its own folder, from its own NEXUSCORE_<ID>_FOLDER_PATH"
  fi
fi

# ---------------------------------------------------------------------------
step "12. a restarted Core still knows the notes it was never re-saved"
# A watcher reports only *changes*, so before this a restarted Core knew no
# scenarios until every note was saved again — the difference between a demo and
# something you leave running. docs/ORDER_OF_WORK.md B3.
#
# The note written in step 10 is still in $NOTES. This starts a second Core over
# the same folder with the census switched on, touches nothing, and asks whether
# a message gets answered.
if [ "$loaded" = yes ]; then
  # Stopping the step-9/10 Core, and *confirming* it stopped.
  #
  # `kill $!` is not reliable everywhere: on Windows under Git Bash/MSYS, `$!`
  # is the shell's job pid and not the Win32 pid Go reports — that is KB-48, and
  # step 6 already fixed it *there* by reading the pid out of the lock file.
  # This kill had the same defect and did not, so on Windows the old Core
  # survived, its notepadpp went on watching $NOTES beside the new one's, and
  # every step after this ran with two watchers on one folder — which is KB-9,
  # the exact state this suite exists to make impossible.
  #
  # So: kill the pid Core recorded about *itself*, then escalate, then **fail**.
  # `down` used to be computed and only ever quoted in another check's failure
  # message; a Core that would not die carried on into steps 13-15 silently.
  kill "$FOLDER_CORE_PID" 2>/dev/null; wait "$FOLDER_CORE_PID" 2>/dev/null
  lock_pid="$(sed -n 's/.*"pid"[: ]*\([0-9]*\).*/\1/p' "$WORK/folders.lock" 2>/dev/null | head -1)"
  [ -n "$lock_pid" ] && kill "$lock_pid" 2>/dev/null
  down=no
  for _ in $(seq 1 20); do
    [ "$(curl -s -o /dev/null -m 2 -w '%{http_code}' "$FBASE/healthz" 2>/dev/null)" = "200" ] || { down=yes; break; }
    sleep 0.5
  done
  if [ "$down" != yes ] && [ -n "$lock_pid" ]; then
    kill -9 "$lock_pid" 2>/dev/null
    for _ in $(seq 1 10); do
      [ "$(curl -s -o /dev/null -m 2 -w '%{http_code}' "$FBASE/healthz" 2>/dev/null)" = "200" ] || { down=yes; break; }
      sleep 0.5
    done
  fi
  FOLDER_CORE_PID=""
  if [ "$down" = yes ]; then
    ok "the step-9/10 Core stopped, so only one module watches the folder"
  else
    bad "the step-9/10 Core is still answering on $FBASE" \
        "Two notepadpp instances now watch $NOTES. Every save is published twice, each
        announces the other's writes, and steps 13-15 are running in that state —
        their results cannot be trusted and the counts they assert will be multiples.
        Lock file pid: ${lock_pid:-<unreadable>}. Kill it by hand before reading anything below."
  fi
  RPORT=$((PORT+5)); RBASE="http://127.0.0.1:$RPORT"
  NEXUSCORE_LISTEN_ADDR="127.0.0.1:$RPORT" \
  NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
  NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
  NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
  NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
  NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
  NEXUSCORE_NODE_ID="scenario-restart" \
  NEXUSCORE_INSTANCE_LOCK="$WORK/restart.lock" \
  NEXUSCORE_RULES_ENABLED=1 \
  NEXUSCORE_SCENARIO_ENABLED=1 \
  NEXUSCORE_MODULES="notepadpp" \
  NEXUSCORE_NOTEPADPP_FOLDER_PATH="$NOTES" \
  NEXUSCORE_NOTEPADPP_ANNOUNCE_EXISTING=1 \
    "$BIN/nexuscore$EXE" >"$WORK/restart.log" 2>&1 &
  FOLDER_CORE_PID=$!

  rup=no
  for _ in $(seq 1 40); do
    [ "$(curl -s -o /dev/null -m 2 -w '%{http_code}' "$RBASE/healthz" 2>/dev/null)" = "200" ] && { rup=yes; break; }
    sleep 0.5
  done
  if [ "$rup" != yes ]; then
    bad "the restarted Core never came up" "$(tail -5 "$WORK/restart.log")"
  else
    # **Nothing is created here, and that is the check.**
    #
    # The census announces the note; the scenario engine asks for the bytes
    # itself and compiles what comes back. Nobody has touched the file, and
    # nobody has written a rule.
    #
    # This block used to create a rule (file_changed where op == existing ->
    # read_request) and then stop and start the module, because the census is
    # published inside the module's Start and a rule created against a running
    # Core arrives minutes after the census it was meant to catch. That ordering
    # was the check's own workaround for a trap the operator also had to
    # step around by hand, twice, in MANUAL_TESTS §9.3a — and a harness that
    # arranges the one ordering that works proves the feature under conditions
    # nobody has in front of them.
    #
    # The engine is in-process and subscribed before any module starts, so
    # there is no ordering left to arrange. If the rule and the restart ever
    # come back here, this step has stopped testing the thing it is named for.

    reloaded=no
    for _ in $(seq 1 40); do
      grep -q 'scenario: loaded' "$WORK/restart.log" && { reloaded=yes; break; }
      sleep 0.5
    done
    if [ "$reloaded" != yes ]; then
      # Say which link of the chain broke, rather than only that the end of it
      # did. Each of these is a different bug in a different place.
      why="the chain is: census -> the engine's own read_request -> read_result -> compile"
      [ "$down" != yes ] && why="the previous Core never stopped, so two notepadpp instances are watching one folder (kill \$! is unreliable on Windows — see step 6)"
      grep -q 'module.notepadpp.read_request' <(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/events?limit=100") \
        || why="the census was announced but the engine never asked for the bytes — scenario.onFileChanged is the link that is gone"
      grep -q 'announcing .* op=existing' "$WORK/restart.log" || why="the module published no census — is NEXUSCORE_<ID>_ANNOUNCE_EXISTING set, and did the folder still have the note in it?"
      grep -q 'scenario: note did not compile' "$WORK/restart.log" && why="the note was read but did not compile: $(grep 'did not compile' "$WORK/restart.log" | tail -1)"
      bad "the restarted Core did not pick the note back up" \
          "$why
        census:  $(grep -c 'announcing .* op=existing' "$WORK/restart.log") line(s)
        events:  $(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/events?limit=100" | grep -o 'module.notepadpp.[a-z_]*' | sort | uniq -c | tr '\n' ' ')
        log:     $(grep -iE 'scenario|announc|notepadpp:' "$WORK/restart.log" | tail -3)"
    else
      ok "a note already on disk was compiled at boot, with nobody re-saving it"
      curl -s -m 10 -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
        "name":"scenario: webhook stands in for an inbound message",
        "topic":"webhook.msg",
        "action":{"kind":"publish","topic":"module.notepadpp.message_received"}}' \
        "$RBASE/api/v1/rules" >/dev/null
      msg='{"channel_id":"c1","content":"man go to foobir","author_bot":false}'
      msig="$(printf '%s' "$msg" | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
      curl -s -m 10 -H "$AUTH" -o /dev/null -X POST -H "X-NexusCore-Signature: $msig" \
          -H 'Content-Type: application/json' -d "$msg" "$RBASE/api/v1/webhooks/msg"
      answered=no
      for _ in $(seq 1 20); do
        curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/events?limit=100" \
          | grep -q 'module.notepadpp.send_request' && { answered=yes; break; }
        sleep 0.5
      done
      [ "$answered" = yes ] && ok "and the bot answered from it after the restart" \
        || bad "the scenario loaded but the bot did not answer" "$(tail -4 "$WORK/restart.log")"
    fi
  fi
else
  bad "step 12 could not run" "step 10 never loaded a note to restart with"
fi

# ---------------------------------------------------------------------------
step "13. a scenario posted over HTTP behaves like one saved as a note"
# The second door. The folder is the first and is the design's premise, so this
# exists for what the folder cannot serve: a Core whose folder modules are on
# another machine, and a dashboard that wants to show what is loaded.
# docs/ORDER_OF_WORK.md B4.
#
# It runs against the step-12 Core, which already has the scenario engine on and
# a bot to answer with — and deliberately posts a *different* input, so a pass
# cannot be the step-10 note answering.
if [ "$reloaded" = yes ]; then
  created="$(curl -s -m 10 -H "$AUTH" -X POST -H 'Content-Type: application/json' \
    -d '{"name":"posted","text":"input \"ping\"\noutput \"pong\""}' \
    "$RBASE/api/v1/scenarios")"
  if echo "$created" | grep -q '"source":"api:posted"'; then
    ok "a scenario posted as JSON compiled and says which door it came in by"
  else
    bad "POST /api/v1/scenarios did not compile the note" "$created"
  fi

  # It is listed beside the note-compiled one, not instead of it.
  listed="$(curl -s -m 10 -H "$AUTH" "$RBASE/api/v1/scenarios")"
  if echo "$listed" | grep -q 'api:posted' && echo "$listed" | grep -q 'notepadpp:'; then
    ok "both doors' scenarios are listed together"
  else
    bad "the listing lost one of them" "$listed"
  fi

  # And it actually answers. This is the claim that matters: identical to a note.
  msg='{"channel_id":"c2","content":"say ping please","author_bot":false}'
  msig="$(printf '%s' "$msg" | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
  curl -s -m 10 -H "$AUTH" -o /dev/null -X POST -H "X-NexusCore-Signature: $msig" \
      -H 'Content-Type: application/json' -d "$msg" "$RBASE/api/v1/webhooks/msg"
  answered=no
  for _ in $(seq 1 20); do
    # Whitespace-stripped, for the reason step 10 explains: the assertion is
    # about what the reply says, not about how it was spaced.
    body="$(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/events?limit=100" \
            | tr '{' '\n' | grep 'send_request' \
            | sed -n 's/.*"payload":"\([^"]*\)".*/\1/p' | base64 -d 2>/dev/null | tr -d ' \n\t')"
    echo "$body" | grep -q '"content":"pong"' && { answered=yes; break; }
    sleep 0.5
  done
  [ "$answered" = yes ] && ok "the posted scenario answered a message, like a note would" \
    || bad "the posted scenario did not answer" \
        "no send_request carrying pong. Loaded scenarios were:
        $(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/scenarios" | head -c 400)
        Engine stats: $(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/scenarios/stats")"

  # DELETE says how many it removed, because two scenarios can share a name.
  del="$(curl -s -m 10 -H "$AUTH" -X DELETE "$RBASE/api/v1/scenarios/posted")"
  if echo "$del" | grep -q '"removed":1'; then
    ok "DELETE removed it and said how many"
  else
    bad "DELETE did not remove the posted scenario" "$del"
  fi
else
  bad "step 13 could not run" "step 12 left no Core with the engine on"
fi

# ---------------------------------------------------------------------------
step "14. two folder modules cannot be pointed at one folder"
# KB-9. Every save would be published twice on two topics, each module would
# announce the other's writes, and a rule joining them is an unbounded loop the
# rule engine's chain bound cannot catch — the chain leaves the engine on every
# pass, so each change arrives as a fresh depth-0 event.
#
# The check is that the *second* module refuses to start and says who holds the
# folder. The first must be unaffected: a guard that took both down would be
# worse than the defect.
OPORT=$((PORT+6))
OBASE="http://127.0.0.1:$OPORT"
mkdir -p "$WORK/shared"
NEXUSCORE_LISTEN_ADDR="127.0.0.1:$OPORT" \
NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
NEXUSCORE_SECRETS_PATH="$WORK/secrets.enc" \
NEXUSCORE_SECRETS_FORCE_FILE=1 \
NEXUSCORE_NODE_ID="scenario-overlap" \
NEXUSCORE_INSTANCE_LOCK="$WORK/overlap.lock" \
NEXUSCORE_MODULES="notepadpp,obsidian" \
NEXUSCORE_NOTEPADPP_FOLDER_PATH="$WORK/shared" \
NEXUSCORE_OBSIDIAN_VAULT_PATH="$WORK/shared" \
  "$BIN/nexuscore$EXE" >"$WORK/overlap.log" 2>&1 &
OVERLAP_CORE_PID=$!

oup=no
for _ in $(seq 1 40); do
  [ "$(curl -s -o /dev/null -m 2 -w '%{http_code}' "$OBASE/healthz" 2>/dev/null)" = "200" ] && { oup=yes; break; }
  sleep 0.5
done
if [ "$oup" != yes ]; then
  bad "the overlap Core never came up" "$(tail -5 "$WORK/overlap.log")"
else
  # Give both modules their chance to start — polled, not slept.
  #
  # A fixed `sleep 3` was enough on Linux and not on Windows, where spawning a
  # process and dialling gRPC is slower: the second module was still
  # `registered` (Start not finished) when the assertions ran, so a check about
  # *why* a module failed read a module that had not failed yet. Wait for the
  # set of statuses to settle instead of for a number of seconds.
  mods=""
  for _ in $(seq 1 40); do
    mods="$(curl -s -m 5 -H "$AUTH" "$OBASE/api/v1/modules")"
    echo "$mods" | grep -qE '"status":"(registered|starting)"' || break
    sleep 0.5
  done
  if echo "$mods" | grep -qE '"status":"(registered|starting)"'; then
    bad "a module never left 'registered' — Start was still running after 20s" "$mods"
  fi
  running="$(echo "$mods" | grep -o '"status":"running"' | wc -l | tr -d ' ')"
  if [ "$running" = "1" ]; then
    ok "exactly one of the two modules took the folder"
  else
    bad "$running of 2 modules are watching one folder" \
        "every save is published twice and each announces the other's writes: $mods"
  fi
  # The refusal has to name the holder, or an operator cannot act on it — and it
  # has to be in *both* places a person looks. The module list is the
  # authoritative record; the log is what someone reads first, and it used to say
  # only "1 module(s) failed to start: [obsidian]".
  if echo "$mods" | grep -q 'already being watched by module'; then
    ok "the module list says which module holds the folder"
  else
    bad "the module list does not say why the module failed" "$mods"
  fi
  if grep -q 'already being watched by module' "$WORK/overlap.log"; then
    ok "and so does the log, so an operator does not have to ask the API"
  else
    bad "the reason is not in the log" \
        "the log names the module that failed and not why: $(grep -i 'failed to start' "$WORK/overlap.log" | tail -1)"
  fi
  # Confirmed dead, not merely signalled — step 12 had this exact defect and it
  # cascaded. `$!` is bash's job pid, which on Windows is not the Win32 pid Go
  # reports (KB-48), so this Core can survive its own kill. It holds $OPORT and
  # a folder claim on $WORK/shared, and step 15 runs next.
  kill "$OVERLAP_CORE_PID" 2>/dev/null; wait "$OVERLAP_CORE_PID" 2>/dev/null
  olock="$(sed -n 's/.*"pid"[: ]*\([0-9]*\).*/\1/p' "$WORK/overlap.lock" 2>/dev/null | head -1)"
  [ -n "$olock" ] && kill "$olock" 2>/dev/null
  odown=no
  for _ in $(seq 1 20); do
    [ "$(curl -s -o /dev/null --noproxy '*' -m 2 -w '%{http_code}' "$OBASE/healthz" 2>/dev/null)" = "200" ] || { odown=yes; break; }
    sleep 0.5
  done
  [ "$odown" != yes ] && [ -n "$olock" ] && { kill -9 "$olock" 2>/dev/null; sleep 1; }
  OVERLAP_CORE_PID=""
fi

# ---------------------------------------------------------------------------
step "15. a capture is written back into the note, and the note stops growing"
# B5. The data is already in module_records after step 10; this is the display —
# the note gains the line docs/SCENARIO_SPEC.md draws:
#
#   require "quote"
#   store "sayings"
#     { winter is coming }
#
# Two things have to hold at once, and only one of them is the feature. The
# capture must appear, **and** the write must not come back as a change event:
# the module writes into the folder it is watching, so without the self-write
# guard every capture would re-announce the note. ORDER_OF_WORK B5 says to check
# that claim rather than trust it, because the guard was written for a different
# caller.
#
# It runs against the step-12 Core, which already watches $NOTES with the
# scenario engine on. Its own note and its own dataset, so it does not depend on
# what steps 10-13 left in the folder.
if [ "$rup" = yes ]; then
  # A new note has to be read before it can compile: the step-12 Core only has
  # the census rule (op=existing), so this adds the saved-file one.
  curl -s -m 10 -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
    "name":"scenario: a saved note is read",
    "topic":"module.notepadpp.file_changed","field":"op","equals":"created",
    "action":{"kind":"publish","topic":"module.notepadpp.read_request"}}' \
    "$RBASE/api/v1/rules" >/dev/null

  NOTE5="$NOTES/capture rules.txt"
  cat > "$NOTE5" <<'NOTE'
# capture rules

require "quote"
store "sayings"
NOTE

  c5=no
  for _ in $(seq 1 40); do
    grep -q 'scenario: loaded.*capture-rules' "$WORK/restart.log" && { c5=yes; break; }
    sleep 0.5
  done
  if [ "$c5" != yes ]; then
    bad "the capture note never compiled" "$(grep -i scenario "$WORK/restart.log" | tail -3)"
  else
    # Every file_changed this Core has published so far. Our own writes must not
    # add to it — that is the guard, and it is the half that cannot be seen by
    # looking at the note.
    changed_before="$(curl -s -m 10 -H "$AUTH" "$RBASE/api/v1/events?limit=500" \
                      | grep -o 'module.notepadpp.file_changed' | wc -l | tr -d ' ')"

    # Two messages, so the second append has to build on the first rather than
    # replacing it. Neither contains "tag", so the note from step 10 stays out
    # of this.
    for line in "winter is coming" "a Lannister always pays"; do
      m="{\"channel_id\":\"c5\",\"content\":\"$line, a quote worth keeping\",\"author_bot\":false}"
      s="$(printf '%s' "$m" | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
      curl -s -m 10 -H "$AUTH" -o /dev/null -X POST -H "X-NexusCore-Signature: $s" \
          -H 'Content-Type: application/json' -d "$m" "$RBASE/api/v1/webhooks/msg"
      sleep 2
    done

    lines="$(grep -c '{ ' "$NOTE5" 2>/dev/null || echo 0)"
    if [ "$lines" = "2" ]; then
      ok "the note gained one line per capture, and the second did not replace the first"
    else
      # Name the cause, not only the count. A multiple of 2 means the message was
      # captured more than once, and there are only two ways that happens: more
      # than one scenario matched, or more than one Core/module is acting on this
      # folder. Both are visible, so print both rather than leaving the next
      # reader to guess — a Windows run produced 8 here and the count alone said
      # nothing about which.
      matching="$(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/scenarios" \
                  | tr '{' '\n' | grep -c 'capture-rules' || echo '?')"
      bad "the note has $lines capture line(s), want 2" \
          "a whole-file write would leave 1; no append at all leaves 0; a multiple
        means the capture ran more than once.
        scenarios named capture-rules that are loaded: $matching  (want 1)
        engine stats (replies/captures/refused): $(curl -s -m 5 -H "$AUTH" "$RBASE/api/v1/scenarios/stats")
        is the step-9/10 Core still up? $(curl -s -o /dev/null -m 2 -w '%{http_code}' "$FBASE/healthz" 2>/dev/null) (000 = down, good)
        The note is now:
$(cat "$NOTE5")"
    fi

    # The author's directives are still there and still compile. If an append
    # ever landed mid-line, or the capture line parsed as a directive, this is
    # where a note quietly stops being the scenario its author wrote.
    if grep -q '^require "quote"$' "$NOTE5" && grep -q '^store "sayings"$' "$NOTE5"; then
      ok "the directives the author wrote survived the append"
    else
      bad "the append damaged the note" "$(cat "$NOTE5")"
    fi
    if grep -q 'scenario: note did not compile' "$WORK/restart.log"; then
      bad "the note stopped compiling once it held a capture" \
          "$(grep 'did not compile' "$WORK/restart.log" | tail -1)"
    else
      ok "and the note still compiles with captures in it"
    fi

    # The guard. Our two writes were into a watched folder; if they were
    # announced, this count moved — and on a Core with the transfer rule above,
    # every announcement is another read, another compile, and a note that grows
    # on its own.
    sleep 2
    changed_after="$(curl -s -m 10 -H "$AUTH" "$RBASE/api/v1/events?limit=500" \
                     | grep -o 'module.notepadpp.file_changed' | wc -l | tr -d ' ')"
    if [ "$changed_after" = "$changed_before" ]; then
      ok "the module did not announce its own writes, so the note does not feed itself"
    else
      bad "the capture write came back as a file change ($changed_before -> $changed_after)" \
          "the self-write guard did not suppress it; the note is read again on every capture"
    fi
    # And the note is still exactly two lines after all of that.
    final="$(grep -c '{ ' "$NOTE5" 2>/dev/null || echo 0)"
    [ "$final" = "2" ] && ok "the note is still two lines a moment later — it is not growing" \
      || bad "the note grew to $final capture lines on its own" "$(cat "$NOTE5")"

    # Deleting the note must not bring it back. Nothing unloads a scenario when
    # its note is deleted (KB-53), so the engine keeps matching and keeps asking
    # for the append. If that append created the file, the user's deletion would
    # be undone and the recreated file — directives gone, write guard suppressing
    # the change that would notice — would grow for as long as Core ran.
    rm -f "$NOTE5"
    m='{"channel_id":"c5","content":"one more quote after the delete","author_bot":false}'
    s="$(printf '%s' "$m" | openssl dgst -sha256 -hmac "scenario-webhook-secret" -hex | sed 's/^.*= //')"
    curl -s -m 10 -H "$AUTH" -o /dev/null -X POST -H "X-NexusCore-Signature: $s" \
        -H 'Content-Type: application/json' -d "$m" "$RBASE/api/v1/webhooks/msg"
    sleep 3
    if [ -e "$NOTE5" ]; then
      bad "a deleted note was recreated by a capture" \
          "the file is back with no directives in it and will grow on every match:
$(cat "$NOTE5")"
    else
      ok "a deleted note stays deleted, and the refusal says so"
    fi
    if grep -q 'cannot append to' "$WORK/restart.log"; then
      ok "and the operator is told why, rather than the capture failing silently"
    else
      bad "nothing was logged when the append had no note to write to" \
          "$(grep -i 'notepadpp:' "$WORK/restart.log" | tail -3)"
    fi
  fi
else
  bad "step 15 could not run" "the Core from step 12 never came up"
fi

echo
echo "== scenario-test: $pass passed, $fail failed =="
exit $fail
