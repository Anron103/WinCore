# NexusCore Telegram module

An out-of-process NexusCore module that connects to Telegram as a bot. Inbound
Telegram messages become events on Core's bus; events published on Core's bus
become outbound Telegram messages.

It has its own `go.mod` and its own `main`, and talks to Core **only** through
the gRPC contract in `proto/module.proto`. It imports `nexuscore/proto` and
`github.com/go-telegram/bot`, and never `core/internal/*`.

Updates arrive by **long polling** (`getUpdates`), not by webhook, so nothing
here needs a public HTTPS endpoint or an inbound port. Webhook mode is a later
optimisation, not a requirement for running the bot.

## Event contract

Both topics are in this module's own `module.telegram.` namespace, which is what
Core requires of anything a module publishes.

### `module.telegram.message_received` — published by this module

One inbound Telegram message, flattened so a consumer never needs the bot
library's types. Field names are deliberately the same as
`module.discord.message_received` for everything both platforms have, so a
consumer can treat "a chat message arrived" uniformly; `chat_id` stands where
Discord has `channel_id`.

```json
{
  "message_id": 42,
  "chat_id": -1001234567890,
  "chat_type": "supergroup",
  "chat_title": "NexusCore",
  "author_id": 5566778899,
  "author_username": "someone",
  "author_bot": false,
  "content": "hello there",
  "timestamp": "2026-07-26T12:00:00Z",
  "thread_id": 7
}
```

| Field | Notes |
| --- | --- |
| `message_id` | integer, and only unique **within its chat** — unlike Discord's snowflake |
| `chat_id` | user id for a private chat; negative for a group, supergroup or channel |
| `chat_type` | Telegram's own `private`, `group`, `supergroup` or `channel` |
| `chat_title` | omitted for a private chat |
| `author_id` / `author_username` | `0` / `""` for a channel post, which has no sending user |
| `content` | the message text, or the caption of a media message; may be empty |
| `timestamp` | Telegram's send time, RFC 3339 |
| `thread_id` | forum topic the message belongs to; omitted when there is none |

Message and channel-post updates are published. Edits, reactions, callback
queries and the rest are not even requested from Telegram. The bot's own
messages are never published, so a reply rule built on this topic cannot loop.

`timestamp` is Telegram's own send time. It is deliberately distinct from the
event's `created_at`, which Core assigns when it accepts the publish.

### `module.telegram.send_request` — consumed by this module

Publish one of these onto Core's bus and the module sends it to Telegram.
Anything may publish it — another module, a rule engine, or the admin API.

```json
{
  "chat_id": -1001234567890,
  "text": "hello from NexusCore",
  "reply_to_message_id": 42,
  "thread_id": 7
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `chat_id` | yes | Chat to send into: number, quoted number, or `"@channelusername"` |
| `text` | yes | Message text; Telegram rejects an empty message, so this module rejects it up front |
| `content` | — | Accepted as an alias for `text`, because that is what the Discord module calls the same field. `text` wins if both are set |
| `reply_to_message_id` | no | Send as a reply to that message in the same chat (sent anyway if the target was deleted) |
| `thread_id` | no | Forum topic to send into, as published on an inbound message's `thread_id` |

`chat_id` accepts a **quoted** number as well as a bare one on purpose: JSON
numbers are `float64` in many languages, and a full-width Telegram id does not
survive that round trip, so a publisher in one of those languages has to quote
it.

Unknown fields are ignored, so fields may be added later without breaking an
existing publisher — the same additive-only rule the proto contract states.

A malformed or failing request is logged and dropped. It never takes the poll
loop or the module down with it.

## Credentials

The bot token is read once per `Start`, over `CoreService.GetSecret`, under the
key `telegram.bot_token`. It is never read from an environment variable or a
config file, and it never appears in a log line or in an error returned to Core.

Store it in Core before starting the module:

```bash
curl -X PUT http://localhost:8080/api/v1/secrets/telegram.bot_token \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"value":"<bot token>"}'
```

Get the token from [@BotFather](https://t.me/BotFather) (`/newbot`). Telegram
puts the token in the **request path**, so any error carrying a URL carries the
credential — which is why this module supplies its own errors handler for the
bot library and passes everything through `scrub` before it is logged or
returned.

To receive ordinary group messages the bot must either be made a group
administrator or have **Group Privacy** turned off in BotFather
(`/setprivacy` → Disable); otherwise Telegram only delivers commands and
replies addressed to it. Messages in private chats always arrive.

## Running it

Core spawns and supervises the module; it is configured, not wired in code:

```bash
go build -o bin/telegram ./modules/telegram

export NEXUSCORE_MODULES=echo,telegram
export NEXUSCORE_MODULE_TELEGRAM_COMMAND=./bin/telegram
go run ./core/cmd/nexuscore
```

Core passes the two addresses over the environment at spawn time —
`NEXUSCORE_MODULE_ADDR` (where this module serves `ModuleService`) and
`NEXUSCORE_CORE_ADDR` (where it reaches `CoreService`) — never over gRPC. To run
the module process yourself instead, set both variables and point Core at it
with `NEXUSCORE_MODULE_TELEGRAM_ADDR` rather than `_COMMAND`.

## Lifecycle

- **Start** reads the token, connects to Telegram (the bot library's `getMe`,
  bounded by `initTimeout`), subscribes to `module.telegram.send_request`, and
  starts the poll loop — then returns. Telegram being unreachable, or the token
  being invalid, is an ordinary failure: `Start` returns a clear error and does
  not retry indefinitely, and Core's `Manager` isolates it from every other
  module.
- **Stop** cancels the module's context, which is the whole of shutting the bot
  down — it aborts the in-flight `getUpdates`, ends the poll loop and the update
  workers, and ends the subscription — then waits for in-flight publishes and
  only then closes the connection back to Core. It returns only once the module
  is fully stopped, with none of its goroutines left running.
- **HealthCheck** reports whether polling is *currently* active: the poll loop
  running **and** its most recent round trip to Telegram having succeeded.
  Neither alone is the truth — a loop spinning on DNS failures is running but
  not working — so the HTTP client the library polls with is wrapped
  (`poll.go`) to observe the outcome of every `getUpdates`.

## Rate limits

Two layers, because Telegram enforces its limits with `429` and it is cheaper
not to earn one:

- `throttle.go` spaces sends **per chat** at Telegram's documented per-chat
  ceiling of roughly 30 messages/second (`perChatRate`). Different chats never
  wait on each other. This keeps a burst of bus events from being fired at
  Telegram unbounded.
- `backoff.go` honours `retry_after` when Telegram says no anyway, bounded to
  `maxSendAttempts` tries and `maxRetryAfterWait` per wait, and cancellable by
  context — which is what lets `Stop` return promptly while a send is being
  rate-limited. Errors that aren't `429`s are returned on the first attempt; a
  bad chat id will not improve on a retry.

Telegram's *sustained* guidance for group chats is stricter than 30/second
(closer to one message per second, and about 20 per minute to the same group).
This module does not enforce that lower bound; it relies on `retry_after` for
it. A high-volume group publisher should pace itself.

## Known limits

- **The outbound subscription is not re-established if it breaks.** If Core
  restarts or the `SubscribeEvents` stream drops, the watch goroutine exits and
  nothing restarts it: inbound keeps working and `HealthCheck` keeps reporting
  healthy, because polling is still fine, while outbound is silently dead.
  Restart the module (`POST /api/v1/modules/telegram/start`) to recover. This is
  the same shape as the Discord module's `AUDIT.md` B-2.
- **Nothing polls `HealthCheck`.** The module answers it truthfully; no part of
  Core asks. `AUDIT.md` B-1.
- **Sends are serialised.** The outbound loop sends one message at a time, so
  per-chat spacing also spaces sends to *other* chats. That keeps bus order
  intact, at a ceiling of ~30 outbound messages/second overall.
- **Message length is not pre-validated.** `text` is only checked for being
  non-empty. Telegram's own 4096-character limit is enforced by Telegram, so an
  over-long message costs a request and comes back as a `400` in the log.
- **A burst of more than 64 send requests may lose some.** Core's event bus
  gives each subscriber a 64-event buffer and drops rather than blocks when it is
  full. That is Core's documented behaviour, not this module's.
- **Only one bot process may poll a token.** Telegram answers a second
  `getUpdates` for the same token with `409 Conflict`. Running two Cores against
  one token, or leaving a webhook registered, will show up as repeated `409`s in
  the log.

## Tests

```bash
go test ./modules/telegram/...                          # offline unit tests
go build -o bin/telegram ./modules/telegram
go run ./core/cmd/telegramcheck -telegram bin/telegram   # cross-process, offline
```

`telegramcheck` runs the module through `grpcmodule` and a real `module.Manager`
and proves the contract without contacting Telegram: the token comes from Core
under exactly `telegram.bot_token`, a missing token is a clean Start failure that
Core survives, no token reaches the error Core receives, and Stop leaves nothing
behind. Setting `NEXUSCORE_TELEGRAM_BOT_TOKEN` (and optionally
`NEXUSCORE_TELEGRAM_TEST_CHAT_ID`) additionally runs the live checks; without
them that part self-skips. Both are wired into `./autotest.sh`.
