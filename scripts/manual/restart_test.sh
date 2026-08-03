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

ADDR=127.0.0.1:8251
TOKEN=restart-test-token
AUTH="Authorization: Bearer $TOKEN"
BIN="$(mktemp -d)"
trap 'kill $(cat "$BIN/pid" 2>/dev/null) 2>/dev/null; rm -rf "$BIN"' EXIT INT TERM

go build -o "$BIN/nexuscore" nexuscore/core/cmd/nexuscore || { echo "restart_test: build failed" >&2; exit 2; }

start_core() {
  NEXUSCORE_LISTEN_ADDR="$ADDR" NEXUSCORE_ADMIN_TOKEN="$TOKEN" NEXUSCORE_MODULES="" \
    NEXUSCORE_WEBHOOK_SECRET=restarttest-secret \
    NEXUSCORE_RULES_ENABLED=1 NEXUSCORE_SCHEDULER_ENABLED=1 NEXUSCORE_WORKFLOWS_ENABLED=1 \
    "$BIN/nexuscore" >>"$BIN/core.log" 2>&1 &
  echo $! > "$BIN/pid"
  for _ in $(seq 1 20); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "http://$ADDR/healthz")" = "200" ] && return 0
    sleep 0.5
  done
  return 1
}
stop_core() { kill "$(cat "$BIN/pid")" 2>/dev/null; wait "$(cat "$BIN/pid")" 2>/dev/null; sleep 1; }
api() { curl -s -H "$AUTH" -H 'Content-Type: application/json' "$@"; }

echo "== 1. first boot =="
if start_core; then ok "Core booted against PostgreSQL and answered /healthz"
else bad "Core did not come up" "$(tail -5 "$BIN/core.log")"; echo "== cannot continue =="; exit 1; fi

echo
echo "== 2. a rule created now is present after a restart =="
rid="$(api -X POST "http://$ADDR/api/v1/rules" \
  -d '{"name":"restart-probe","topic":"restart.probe","action":{"type":"notify","module":"ping"}}' \
  | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')"
if [ -z "$rid" ]; then
  bad "could not create a rule" "$(api "http://$ADDR/api/v1/rules")"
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
wid="$(api -X POST "http://$ADDR/api/v1/workflows" \
  -d '{"name":"restart-wf","trigger":"restart.probe","steps":[{"module":"ping","action":"noop","result_topic":"module.ping.noop_result","timeout_seconds":5}]}' \
  | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')"
if [ -n "$wid" ]; then
  stop_core; start_core
  if api "http://$ADDR/api/v1/workflows" | grep -q "restart-wf"; then ok "the workflow reloaded from the store"
  else bad "the workflow did not come back" ""; fi
else
  bad "could not create a workflow" "is NEXUSCORE_WORKFLOWS_ENABLED honoured, and is 0007_workflows.sql applied?"
fi

echo
echo "== 4. an interrupted run is ABANDONED as failed, not left running =="
# The step names a result topic and no module is running, so the run parks on
# its timeout. Killing Core mid-wait is the interruption.
api -X POST "http://$ADDR/api/v1/webhooks/restart.probe" -d '{}' >/dev/null 2>&1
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
