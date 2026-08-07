#!/usr/bin/env bash
# credentials.sh — the one place live tokens are typed, and the one place the
# manual tests read them from.
#
# WHY THIS EXISTS
#   docs/MANUAL_TESTS.md §4 tells you to export six or seven variables by hand
#   at the start of every session. That is retyping a bot token into a terminal
#   several times a week, which is how one ends up pasted into the wrong window,
#   committed in a scratch file, or in a shell history that gets shared. It also
#   makes every live test start with five minutes of fetching values out of the
#   Discord portal again.
#
#   So: type them once into a file git cannot see, and source this.
#
#   The file is deliberately **not** in the repository and not created by any
#   commit. `.gitignore` covers it, and this script refuses to read one that
#   other users on the machine can read.
#
# USAGE
#   . scripts/manual/credentials.sh              # source it: exports + reports
#   ./scripts/manual/credentials.sh --check      # report only, exports nothing
#   ./scripts/manual/credentials.sh --seed URL TOKEN
#                                                # push the module credentials
#                                                # into a running Core's secrets
#
#   With no credentials file, it writes a template and tells you to fill it in.
#
# WHAT IT NEVER DOES
#   Print a value. Every line of output names a variable and says set or unset,
#   because the whole point is that these do not end up in a terminal scrollback
#   or a CI log.

set -uo pipefail

# The file lives beside the repo's other deployment inputs. Override with
# NEXUSCORE_CREDENTIALS to keep it outside the working tree entirely, which is
# the stronger option if you share this checkout.
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")/../.." && pwd)"
CRED="${NEXUSCORE_CREDENTIALS:-$ROOT/deploy/credentials.env}"

# Every variable the manual tests and the live modules read. Name, and whether
# a live procedure is skipped without it. Values are never echoed.
SECRET_KEYS="NEXUSCORE_DISCORD_BOT_TOKEN NEXUSCORE_TELEGRAM_BOT_TOKEN NEXUSCORE_AI_TEST_API_KEY"
PLAIN_KEYS="NEXUSCORE_DISCORD_TEST_CHANNEL_ID NEXUSCORE_TELEGRAM_TEST_CHAT_ID NEXUSCORE_AI_TEST_BASE_URL NEXUSCORE_AI_TEST_MODEL NEXUSCORE_DATABASE_URL"

write_template() {
  mkdir -p "$(dirname "$CRED")"
  umask 077
  cat > "$CRED" <<'TEMPLATE'
# NexusCore live-test credentials. NOT IN GIT — see .gitignore.
#
# Fill in what you have; leave the rest blank. A blank value means the live
# procedure that needs it is skipped, which is a refusal and not a failure.
# docs/ORDER_OF_WORK.md phase 0 says where each one comes from.
#
# Quote anything with a colon in it. A Telegram token is <digits>:<letters>.

# Discord — Developer Portal -> New Application -> Bot -> Reset Token.
# Enable the Message Content intent, or the module cannot connect.
NEXUSCORE_DISCORD_BOT_TOKEN=''
# Settings -> Advanced -> Developer Mode, then right-click the channel.
NEXUSCORE_DISCORD_TEST_CHANNEL_ID=''

# Telegram — @BotFather -> /newbot. For group messages also /setprivacy Disable.
NEXUSCORE_TELEGRAM_BOT_TOKEN=''
# Negative for groups. From getUpdates after messaging the bot.
NEXUSCORE_TELEGRAM_TEST_CHAT_ID=''

# AI — any OpenAI-compatible endpoint, including the /v1.
# http://localhost:11434/v1 for Ollama: no account, no bill.
NEXUSCORE_AI_TEST_BASE_URL=''
NEXUSCORE_AI_TEST_MODEL=''
# Required even when the endpoint ignores it; any placeholder works locally.
NEXUSCORE_AI_TEST_API_KEY=''

# PostgreSQL — needed by every procedure that outlives a restart.
NEXUSCORE_DATABASE_URL=''
TEMPLATE
  chmod 600 "$CRED" 2>/dev/null
  echo "credentials: wrote a template at $CRED"
  echo "             fill it in, then re-run. It is gitignored; keep it that way."
}

report() {
  local set_count=0 missing=""
  for k in $SECRET_KEYS $PLAIN_KEYS; do
    # Indirect expansion: the value is tested, never printed.
    if [ -n "${!k:-}" ]; then
      set_count=$((set_count+1))
      echo "  set    $k"
    else
      missing="$missing $k"
      echo "  unset  $k"
    fi
  done
  echo "credentials: $set_count set$( [ -n "$missing" ] && echo ", the rest skip their live procedure" )"
}

# --- the file ---------------------------------------------------------------
if [ ! -f "$CRED" ]; then
  write_template
  return 2 2>/dev/null || exit 2
fi

# Refuse a file other users can read. This is the whole security property the
# file has — there is no encryption here, only permissions — so a wrong mode is
# a refusal rather than a warning. Skipped where the OS has no such concept
# (Git Bash on Windows reports 0644 for everything under some setups), because
# refusing there would make the script unusable on the platform it is most for.
if command -v stat >/dev/null 2>&1; then
  mode="$(stat -c '%a' "$CRED" 2>/dev/null || stat -f '%A' "$CRED" 2>/dev/null || echo '')"
  case "$mode" in
    600|400|"") ;;
    *)
      if [ "$(uname -s 2>/dev/null)" != "${_msys:-}" ] && ! uname -s 2>/dev/null | grep -qiE 'mingw|msys|cygwin'; then
        echo "credentials: $CRED is mode $mode; it holds bot tokens." >&2
        echo "             chmod 600 '$CRED' and re-run." >&2
        return 2 2>/dev/null || exit 2
      fi
      ;;
  esac
fi

# --- load -------------------------------------------------------------------
# set -a exports everything the file assigns, which is the whole mechanism.
set -a
# shellcheck disable=SC1090
. "$CRED"
set +a

case "${1:---source}" in
  --check)
    report
    ;;
  --seed)
    # Push the module credentials into a *running* Core's secrets store, which
    # is where SETUP.md §4 says a live deployment keeps them — under
    # "<module id>.<name>", never in the environment. This is the bridge between
    # "typed once into a file" and "held by the thing that uses them".
    base="${2:-}"; token="${3:-}"
    if [ -z "$base" ] || [ -z "$token" ]; then
      echo "usage: $0 --seed http://127.0.0.1:8080 <admin token>" >&2
      exit 2
    fi
    seed_one() { # name value
      [ -n "$2" ] || { echo "  skip   $1 (not set)"; return; }
      code="$(curl -s -o /dev/null -w '%{http_code}' -m 10 \
              -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
              --data-binary @- -X PUT "$base/api/v1/secrets/$1" <<JSON
{"value":$(printf '%s' "$2" | sed 's/\\/\\\\/g; s/"/\\"/g; s/^/"/; s/$/"/')}
JSON
             )"
      case "$code" in
        204|200) echo "  stored $1" ;;
        *)       echo "  FAILED $1 (HTTP $code)" ;;
      esac
    }
    echo "credentials: seeding $base"
    seed_one discord.bot_token  "${NEXUSCORE_DISCORD_BOT_TOKEN:-}"
    seed_one telegram.bot_token "${NEXUSCORE_TELEGRAM_BOT_TOKEN:-}"
    seed_one ai.api_key         "${NEXUSCORE_AI_TEST_API_KEY:-}"
    echo "credentials: the values are in Core's secrets store; the file stays put"
    ;;
  *)
    echo "credentials: loaded from $CRED"
    report
    ;;
esac
