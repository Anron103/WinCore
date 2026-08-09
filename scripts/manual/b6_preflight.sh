#!/usr/bin/env bash
# b6_preflight.sh — is this machine ready to run the scenario for real?
#
# WHY THIS FILE EXISTS
#   docs/ORDER_OF_WORK.md B6 is the first time everything runs against real
#   things: PostgreSQL, real Notepad++ and Obsidian folders, a real Discord bot
#   and a real Telegram bot. Everything before it is verified against memstore
#   and a simulated message.
#
#   B6 names four traps. Two of them are silent — the module starts, the bot
#   connects, and nothing arrives — and those two are why this script exists:
#
#     - migrations not applied, because pgstore.Open does not run them (KB-16);
#     - Telegram privacy mode on, so group messages never arrive at all.
#
#   The other two announce themselves and are checked here only because finding
#   out now is cheaper than reading a start failure:
#
#     - two folder modules pointed at one folder (KB-9), refused at Start;
#     - Discord's Message Content intent off, which closes the gateway with
#       4014 and fails Start. See check 3 — this one used to be checked with
#       the wrong oracle and failed a bot that was working.
#
#   Each one costs an hour to diagnose from the symptom and a second to check in
#   advance. That is all this script is: the checks, before the live run, so a
#   failure names itself instead of looking like a bug in the scenario engine.
#
#   It writes nothing you keep and sends nothing. No rows are inserted, no
#   message is sent to Discord or Telegram, no Core is started. The one thing it
#   does write is a dot-prefixed probe file in each watched folder, removed
#   immediately, because "is this folder writable" cannot be answered on Windows
#   by looking — an ACL that denies writes still reports the directory as
#   present, and both folder modules write into their folder by design.
#
# WHAT IT DELIBERATELY DOES NOT DO
#   It does not start Core and it does not type in a Discord channel. B6's
#   "done when" is a person typing `foo` and reading `bar`, and that last step
#   is irreducibly human — not because automating it is hard, but because the
#   engine ignores messages whose author is a bot (docs/SCENARIO_SPEC.md §6). A
#   script that sent the message as the bot would be testing a path the design
#   switches off on purpose. Run this, then follow the command it prints.
#
# REQUIRES
#   - This repository, and Go 1.22.x on PATH. Run from the repository root.
#   - psql on PATH, and NEXUSCORE_DATABASE_URL pointing at the database B6 will
#     use. It only reads: one connection, one catalogue query.
#   - The live credentials, in the environment. The one place they are typed is
#     scripts/manual/credentials.sh — source that first:
#         . scripts/manual/credentials.sh
#   - curl, for two read-only API calls: Discord's /applications/@me and
#     Telegram's getMe. Neither sends a message.
#   - NEXUSCORE_NOTEPADPP_FOLDER_PATH and NEXUSCORE_OBSIDIAN_VAULT_PATH set to
#     the real folders you intend to use.
#
# RUN, from the repository root
#   ./scripts/manual/b6_preflight.sh
#
# EXPECTED OUTPUT
#   A PASS line per check, then:
#       == b6_preflight: N passed, 0 failed — ready for B6 ==
#   followed by the exact command to start Core.
#
#   A missing prerequisite is a **refusal, not a failure**: exit 2, one line
#   saying which variable or tool is absent, and nothing else run. That is the
#   convention the other scripts in this directory use.
#
#   Exit status is the number of failed checks, so
#   `if ./scripts/manual/b6_preflight.sh; then` is meaningful.
#
# WHAT A PASS DOES NOT COVER
#   Whether the bot is actually in the server you think, whether the channel id
#   is one it can post to, and whether Notepad++ is configured to save in a way
#   fsnotify sees (a save is a delete-and-rewrite on some settings — mergeOp
#   handles it, but only synthetically so far). Those need the live run. It also
#   does not check that tokens are in the secrets store rather than the
#   environment: this script reads them from the environment *because* the
#   harnesses do, and SETUP.md §4 is where they belong for a real deployment.

set -uo pipefail

pass=0; fail=0; skipped=0
ok()   { echo "PASS  $1"; pass=$((pass+1)); }
bad()  { echo "FAIL  $1"; [ $# -gt 1 ] && echo "        $2"; fail=$((fail+1)); }
# A skip is not a pass. B6 needs every one of these, so a run that skipped any
# of them must not end by saying "ready" — that is how a check nobody performed
# gets ticked.
skip() { echo "SKIP  $1"; [ $# -gt 1 ] && echo "        $2"; skipped=$((skipped+1)); }
refuse() { echo "REFUSED: $1" >&2; exit 2; }

# --- refusals: things without which no check below means anything -----------

[ -f go.work ] && [ -d core/cmd/nexuscore ] \
  || refuse "run this from the repository root — go.work and core/cmd/nexuscore are not here"

command -v go >/dev/null   || refuse "go is not on PATH"
command -v curl >/dev/null || refuse "curl is not on PATH"

: "${NEXUSCORE_DATABASE_URL:=}"
[ -n "$NEXUSCORE_DATABASE_URL" ] || refuse \
  "NEXUSCORE_DATABASE_URL is not set. B6 needs PostgreSQL: captures must outlive a
         restart, and memstore answers 'give' with nothing after every boot.
         cd deploy && docker compose -f docker-compose.dev.yml up -d"

command -v psql >/dev/null || refuse "psql is not on PATH; it is how the migration check reads the catalogue"

echo "== b6_preflight =="
echo

# --- 1. PostgreSQL is there, and new enough ---------------------------------

# Options before the connection string. Windows psql stops reading options at
# the first non-option argument, so `psql "$URL" -tAc ...` takes -tAc as the
# username, ignores the query, and opens an *interactive* session — which hangs
# this script on a terminal instead of failing it. KB-55.
srv="$(psql -d "$NEXUSCORE_DATABASE_URL" -tAc 'SHOW server_version' 2>&1)"
if [ $? -ne 0 ]; then
  bad "the database is not reachable" "$srv"
  srv=""
else
  major="${srv%%.*}"
  if [ "${major:-0}" -ge 15 ] 2>/dev/null; then
    ok "PostgreSQL $srv is reachable and is 15 or newer"
  else
    bad "PostgreSQL is $srv; 15 or newer is required" \
        "sync needs wal_level=logical and row filters, which arrived in 15"
  fi
fi

# --- 2. Migrations applied (KB-16) ------------------------------------------
#
# The one that costs the most to diagnose: pgstore.Open touches no table, so a
# Core against an unmigrated database starts cleanly and fails on the first
# write — which looks like the module that happened to write first.
if [ -n "$srv" ]; then
  want="events module_records rules schedules tasks workflows workflow_runs"
  missing=""
  for t in $want; do
    got="$(psql -d "$NEXUSCORE_DATABASE_URL" -tAc \
          "SELECT to_regclass('public.$t') IS NOT NULL" 2>/dev/null | tr -d '[:space:]')"
    [ "$got" = "t" ] || missing="$missing $t"
  done
  if [ -z "$missing" ]; then
    ok "every table B6 writes to exists — the migrations have been applied"
  else
    bad "these tables are missing:$missing" \
        "pgstore.Open does not run migrations (KB-16). Apply them, in order:
          for f in deploy/migrations/*.sql; do psql -d \"\$NEXUSCORE_DATABASE_URL\" -v ON_ERROR_STOP=1 -f \"\$f\"; done"
  fi
fi

# --- 3. Discord: the token works -------------------------------------------
#
# This used to FAIL when the application's flags did not carry a Message
# Content bit, and it was wrong twice over.
#
# First, the oracle. `flags` is documented as the app's *legacy public* flags,
# and for an unverified bot under 100 servers the portal toggle need not appear
# in it at all: a working bot with the intent enabled reports flags=128, which
# is not a documented public flag and says nothing about intents either way. The
# check called a live, correctly-configured bot broken.
#
# Second, and the reason no replacement oracle is needed: **this trap is not
# silent in this system.** modules/discord asks for IntentsMessageContent at
# identify (module.go, inboundIntents), and Discord answers a privileged intent
# that is not enabled by closing the connection with 4014 — so Start fails,
# loudly, naming the gateway. "Every message arrives empty and nothing is
# logged" is the symptom for a bot that never requested the intent, which is not
# this one. The gateway is the authority and it already reports.
#
# So: the token is checked (a 401 here is real and cheap to find early), the
# flags are reported when they happen to say something, and neither is allowed
# to fail a run.
: "${NEXUSCORE_DISCORD_BOT_TOKEN:=}"
if [ -z "$NEXUSCORE_DISCORD_BOT_TOKEN" ]; then
  skip "Discord: NEXUSCORE_DISCORD_BOT_TOKEN is not set" \
       "source scripts/manual/credentials.sh, or leave Discord out of NEXUSCORE_MODULES"
else
  app="$(curl -sS -m 20 -H "Authorization: Bot $NEXUSCORE_DISCORD_BOT_TOKEN" \
        https://discord.com/api/v10/applications/@me 2>&1)"
  case "$app" in
    *401*|*'"message": "401'*|*Unauthorized*)
      bad "Discord: the token was rejected (401)" "reset it in the Developer Portal and re-enter it" ;;
    *'"flags"'*)
      flags="$(printf '%s' "$app" | sed -n 's/.*"flags":[[:space:]]*\([0-9]*\).*/\1/p')"
      # GATEWAY_MESSAGE_CONTENT = 1<<18, GATEWAY_MESSAGE_CONTENT_LIMITED = 1<<19.
      if [ $(( ${flags:-0} & 262144 )) -ne 0 ] || [ $(( ${flags:-0} & 524288 )) -ne 0 ]; then
        ok "Discord: the token works, and the app's flags confirm Message Content"
      else
        ok "Discord: the token works"
        echo "NOTE  the app's flags ($flags) carry no Message Content bit. That is expected for an
        unverified bot under 100 servers and does NOT mean the intent is off — the flags
        field is the legacy public set. The gateway is the authority: the module asks for
        the intent at identify, so if it were off, Start would fail with close code 4014.
        A Discord module that starts has proved it."
      fi
      ;;
    *)
      bad "Discord: the API did not answer" \
          "$(printf '%s' "$app" | head -c 200)" ;;
  esac
fi

# --- 4. Telegram: the token works, and privacy mode is off ------------------
#
# With privacy mode on a bot in a group only receives messages that start with a
# command or name it. A scenario matching a substring never fires, and again
# nothing says so.
: "${NEXUSCORE_TELEGRAM_BOT_TOKEN:=}"
if [ -z "$NEXUSCORE_TELEGRAM_BOT_TOKEN" ]; then
  skip "Telegram: NEXUSCORE_TELEGRAM_BOT_TOKEN is not set" \
       "source scripts/manual/credentials.sh, or leave Telegram out of NEXUSCORE_MODULES"
else
  me="$(curl -sS -m 20 "https://api.telegram.org/bot$NEXUSCORE_TELEGRAM_BOT_TOKEN/getMe" 2>&1)"
  case "$me" in
    *'"can_read_all_group_messages":true'*)
      ok "Telegram: the token works and privacy mode is off — group messages will arrive" ;;
    *'"can_read_all_group_messages":false'*)
      bad "Telegram: privacy mode is ON" \
          "in a group the bot only sees messages addressed to it, so a substring match never fires.
        @BotFather -> /setprivacy -> Disable, then remove and re-add the bot to the group.
        (A one-to-one chat with the bot is unaffected; this only matters for groups.)" ;;
    *'"ok":false'*|*401*)
      bad "Telegram: the token was rejected" "$(printf '%s' "$me" | head -c 200)" ;;
    *)
      bad "Telegram: could not ask the API about privacy mode" \
          "$(printf '%s' "$me" | head -c 200)" ;;
  esac
fi

# --- 5. The two folders: real, writable, and not the same one ---------------
: "${NEXUSCORE_NOTEPADPP_FOLDER_PATH:=}"
: "${NEXUSCORE_OBSIDIAN_VAULT_PATH:=}"
if [ -z "$NEXUSCORE_NOTEPADPP_FOLDER_PATH" ] || [ -z "$NEXUSCORE_OBSIDIAN_VAULT_PATH" ]; then
  skip "folders: NEXUSCORE_NOTEPADPP_FOLDER_PATH / NEXUSCORE_OBSIDIAN_VAULT_PATH not both set" \
       "B6 needs the two real folders; the scenario is a note in one, copied into the other"
else
  folders_ok=yes
  for pair in "notepadpp:$NEXUSCORE_NOTEPADPP_FOLDER_PATH" "obsidian:$NEXUSCORE_OBSIDIAN_VAULT_PATH"; do
    name="${pair%%:*}"; dir="${pair#*:}"
    if [ ! -d "$dir" ]; then
      bad "$name: $dir is not a folder" "the module refuses to start without it"
      folders_ok=no
    elif ! touch "$dir/.nexuscore-preflight-probe" 2>/dev/null; then
      bad "$name: $dir is not writable" \
          "both folder modules write into their folder by design — an unwritable one fails at Start"
      folders_ok=no
    else
      rm -f "$dir/.nexuscore-preflight-probe"
    fi
  done
  [ "$folders_ok" = yes ] && ok "both folders exist and are writable"

  # KB-9: one folder, two watchers. Refused at Start now, but finding out here
  # is cheaper than reading a start failure.
  a="$(cd "$NEXUSCORE_NOTEPADPP_FOLDER_PATH" 2>/dev/null && pwd -P)"
  b="$(cd "$NEXUSCORE_OBSIDIAN_VAULT_PATH" 2>/dev/null && pwd -P)"
  if [ -n "$a" ] && [ "$a" = "$b" ]; then
    bad "both modules are pointed at the same folder" \
        "every save would be published twice and each module would announce the other's writes.
        The second module to start now refuses (KB-9); give them separate folders."
  elif [ -n "$a" ]; then
    ok "the two folders are distinct"
  fi

  # A claim marker left by a crashed run. Reclaimed automatically when its pid
  # is gone or recycled, so this is a note, not a failure.
  for dir in "$NEXUSCORE_NOTEPADPP_FOLDER_PATH" "$NEXUSCORE_OBSIDIAN_VAULT_PATH"; do
    [ -f "$dir/.nexuscore-folder-owner" ] && \
      echo "NOTE  $dir still holds a claim marker from an earlier run;
        it is reclaimed on start if that process is gone. Contents:
        $(head -c 200 "$dir/.nexuscore-folder-owner" | tr '\n' ' ')"
  done
fi

# --- 6. It builds --------------------------------------------------------------
#
# -o a real temp path, not /dev/null: this script's whole point is a Windows run,
# and there is no /dev/null there — Go would try to create a file called
# \dev\null on the current drive and fail for a reason that has nothing to do
# with the build.
btmp="$(mktemp -d)"
if go build -o "$btmp/nexuscore.probe" ./core/cmd/nexuscore 2>"$btmp/build.log"; then
  ok "Core builds"
else
  bad "Core does not build" "$(head -3 "$btmp/build.log")"
fi
rm -rf "$btmp"

echo
if [ "$fail" -eq 0 ] && [ "$skipped" -gt 0 ]; then
  echo "== b6_preflight: $pass passed, 0 failed, $skipped SKIPPED =="
  echo
  echo "Not ready: a skipped check is not a passed one, and B6 needs every one of"
  echo "them. Set what the SKIP lines name and run this again."
  exit 1
elif [ "$fail" -eq 0 ]; then
  echo "== b6_preflight: $pass passed, 0 failed — ready for B6 =="
  cat <<'NEXT'

Next, from the repository root:

  mkdir -p bin
  for m in notepadpp obsidian discord telegram; do go build -o "bin/$m" "./modules/$m"; done
  go build -o bin/nexuscore ./core/cmd/nexuscore

  NEXUSCORE_ADMIN_TOKEN=…  NEXUSCORE_WEBHOOK_SECRET=…  NEXUSCORE_SECRETS_KEY=… \
  NEXUSCORE_DATABASE_URL="$NEXUSCORE_DATABASE_URL" \
  NEXUSCORE_RULES_ENABLED=1 \
  NEXUSCORE_SCENARIO_ENABLED=1 \
  NEXUSCORE_MODULES=notepadpp,obsidian,discord,telegram \
  NEXUSCORE_MODULE_NOTEPADPP_COMMAND=./bin/notepadpp \
  NEXUSCORE_MODULE_OBSIDIAN_COMMAND=./bin/obsidian \
  NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord \
  NEXUSCORE_MODULE_TELEGRAM_COMMAND=./bin/telegram \
  ./bin/nexuscore

Then the two transfer rules (docs/ORDER_OF_WORK.md B1), the note from
SCENARIO_SPEC §3 saved in the Notepad++ folder, and — the part no script does —
type `foo` in your Discord channel. The bot should say `bar`.

THE ONE THING ABOVE THAT IS NOT CHECKED, AND THE MOST LIKELY WAY B6 STOPS:
the bot tokens must be in the **secrets store**, under discord.bot_token and
telegram.bot_token. This script validated the tokens in your *environment*,
because that is where the §4 harnesses read them from — a module under Core
reads its own from the secrets store and cannot see the environment at all.
They are two different places and they can hold two different values, so a
PASS above does not mean the modules will start. Storing a secret is an API
call, so it can only be done once Core is up:

  read -rs -p 'Discord bot token: ' D; echo
  curl -s -X PUT -H "Authorization: Bearer \$NEXUSCORE_ADMIN_TOKEN" \\
       -H 'Content-Type: application/json' -d "{\\"value\\":\\"\$D\\"}" \\
       http://localhost:8080/api/v1/secrets/discord.bot_token
  curl -s -X POST -H "Authorization: Bearer \$NEXUSCORE_ADMIN_TOKEN" \\
       http://localhost:8080/api/v1/modules/discord/start

MANUAL_TESTS.md §9.2 is this with both modules and the expected output.
An unstored token is 'secret "…" is not set' at Start; a wrong one is
websocket close 4004. Neither is a defect in Core.
NEXT
else
  echo "== b6_preflight: $pass passed, $fail failed =="
fi
exit "$fail"
