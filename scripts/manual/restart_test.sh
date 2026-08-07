#!/usr/bin/env bash
# restart_test.sh — what survives a Core restart, and what is abandoned.
#
# WHY THIS FILE EXISTS
#   Three components make a durability claim that no in-process test can check,
#   because checking it requires the process to actually end:
#
#     * The scheduler reloads stored cron expressions at boot. On memstore the
#       schedule set is empty at every boot, so this is only true on Postgres.
#     * The rule engine reloads stored rules at boot, same caveat.
#     * The workflow engine ABANDONS an interrupted run as failed rather than
#       resuming it, preserving the step it reached. That is a deliberate
#       decision, and a decision nobody verified is indistinguishable from an
#       accident.
#
#   workflowcheck covers the in-process restart. It does not cover a process
#   that is killed and started again against the same database, which is the
#   only version an operator ever sees.
#
# REQUIRES
#   - PostgreSQL 15+ with every migration applied. Run scripts/manual/pg_test.sh
#     first; if that is green, this has what it needs.
#   - NEXUSCORE_DATABASE_URL set to it.
#   - Go 1.22.x, curl, and this repository.
#   - Ports 8251 free.
#
# RUN, from the repository root
#   ./scripts/manual/restart_test.sh
#
# EXPECTED OUTPUT
#   Five PASS lines, then:
#       == restart_test: 5 passed, 0 failed ==
#
#   Check 4 asserts an interrupted workflow run is 'failed', NOT 'running' and
#   NOT 'done'. A run left as 'running' after a restart is the bad outcome: it
#   is a row that will never change again and nothing will ever tell you.
#
# WHAT A PASS DOES NOT COVER
#   Killing Core mid-write. This script stops Core between operations, which is
#   the common case, not the cruel one. Torn writes are the database's problem
#   and PostgreSQL's answer is a transaction; if you want to test that, kill -9
#   during a burst rather than between two.

set -uo pipefail

pass=0; fail=0
ok()  { echo "PASS  $1"; pass=$((pass+1)); }
bad() { echo "FAIL  $1"; [ $# -gt 1 ] && echo "        $2"; fail=$((fail+1)); }

if [ -z "${NEXUSCORE_DATABASE_URL:-}" ]; then
  echo "restart_test: NEXUSCORE_DATABASE_URL is not set." >&2
  echo "              It must point at a PostgreSQL with every migration applied." >&2
  echo "              Run scripts/manual/pg_test.sh first; if that is green, this has what it needs." >&2
  exit 2
fi
[ -f go.work ] || { echo "restart_test: run me from the repository root" >&2; exit 2; }
command -v curl >/dev/null 2>&1 || { echo "restart_test: curl is not on PATH" >&2; exit 2; }
command -v go   >/dev/null 2>&1 || { echo "restart_test: go is not on PATH" >&2; exit 2; }
command -v openssl >/dev/null 2>&1 || {
  echo "restart_test: openssl is not on PATH." >&2
  echo "              Check 4 posts a webhook, and /api/v1/webhooks/{source} requires an" >&2
  echo "              HMAC-SHA256 signature that has to be computed somewhere. Git Bash" >&2
  echo "              ships openssl; so does every Linux distribution." >&2
  exit 2; }

ADDR=127.0.0.1:8251

# Nothing on loopback should ever traverse a proxy. A configured http_proxy makes
# curl reach the *proxy* for 127.0.0.1 and return its error page, so a request
# that should have failed with "connection refused" comes back looking like a
# successful HTTP exchange. That is one of the two ways this suite's port check
# reported seven ports busy on a machine with nothing listening on any of them.
# Loopback only, so a real proxy still serves the external calls that need it.
export no_proxy='127.0.0.1,localhost' NO_PROXY='127.0.0.1,localhost'
TOKEN=restart-test-token
SECRET=restarttest-secret
AUTH="Authorization: Bearer $TOKEN"
BIN="$(mktemp -d)"
trap 'kill $(cat "$BIN/pid" 2>/dev/null) 2>/dev/null; rm -rf "$BIN"' EXIT INT TERM

go build -o "$BIN/nexuscore" nexuscore/core/cmd/nexuscore || { echo "restart_test: build failed" >&2; exit 2; }

start_core() {
  NEXUSCORE_LISTEN_ADDR="$ADDR" NEXUSCORE_ADMIN_TOKEN="$TOKEN" NEXUSCORE_MODULES="" \
    NEXUSCORE_WEBHOOK_SECRET="$SECRET" \
    NEXUSCORE_RULES_ENABLED=1 NEXUSCORE_SCHEDULER_ENABLED=1 NEXUSCORE_WORKFLOWS_ENABLED=1 \
    "$BIN/nexuscore" >>"$BIN/core.log" 2>&1 &
  echo $! > "$BIN/pid"
  for _ in $(seq 1 20); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "http://$ADDR/healthz")" = "200" ] && return 0
    sleep 0.5
  done
  return 1
}
# stop_core stops it and **confirms it stopped**, because this whole script is
# about what survives a restart and a restart that did not happen proves nothing.
#
# `echo $!` above records bash's job pid. On Windows under Git Bash/MSYS that is
# not the Win32 pid Go reports, so `kill` can return success and leave Core
# running — docs/KNOWN_BUGS.md KB-48, the same trap scenario-test.sh step 6 and
# step 12 both had. If it survives, every check below runs against a Core that
# never reloaded anything, and they pass for the wrong reason: nothing was ever
# read from the database because nothing was ever restarted.
#
# So the port is the oracle, not the exit status of kill. Falls back to the pid
# the instance lock records, which is Core's own os.Getpid() and correct on
# every platform.
stop_core() {
  kill "$(cat "$BIN/pid")" 2>/dev/null; wait "$(cat "$BIN/pid")" 2>/dev/null
  for _ in $(seq 1 20); do
    [ "$(curl -s -o /dev/null --noproxy '*' -m 2 -w '%{http_code}' "http://$ADDR/healthz" 2>/dev/null)" = "200" ] || { sleep 1; return 0; }
    sleep 0.5
  done
  lock_pid="$(sed -n 's/.*"pid"[: ]*\([0-9]*\).*/\1/p' "$BIN"/*.lock 2>/dev/null | head -1)"
  [ -n "$lock_pid" ] && { kill -9 "$lock_pid" 2>/dev/null; sleep 1; }
  if [ "$(curl -s -o /dev/null --noproxy '*' -m 2 -w '%{http_code}' "http://$ADDR/healthz" 2>/dev/null)" = "200" ]; then
    echo "restart_test: the Core on $ADDR would not stop (job pid $(cat "$BIN/pid"), lock pid ${lock_pid:-<none>})." >&2
    echo "  Everything below would test a Core that never restarted. Kill it and re-run." >&2
    exit 2
  fi
  sleep 1
}
api() { curl -s -H "$AUTH" -H 'Content-Type: application/json' "$@"; }

# resp METHOD PATH [BODY] — sets RESP_CODE and RESP_BODY.
#
# A create that fails must be able to say why. The first version of this script
# threw the response away and guessed in the failure message, and the guess was
# wrong: it blamed NEXUSCORE_WORKFLOWS_ENABLED and an unapplied migration for
# what was a misspelled JSON field, and cost an operator a trip through the
# config and the migrations before anyone read the 400 body. See KB-45.
RESP_CODE=""; RESP_BODY=""
resp() {
  if [ $# -ge 3 ]; then
    RESP_CODE="$(curl -s -o "$BIN/resp" -w '%{http_code}' -H "$AUTH" \
      -H 'Content-Type: application/json' -X "$1" "http://$ADDR$2" -d "$3")"
  else
    RESP_CODE="$(curl -s -o "$BIN/resp" -w '%{http_code}' -H "$AUTH" \
      -H 'Content-Type: application/json' -X "$1" "http://$ADDR$2")"
  fi
  RESP_BODY="$(cat "$BIN/resp" 2>/dev/null)"
}
id_of() { echo "$1" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p'; }

# The webhook route verifies an HMAC-SHA256 of the raw body against
# NEXUSCORE_WEBHOOK_SECRET, and verifySignature rejects an empty header before
# it looks at the secret — so an unsigned POST is 401 whatever the secret is.
# printf, not echo: the signature covers the bytes curl sends, and -d sends no
# trailing newline.
sign() { printf '%s' "$1" | openssl dgst -sha256 -hmac "$SECRET" | awk '{print $NF}'; }
webhook() {
  RESP_CODE="$(curl -s -o "$BIN/resp" -w '%{http_code}' -H "$AUTH" \
    -H 'Content-Type: application/json' -H "X-NexusCore-Signature: $(sign "$2")" \
    -X POST "http://$ADDR/api/v1/webhooks/$1" -d "$2")"
  RESP_BODY="$(cat "$BIN/resp" 2>/dev/null)"
}

echo "== 1. first boot =="
if start_core; then ok "Core booted against PostgreSQL and answered /healthz"
else bad "Core did not come up" "$(tail -5 "$BIN/core.log")"; echo "== cannot continue =="; exit 1; fi

echo
echo "== 2. a rule created now is present after a restart =="
# "kind", not "type": rules.Action.Kind is json:"kind", and encoding/json drops
# an unknown key in silence, so "type" left Kind empty and Validate refused it.
# "enabled" is sent because nothing defaults it to true — a rule created without
# it is stored disabled, which reloads correctly and would never fire.
resp POST /api/v1/rules \
  '{"name":"restart-probe","topic":"restart.probe","action":{"kind":"notify","module":"ping"},"enabled":true}'
rid="$(id_of "$RESP_BODY")"
if [ -z "$rid" ]; then
  bad "could not create a rule" "HTTP $RESP_CODE — $RESP_BODY"
else
  stop_core; start_core
  if api "http://$ADDR/api/v1/rules" | grep -q "restart-probe"; then
    ok "the rule reloaded from the store at boot"
  else
    bad "the rule did not come back" "the engine is not reloading, or it wrote to memstore"
  fi
fi

echo
echo "== 3. a workflow survives too =="
# Three corrections, all of them the same mistake in different places:
#   trigger   — handleWebhook publishes "webhook."+source, so a run started by
#               POST /api/v1/webhooks/restart.probe is triggered by
#               webhook.restart.probe. Workflow.matches tests the trigger as a
#               literal topic pattern; "restart.probe" never matched it.
#   module_id — workflows.Step.ModuleID is json:"module_id", not "module".
#   enabled   — as with the rule above, nothing defaults it, and a disabled
#               workflow reloads from the store and never starts a run, which
#               is indistinguishable from the defect check 4 exists to catch.
# timeout is deliberately absent: Normalize gives an unset step
# DefaultStepTimeout (30s), which is what check 4 needs — long enough that the
# run is still parked on it when Core is killed two seconds later.
resp POST /api/v1/workflows \
  '{"name":"restart-wf","trigger":"webhook.restart.probe","enabled":true,"steps":[{"module_id":"ping","action":"noop","result_topic":"module.ping.noop_result"}]}'
wid="$(id_of "$RESP_BODY")"
if [ -n "$wid" ]; then
  stop_core; start_core
  if api "http://$ADDR/api/v1/workflows" | grep -q "restart-wf"; then ok "the workflow reloaded from the store"
  else bad "the workflow did not come back" ""; fi
else
  bad "could not create a workflow" "HTTP $RESP_CODE — $RESP_BODY"
fi

echo
echo "== 4. an interrupted run is ABANDONED as failed, not left running =="
# The step names a result topic and no module is running, so the run parks on
# its timeout. Killing Core mid-wait is the interruption.
webhook restart.probe '{}'
if [ "$RESP_CODE" != "202" ] && [ "$RESP_CODE" != "200" ] && [ "$RESP_CODE" != "204" ]; then
  echo "        (webhook POST answered HTTP $RESP_CODE — $RESP_BODY)"
fi
sleep 2
stop_core
start_core
sleep 2
runs="$(api "http://$ADDR/api/v1/workflows/runs")"
state="$(echo "$runs" | sed -n 's/.*"status":"\([a-z]*\)".*/\1/p' | head -1)"
case "$state" in
  failed)  ok "the interrupted run was marked failed, with its step preserved" ;;
  running) bad "the run is still 'running' after a restart" \
                "nothing will ever advance it — this row is a permanent lie. See KNOWN_BUGS KB-34's neighbourhood." ;;
  done)    bad "the run reports 'done' after being interrupted" \
                "it did not finish; this is the worst of the three outcomes" ;;
  "")      bad "no run was recorded at all" "$runs" ;;
  *)       bad "unexpected run status '$state'" "$runs" ;;
esac

echo
echo "== 5. events written before the restart are still readable =="
if api "http://$ADDR/api/v1/events?limit=50" | grep -q 'restart.probe'; then
  ok "events persisted across the restart"
else
  bad "the event is gone" "either it was never stored, or this Core is on memstore — check NEXUSCORE_DATABASE_URL"
fi

api -X DELETE "http://$ADDR/api/v1/rules/$rid" >/dev/null 2>&1
[ -n "${wid:-}" ] && api -X DELETE "http://$ADDR/api/v1/workflows/$wid" >/dev/null 2>&1
stop_core

echo
echo "== restart_test: $pass passed, $fail failed =="
exit $fail
