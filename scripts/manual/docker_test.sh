#!/usr/bin/env bash
# docker_test.sh — the compose path, which ./autotest.sh cannot run.
#
# WHY THIS FILE EXISTS
#   KB-32. The official postgres image runs /docker-entrypoint-initdb.d ONLY
#   when its data directory is empty. The named volume survives
#   `docker compose down`. So a migration added after your first `up` —
#   0004, 0005, 0006 and 0007 are the live examples — is never applied by
#   pulling and restarting. You get a running Postgres missing its newest
#   table and, for tasks, no boot failure to tell you.
#
#   That is not a hypothetical: it is what happened, it was fixed in the
#   documentation and the compose file rather than in code, and "fixed in the
#   documentation" is exactly the kind of fix that rots without a check. This
#   script is the check.
#
# REQUIRES
#   - Docker with the compose plugin (`docker compose version` must work).
#   - Roughly 400 MB for the postgres:16 image on first run.
#   - Port 5432 free.
#   - psql on PATH for the verification queries.
#
# DESTRUCTIVE
#   Step 3 runs `docker compose down -v`, which DROPS the nexuscore-postgres-data
#   volume. Do not run this against anything you care about. It is a dev-database
#   script and the compose file it drives is named docker-compose.dev.yml.
#   Set ALLOW_DESTROY=1 to confirm you have read this.
#
# RUN, from the repository root
#   ALLOW_DESTROY=1 ./scripts/manual/docker_test.sh
#
# EXPECTED OUTPUT
#   Six PASS lines, then:
#       == docker_test: 6 passed, 0 failed ==
#   The interesting one is check 5. It is EXPECTED to show the missing table —
#   that is KB-32 reproducing on purpose — and then check 6 asserts the
#   documented recovery actually recovers it. A "failure" of check 5 (the table
#   appearing without the recovery) would mean the image changed its behaviour,
#   which is worth knowing.

set -uo pipefail

pass=0; fail=0
ok()  { echo "PASS  $1"; pass=$((pass+1)); }
bad() { echo "FAIL  $1"; [ $# -gt 1 ] && echo "        $2"; fail=$((fail+1)); }

DC="docker compose -f deploy/docker-compose.dev.yml"
URL='postgres://nexuscore:nexuscore-dev@127.0.0.1:5432/nexuscore?sslmode=disable'

[ -f deploy/docker-compose.dev.yml ] || { echo "docker_test: run me from the repository root" >&2; exit 2; }
docker compose version >/dev/null 2>&1 || { echo "docker_test: 'docker compose' is not available" >&2; exit 2; }
command -v psql >/dev/null 2>&1 || { echo "docker_test: psql is not on PATH" >&2; exit 2; }
[ "${ALLOW_DESTROY:-}" = "1" ] || {
  echo "docker_test: this DROPS the nexuscore-postgres-data volume." >&2
  echo "             re-run with ALLOW_DESTROY=1 if that is fine." >&2
  exit 2; }

q() { psql -d "$URL" -tAX -c "$1" 2>&1; }
wait_ready() {
  for _ in $(seq 1 30); do
    [ "$($DC ps --format '{{.Health}}' postgres 2>/dev/null | head -1)" = "healthy" ] && return 0
    sleep 2
  done
  return 1
}

echo "== 1. the compose file is valid =="
if $DC config >/dev/null 2>/tmp/dc.err; then ok "docker compose config parses"
else bad "docker compose config" "$(head -3 /tmp/dc.err)"; fi

echo
echo "== 2. a clean volume applies every migration =="
$DC down -v >/dev/null 2>&1
$DC up -d >/dev/null 2>&1
if wait_ready; then ok "postgres reported healthy"
else bad "postgres never became healthy" "$($DC logs --tail 5 postgres 2>&1)"; fi

# Every check below queries 127.0.0.1:5432 from the host. If a native PostgreSQL
# is also bound there it answers instead of the container, and the failures read
# as compose defects ("the compose 'command:' line was lost") rather than as a
# port collision. Compare the cluster identity seen from inside the container
# with the one seen over the published port; they must be the same server.
cid_in="$($DC exec -T postgres psql -U nexuscore -d nexuscore -tAX \
  -c 'SELECT system_identifier FROM pg_control_system()' 2>/dev/null | tr -dc '0-9')"
cid_out="$(q 'SELECT system_identifier FROM pg_control_system()' | tr -dc '0-9')"
if [ -n "$cid_in" ] && [ "$cid_in" = "$cid_out" ]; then
  ok "127.0.0.1:5432 is the compose container"
else
  bad "127.0.0.1:5432 is NOT the compose container" \
      "container=$cid_in host=$cid_out — another PostgreSQL owns 5432; stop it, or every check below tests the wrong server"
fi

missing=""
for t in events module_records rules schedules tasks workflows workflow_runs; do
  [ "$(q "SELECT to_regclass('public.$t') IS NOT NULL")" = "t" ] || missing="$missing $t"
done
if [ -z "$missing" ]; then ok "all 7 tables created on first init"
else bad "tables missing after a clean up:$missing" \
         "the /docker-entrypoint-initdb.d mount is not working"; fi

echo
echo "== 3. wal_level survives into the container =="
wal="$(q 'SHOW wal_level')"
if [ "$wal" = "logical" ]; then ok "wal_level=logical (the command: override applied)"
else bad "wal_level=$wal" "the compose 'command:' line was lost"; fi

echo
echo "== 4. down (without -v) keeps the volume =="
$DC down >/dev/null 2>&1
if docker volume ls --format '{{.Name}}' | grep -q 'nexuscore-postgres-data'; then
  ok "volume survived 'down' — this is what makes KB-32 possible"
else
  bad "volume did not survive 'down'" "KB-32's premise no longer holds; re-read the entry"
fi

echo
echo "== 5. a NEW migration is NOT applied by a restart (KB-32, on purpose) =="
cat > deploy/migrations/9999_kb32_probe.sql <<'SQL'
-- temporary probe written by scripts/manual/docker_test.sh; safe to delete.
CREATE TABLE IF NOT EXISTS kb32_probe (id TEXT PRIMARY KEY);
SQL
$DC up -d >/dev/null 2>&1
wait_ready
probe="$(q "SELECT to_regclass('public.kb32_probe') IS NOT NULL")"
if [ "$probe" = "f" ]; then
  ok "the new migration was NOT applied — KB-32 reproduces, as documented"
else
  bad "the new migration WAS applied" \
      "the postgres image changed behaviour; KB-32 may now be stale — verify before trusting it"
fi

echo
echo "== 6. the documented recovery does recover it =="
# This is the instruction in deploy/docker-compose.dev.yml and KB-32. If this
# check fails, the documented fix is wrong and people will follow it anyway.
for f in deploy/migrations/*.sql; do psql -d "$URL" -qX -v ON_ERROR_STOP=1 -f "$f" >/dev/null 2>&1; done
probe="$(q "SELECT to_regclass('public.kb32_probe') IS NOT NULL")"
if [ "$probe" = "t" ]; then ok "hand-applying deploy/migrations/*.sql recovered the table"
else bad "the documented recovery did not work" "KB-32's fix section is wrong"; fi

q "DROP TABLE IF EXISTS kb32_probe" >/dev/null
rm -f deploy/migrations/9999_kb32_probe.sql
$DC down -v >/dev/null 2>&1

echo
echo "== docker_test: $pass passed, $fail failed =="
exit $fail
