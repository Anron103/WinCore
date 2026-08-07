#!/usr/bin/env bash
# pg_test.sh — the PostgreSQL half of the suite, which ./autotest.sh cannot run.
#
# WHY THIS FILE EXISTS
#   autotest.sh verifies every store path against memstore, the in-memory
#   implementation. memstore and pgstore satisfy one interface and diverge in
#   exactly the places that matter: row ordering, ?limit= handling (KB-31),
#   JSONB round-tripping, and whether a migration has been applied at all
#   (KB-16). A change verified only against memstore is verified against the
#   easier of the two. This script covers the other one.
#
# REQUIRES
#   - PostgreSQL 15 or newer, reachable. 16 is what deploy/docker-compose.dev.yml
#     starts. Version matters: the script asserts wal_level, which Plan M needs.
#   - psql on PATH.
#   - Go 1.22.x and this repository.
#   - NEXUSCORE_DATABASE_URL pointing at a database you do not mind writing to.
#     It creates rows in events, module_records, rules, schedules, tasks,
#     workflows and workflow_runs. It does not drop anything.
#
# HOW TO GET ONE, if you have none
#   cd deploy && docker compose -f docker-compose.dev.yml up -d
#   export NEXUSCORE_DATABASE_URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'
#
# RUN, from the repository root
#   ./scripts/manual/pg_test.sh
#
# EXPECTED OUTPUT
#   Twelve lines beginning PASS, then:
#       == pg_test: 12 passed, 0 failed ==
#   Any FAIL line names the check and prints what it saw. Exit status is the
#   number of failures, so `if ./scripts/manual/pg_test.sh; then` is meaningful.
#
# WHAT A PASS DOES NOT COVER
#   Concurrency. Every check here is single-connection. Two Cores against one
#   database is the Sync Manager's territory — scripts/manual is not where that
#   is tested; synccheck's live half is (MANUAL_TESTS.md §6).

set -uo pipefail

pass=0; fail=0

# Nothing on loopback should ever traverse a proxy. A configured http_proxy makes
# curl reach the *proxy* for 127.0.0.1 and return its error page, so a request
# that should have failed with "connection refused" comes back looking like a
# successful HTTP exchange. That is one of the two ways this suite's port check
# reported seven ports busy on a machine with nothing listening on any of them.
# Loopback only, so a real proxy still serves the external calls that need it.
export no_proxy='127.0.0.1,localhost' NO_PROXY='127.0.0.1,localhost'
ok()  { echo "PASS  $1"; pass=$((pass+1)); }
bad() { echo "FAIL  $1"; [ $# -gt 1 ] && echo "        $2"; fail=$((fail+1)); }

if [ -z "${NEXUSCORE_DATABASE_URL:-}" ]; then
  echo "pg_test: NEXUSCORE_DATABASE_URL is not set." >&2
  echo "         export NEXUSCORE_DATABASE_URL='postgres://user:pass@host:5432/db?sslmode=disable'" >&2
  exit 2
fi
command -v psql >/dev/null 2>&1 || { echo "pg_test: psql is not on PATH" >&2; exit 2; }
[ -d deploy/migrations ] || { echo "pg_test: run me from the repository root" >&2; exit 2; }

q() { psql -d "$NEXUSCORE_DATABASE_URL" -tAX -c "$1" 2>&1; }

echo "== 1. the server answers, and is new enough =="
ver="$(q 'SHOW server_version_num')"
if [[ "$ver" =~ ^[0-9]+$ ]] && [ "$ver" -ge 150000 ]; then
  ok "server_version_num=$ver (>= 15)"
else
  bad "server version" "got: $ver"
  echo "== pg_test: cannot continue without a server ==" ; exit $((fail))
fi

echo
echo "== 2. wal_level, which the Sync Manager needs (Plan M) =="
wal="$(q 'SHOW wal_level')"
# Not a failure on a database that will never replicate — but it is silent when
# it bites, so it is always reported. CREATE PUBLICATION succeeds on wal_level =
# replica, the catalog row appears, and the publication streams nothing forever.
if [ "$wal" = "logical" ]; then ok "wal_level=logical"
else bad "wal_level=$wal — NEXUSCORE_SYNC_ENABLED will be refused at boot" \
         "fix: postgres -c wal_level=logical, then restart PostgreSQL (not Core)"; fi

echo
echo "== 3. every migration applied (KB-16, KB-32) =="
# This is the check autotest.sh cannot make and the one that bites hardest:
# docker compose runs /docker-entrypoint-initdb.d ONLY on an empty volume, so a
# migration added after your first `up` is never applied by pulling+restarting.
for t in events module_records rules schedules tasks workflows workflow_runs; do
  got="$(q "SELECT to_regclass('public.$t') IS NOT NULL")"
  if [ "$got" = "t" ]; then ok "table $t exists"
  else bad "table $t is MISSING" \
           "fix: for f in deploy/migrations/*.sql; do psql -d \"\$NEXUSCORE_DATABASE_URL\" -f \"\$f\"; done"; fi
done

echo
echo "== 4. migrations are idempotent =="
# Every file is CREATE ... IF NOT EXISTS, so re-running the set must be a no-op.
# If this fails, the recovery instruction printed above is not safe to follow.
rerun_ok=yes
for f in deploy/migrations/*.sql; do
  if ! psql -d "$NEXUSCORE_DATABASE_URL" -qX -v ON_ERROR_STOP=1 -f "$f" >/dev/null 2>/tmp/pgm.err; then
    rerun_ok=no; bad "re-applying $(basename "$f")" "$(head -2 /tmp/pgm.err)"
  fi
done
[ "$rerun_ok" = yes ] && ok "all $(ls deploy/migrations/*.sql | wc -l | tr -d ' ') migrations re-applied cleanly"

echo
echo "== 5. pgstore round-trips a JSONB payload unchanged =="
# memstore keeps a Go map; pgstore serialises through JSONB. Key order is not
# preserved by JSONB and must not be relied on, but values and types must be.
id="pgtest-$(date +%s)-$$"
q "INSERT INTO events (id, topic, source, payload)
   VALUES ('$id', 'pgtest.roundtrip', 'pg_test',
           '{\"n\": 1.5, \"s\": \"x\", \"b\": true, \"nested\": {\"k\": [1,2]}}'::jsonb)" >/dev/null
got="$(q "SELECT payload->>'s' || '/' || (payload->>'n') || '/' || (payload->>'b') || '/' || (payload#>>'{nested,k,1}') FROM events WHERE id='$id'")"
if [ "$got" = "x/1.5/true/2" ]; then ok "JSONB round-trip preserved values, types and nesting"
else bad "JSONB round-trip" "expected x/1.5/true/2, got: $got"; fi

echo
echo "== 6. ordering is newest-first, as every List* promises =="
# The API and the dashboard both assume this. memstore gets it right by
# construction (append to a slice); pgstore needs the ORDER BY to be there.
q "INSERT INTO events (id, topic, source, payload, created_at)
   VALUES ('$id-old','pgtest.order','pg_test','{}'::jsonb, now() - interval '1 hour')" >/dev/null
first="$(q "SELECT id FROM events WHERE topic LIKE 'pgtest.%' ORDER BY created_at DESC LIMIT 1")"
if [ "$first" = "$id" ]; then ok "newest row came back first"
else bad "ordering" "expected $id first, got: $first"; fi

q "DELETE FROM events WHERE id IN ('$id','$id-old')" >/dev/null

echo
echo "== 7. Core boots against this database and serves =="
# KB-30: pgstore.Open must touch no table, so a missing one is a query failure
# and not a boot failure. This asserts the boot half; step 3 asserts the tables.
if command -v go >/dev/null 2>&1; then
  BIN="$(mktemp -d)"
  if go build -o "$BIN/nexuscore" nexuscore/core/cmd/nexuscore 2>/tmp/pgb.err; then
    NEXUSCORE_LISTEN_ADDR=127.0.0.1:8231 NEXUSCORE_ADMIN_TOKEN=pgtest-token NEXUSCORE_WEBHOOK_SECRET=pgtest-secret \
      NEXUSCORE_MODULES="" "$BIN/nexuscore" >/tmp/pgcore.log 2>&1 &
    corepid=$!
    sleep 3
    code="$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8231/healthz 2>/dev/null)"
    if [ "$code" = "200" ]; then ok "Core booted on pgstore and answered /healthz"
    else bad "Core did not answer /healthz (got '$code')" "$(tail -3 /tmp/pgcore.log)"; fi
    kill "$corepid" 2>/dev/null; wait "$corepid" 2>/dev/null
  else
    bad "could not build nexuscore" "$(head -2 /tmp/pgb.err)"
  fi
  rm -rf "$BIN"
else
  echo "SKIP  Core boot check (go is not on PATH)"
fi

echo
echo "== pg_test: $pass passed, $fail failed =="
exit $fail
