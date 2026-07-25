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
export NEXUSCORE_WEBHOOK_SECRET=dev-secret
export NEXUSCORE_ADMIN_TOKEN="$TOKEN"
export NEXUSCORE_LISTEN_ADDR=":8099"
export NEXUSCORE_CORS_ORIGINS="*"
export NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)"
export XDG_CONFIG_HOME="$TMP/cfg"          # keep the secrets file in TMP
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
