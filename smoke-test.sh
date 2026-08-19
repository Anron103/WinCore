#!/usr/bin/env bash
# Smoke-tests the Plan A admin surface end to end: builds the Core, starts
# it with a throwaway config + file secrets backend, exercises every new
# route (auth, config, secrets, modules), and prints PASS/FAIL per check.
#
# Usage:  ./smoke-test.sh
# Needs:  go 1.22+, curl. Uses a temp dir for the secrets file; no OS
#         keyring required.
set -u

ROOT="$(cd "$(dirname "$0")" && pwd)"
ADDR="localhost:8099"
TOKEN="smoke-$(date +%s)"
TMP="$(mktemp -d)"
BIN="$TMP/nexuscore"
pass=0; fail=0

check() { # check "name" expected_code "curl args..."
  local name="$1" want="$2"; shift 2
  local got; got="$(curl -s -o /dev/null -w '%{http_code}' "$@")"
  if [ "$got" = "$want" ]; then echo "PASS  $name ($got)"; pass=$((pass+1));
  else echo "FAIL  $name (got $got, want $want)"; fail=$((fail+1)); fi
}
body() { curl -s "$@"; echo; }

echo "== build =="
( cd "$ROOT" && go build -o "$BIN" ./core/cmd/nexuscore ) || { echo "build failed"; exit 1; }

echo "== start =="
# Hermetic: this harness defines every variable its Core needs, and must not
# inherit any. A developer with NEXUSCORE_DATABASE_URL exported for MANUAL_TESTS
# §8 or §9 hands it to the Core started below; if that URL is unreachable or
# malformed, Core logs "nexuscore: fatal" and exits *before binding the port* —
# and every check here then reports `got 000, want 200`, twenty-four failures
# that name curl's inability to connect and never mention the database.
# Observed exactly that way: one stray `?sslmode=...` produced a full red suite.
#
# scenario-test.sh carries the same guard for the same reason; both scripts
# state "no database, memstore" in their headers, and this is what makes that
# true rather than merely intended.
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

export NEXUSCORE_WEBHOOK_SECRET=dev-secret
export NEXUSCORE_ADMIN_TOKEN="$TOKEN"
export NEXUSCORE_LISTEN_ADDR=":8099"
export NEXUSCORE_CORS_ORIGINS="*"
export NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)"
export XDG_CONFIG_HOME="$TMP/cfg"          # keep the secrets file in TMP
# echo is no longer registered by default (KB-5 — it doubled every event in
# every deployment that never edited its config), so this asks for it by name.
# The module start/stop checks below need something to start and stop.
export NEXUSCORE_MODULES="echo"
# The rule engine is off by default too; the rules routes are checked below.
export NEXUSCORE_RULES_ENABLED=true
"$BIN" >"$TMP/server.log" 2>&1 &
SRV=$!
trap 'kill $SRV 2>/dev/null; rm -rf "$TMP"' EXIT
sleep 1.5
AUTH="Authorization: Bearer $TOKEN"

echo "== auth =="
check "no token -> 401"        401 "$ADDR/api/v1/config"
check "wrong token -> 401"     401 -H "Authorization: Bearer nope" "$ADDR/api/v1/config"
check "healthz exempt -> 200"  200 "$ADDR/healthz"

echo "== config =="
check "config -> 200"          200 -H "$AUTH" "$ADDR/api/v1/config"
body -H "$AUTH" "$ADDR/api/v1/config"

echo "== secrets =="
check "list empty -> 200"      200 -H "$AUTH" "$ADDR/api/v1/secrets"
check "put a -> 204"           204 -X PUT -H "$AUTH" -d '{"value":"aaa"}' "$ADDR/api/v1/secrets/discord.bot_token"
check "put b -> 204"           204 -X PUT -H "$AUTH" -d '{"value":"bbb"}' "$ADDR/api/v1/secrets/telegram.bot_token"
echo -n "list (names only): "; body -H "$AUTH" "$ADDR/api/v1/secrets"
check "bad json -> 400"        400 -X PUT -H "$AUTH" -d 'not-json'     "$ADDR/api/v1/secrets/x"
check "empty value -> 400"     400 -X PUT -H "$AUTH" -d '{"value":""}' "$ADDR/api/v1/secrets/x"
check "delete existing -> 204" 204 -X DELETE -H "$AUTH" "$ADDR/api/v1/secrets/telegram.bot_token"
check "delete missing -> 204"  204 -X DELETE -H "$AUTH" "$ADDR/api/v1/secrets/ghost"

echo "== modules =="
check "stop echo -> 200"       200 -X POST -H "$AUTH" "$ADDR/api/v1/modules/echo/stop"
check "start echo -> 200"      200 -X POST -H "$AUTH" "$ADDR/api/v1/modules/echo/start"
check "unknown -> 500"         500 -X POST -H "$AUTH" "$ADDR/api/v1/modules/nope/start"

echo "== modules: the start guard (KB-4) =="
# Starting a module that is already running must be refused with 409, not
# attempted. Attempting it used to stand up a second listener, fail, and leave
# the module marked failed with its original process still running.
check "start twice -> 409"     409 -X POST -H "$AUTH" "$ADDR/api/v1/modules/echo/start"
check "still running -> 200"   200 -H "$AUTH" "$ADDR/api/v1/modules"
if body -H "$AUTH" "$ADDR/api/v1/modules" | grep -q '"status":"running"'; then
  echo "PASS  echo survived the refused start"; pass=$((pass+1))
else
  echo "FAIL  echo is no longer running after a refused start"; fail=$((fail+1))
fi

echo "== rules (KB-1) =="
check "list rules -> 200"      200 -H "$AUTH" "$ADDR/api/v1/rules"
check "budget -> 200"          200 -H "$AUTH" "$ADDR/api/v1/rules/budget"
check "create rule -> 201"     201 -X POST -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"name":"smoke","topic":"webhook.smoke","action":{"kind":"publish","topic":"module.smoke.request"}}' \
  "$ADDR/api/v1/rules"
check "invalid rule -> 400"    400 -X POST -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"topic":"webhook.smoke"}' "$ADDR/api/v1/rules"
RULE_ID="$(curl -s -H "$AUTH" "$ADDR/api/v1/rules" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p' | head -1)"
if [ -n "$RULE_ID" ]; then
  check "delete rule -> 204"   204 -X DELETE -H "$AUTH" "$ADDR/api/v1/rules/$RULE_ID"
  check "delete again -> 204"  204 -X DELETE -H "$AUTH" "$ADDR/api/v1/rules/$RULE_ID"
else
  echo "FAIL  could not read back the created rule's id"; fail=$((fail+1))
fi

echo "== cors preflight (Plan C browser dashboard) =="
# The web/ dashboard calls PUT/DELETE on the secrets routes with an
# Authorization header from a different origin; withCORS must allow all three
# on the preflight or the browser blocks the real request. (See mention.md, Plan C CORS.)
check "preflight -> 204"       204 -X OPTIONS \
  -H "Origin: http://localhost:5173" \
  -H "Access-Control-Request-Method: PUT" \
  -H "Access-Control-Request-Headers: authorization" \
  "$ADDR/api/v1/secrets/discord.bot_token"
PF="$(curl -s -D - -o /dev/null -X OPTIONS \
  -H 'Origin: http://localhost:5173' \
  -H 'Access-Control-Request-Method: PUT' \
  -H 'Access-Control-Request-Headers: authorization' \
  "$ADDR/api/v1/secrets/discord.bot_token")"
if echo "$PF" | grep -iq '^access-control-allow-headers:.*authorization' \
   && echo "$PF" | grep -iq '^access-control-allow-methods:.*PUT' \
   && echo "$PF" | grep -iq '^access-control-allow-methods:.*DELETE' \
   && echo "$PF" | grep -iq '^access-control-allow-origin: http://localhost:5173'; then
  echo "PASS  preflight allows Authorization + PUT/DELETE, echoes origin"; pass=$((pass+1))
else
  echo "FAIL  preflight missing Authorization/PUT/DELETE/origin"; fail=$((fail+1)); echo "$PF" | sed 's/^/      /'
fi

echo "== value-leak check =="
if grep -q 'aaa' "$TMP/cfg/nexuscore/secrets.enc" 2>/dev/null; then
  echo "FAIL  plaintext value found on disk"; fail=$((fail+1))
else
  echo "PASS  no plaintext value on disk (AES-GCM only)"; pass=$((pass+1))
fi

echo "== summary: $pass passed, $fail failed =="
exit $([ "$fail" -eq 0 ] && echo 0 || echo 1)
