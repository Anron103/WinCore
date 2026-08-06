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

WORK="$(mktemp -d)"
BIN="$WORK/bin"; mkdir -p "$BIN"
CORE_PID=""
cleanup() {
  [ -n "$CORE_PID" ] && kill "$CORE_PID" 2>/dev/null
  wait "$CORE_PID" 2>/dev/null
  rm -rf "$WORK"
}
trap cleanup EXIT INT TERM

EXE="$(go env GOEXE)"
TOKEN="scenario-admin-token"
AUTH="Authorization: Bearer $TOKEN"
PORT=8340
BASE="http://127.0.0.1:$PORT"

step "0. build"
if go build -o "$BIN/nexuscore$EXE" nexuscore/core/cmd/nexuscore 2>"$WORK/build.log" \
   && go build -o "$BIN/ping$EXE" nexuscore/modules/ping 2>>"$WORK/build.log"; then
  ok "built Core and the ping module"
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
NEXUSCORE_NODE_ID="scenario" \
NEXUSCORE_INSTANCE_LOCK="$WORK/scenario.lock" \
NEXUSCORE_RULES_ENABLED=1 \
NEXUSCORE_MODULES="bot-alpha,bot-beta" \
NEXUSCORE_MODULE_BOT_ALPHA_COMMAND="$BIN/ping$EXE" \
NEXUSCORE_MODULE_BOT_BETA_COMMAND="$BIN/ping$EXE" \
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
             NEXUSCORE_CORE_ADDR=127.0.0.1:1 timeout 2 "$BIN/ping$EXE" 2>&1)"
if echo "$unset_out" | grep -q "ping:"; then
  ok "a module with no id given falls back to its own name"
else
  bad "a module with no NEXUSCORE_MODULE_ID did not start cleanly" "$(echo "$unset_out" | head -c 200)"
fi

echo
echo "== scenario-test: $pass passed, $fail failed =="
exit $fail
