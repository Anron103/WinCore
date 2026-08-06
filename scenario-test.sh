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

WORK="$(mktemp -d)"
BIN="$WORK/bin"; mkdir -p "$BIN"
CORE_PID=""
FOLDER_CORE_PID=""
INSTANCE_CORE_PID=""
cleanup() {
  for pid in "$CORE_PID" "$FOLDER_CORE_PID" "$INSTANCE_CORE_PID"; do
    [ -n "$pid" ] && kill "$pid" 2>/dev/null
    [ -n "$pid" ] && wait "$pid" 2>/dev/null
  done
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

if go build -o "$BIN/notepadpp$EXE" nexuscore/modules/notepadpp 2>"$WORK/fbuild.log" \
   && go build -o "$BIN/obsidian$EXE" nexuscore/modules/obsidian 2>>"$WORK/fbuild.log"; then
  ok "built the two folder modules"

  NEXUSCORE_LISTEN_ADDR="127.0.0.1:$FPORT" \
  NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
  NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
  NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
  NEXUSCORE_NODE_ID="scenario-folders" \
  NEXUSCORE_INSTANCE_LOCK="$WORK/folders.lock" \
  NEXUSCORE_RULES_ENABLED=1 \
  NEXUSCORE_SCENARIO_ENABLED=1 \
  NEXUSCORE_MODULES="notepadpp,obsidian" \
  NEXUSCORE_MODULE_NOTEPADPP_COMMAND="$BIN/notepadpp$EXE" \
  NEXUSCORE_MODULE_OBSIDIAN_COMMAND="$BIN/obsidian$EXE" \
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
      body="$(fapi "$FBASE/api/v1/events?limit=100" \
              | tr '{' '\n' | grep 'send_request' | head -1 \
              | sed -n 's/.*"payload":"\([^"]*\)".*/\1/p' | base64 -d 2>/dev/null)"
      if echo "$body" | grep -q '"content":"bar"' && echo "$body" | grep -q '"channel_id":"c1"'; then
        ok "the answer says what the note said, addressed back to where the message came from"
      else
        bad "the answer is wrong" "payload was: ${body:-<undecodable>}"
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
NEXUSCORE_NODE_ID="scenario-instances" \
NEXUSCORE_INSTANCE_LOCK="$WORK/instances.lock" \
NEXUSCORE_MODULES="notes-a,notes-b" \
NEXUSCORE_MODULE_NOTES_A_COMMAND="$BIN/notepadpp$EXE" \
NEXUSCORE_MODULE_NOTES_B_COMMAND="$BIN/notepadpp$EXE" \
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
  kill "$FOLDER_CORE_PID" 2>/dev/null; wait "$FOLDER_CORE_PID" 2>/dev/null; FOLDER_CORE_PID=""
  RPORT=$((PORT+5)); RBASE="http://127.0.0.1:$RPORT"
  NEXUSCORE_LISTEN_ADDR="127.0.0.1:$RPORT" \
  NEXUSCORE_ADMIN_TOKEN="$TOKEN" \
  NEXUSCORE_WEBHOOK_SECRET="scenario-webhook-secret" \
  NEXUSCORE_SECRETS_KEY="$(openssl rand -base64 32)" \
  NEXUSCORE_NODE_ID="scenario-restart" \
  NEXUSCORE_INSTANCE_LOCK="$WORK/restart.lock" \
  NEXUSCORE_RULES_ENABLED=1 \
  NEXUSCORE_SCENARIO_ENABLED=1 \
  NEXUSCORE_MODULES="notepadpp" \
  NEXUSCORE_MODULE_NOTEPADPP_COMMAND="$BIN/notepadpp$EXE" \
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
    # The census announces the note; one rule turns that into a read; the
    # scenario engine compiles what comes back. Nobody has touched the file.
    curl -s -m 10 -H "$AUTH" -X POST -H 'Content-Type: application/json' -d '{
      "name":"scenario: a note already present is read at boot",
      "topic":"module.notepadpp.file_changed","field":"op","equals":"existing",
      "action":{"kind":"publish","topic":"module.notepadpp.read_request"}}' \
      "$RBASE/api/v1/rules" >/dev/null

    reloaded=no
    for _ in $(seq 1 40); do
      grep -q 'scenario: loaded' "$WORK/restart.log" && { reloaded=yes; break; }
      sleep 0.5
    done
    if [ "$reloaded" != yes ]; then
      bad "the restarted Core did not pick the note back up" \
          "$(grep -iE 'scenario|announc' "$WORK/restart.log" | tail -3)"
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

echo
echo "== scenario-test: $pass passed, $fail failed =="
exit $fail
