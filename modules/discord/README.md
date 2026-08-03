# NexusCore Discord module

An out-of-process NexusCore module that connects to Discord as a bot. Inbound
Discord messages become events on Core's bus; events published on Core's bus
become outbound Discord messages.

It has its own `go.mod` and its own `main`, and talks to Core **only** through
the gRPC contract in `proto/module.proto`. It imports `nexuscore/proto` and
`github.com/bwmarrin/discordgo`, and never `core/internal/*`.

## Event contract

Both topics are in this module's own `module.discord.` namespace, which is what
Core requires of anything a module publishes.

### `module.discord.message_received` — published by this module

One inbound Discord message, flattened so a consumer never needs DiscordGo's
types. `guild_id` is omitted for a direct message. The bot's own messages are
never published, so a reply rule built on this topic cannot loop.

```json
{
  "message_id": "1234567890",
  "channel_id": "9876543210",
  "guild_id": "1122334455",
  "author_id": "5566778899",
  "author_username": "someone",
  "author_bot": false,
  "content": "hello there",
  "timestamp": "2026-07-25T12:00:00Z"
}
```

`timestamp` is Discord's own send time. It is deliberately distinct from the
event's `created_at`, which Core assigns when it accepts the publish.

### `module.discord.send_request` — consumed by this module

Publish one of these onto Core's bus and the module posts it to Discord.
Anything may publish it — another module, a rule engine, or the admin API.

```json
{
  "channel_id": "9876543210",
  "content": "hello from NexusCore",
  "reply_to_message_id": "1234567890"
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `channel_id` | yes | Discord channel (or DM channel) to post into |
| `content` | yes | Message text; Discord rejects an empty message, so this module rejects it up front |
| `reply_to_message_id` | no | Post as a reply to that message in the same channel |

Unknown fields are ignored, so fields may be added later without breaking an
existing publisher — the same additive-only rule the proto contract states.

A malformed or failing request is logged and dropped. It never takes the
Gateway connection or the module down with it.

## Credentials

The bot token is read once per `Start`, over `CoreService.GetSecret`, under the
key `discord.bot_token`. It is never read from an environment variable or a
config file, and it never appears in a log line or in an error returned to
Core.

Store it in Core before starting the module:

```bash
curl -X PUT http://localhost:8080/api/v1/secrets/discord.bot_token \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"value":"<bot token>"}'
```

### The Message Content intent, and how to avoid needing it

By default the module reads messages, which requires the **Message Content**
privileged intent enabled for the application in the Discord developer portal
(**Bot** → *Privileged Gateway Intents*, then Save). Without it Discord
delivers an empty `content` for every message the bot did not send, was not
mentioned in, and did not receive as a DM.

Passing a privileged intent that is not enabled there does not degrade — it
fails. Discord closes the Gateway with **close code 4014** and `Start` returns:

```
discord: open gateway (...): websocket: close 4014: Disallowed intent(s).
```

**A Core that only sends messages does not need any of this.** Set:

```bash
export NEXUSCORE_DISCORD_INBOUND=false
```

and the module identifies with no intents at all, registers no message handler,
and publishes nothing on `module.discord.message_received`. Sending goes over
the REST API and is unaffected. Past 10,000 users Discord requires a review
before the privileged toggle works at all, so this is the difference between
configuring a module and waiting on an approval.

Unset means `true`, which is the behaviour this module has always had. A value
that is not a boolean is refused at `Start` rather than read as `false`: a
misspelled `false` that quietly disabled reading would look like Discord failing
to deliver.

## Running it

Core spawns and supervises the module; it is configured, not wired in code:

```bash
go build -o bin/discord ./modules/discord

export NEXUSCORE_MODULES=echo,discord
export NEXUSCORE_MODULE_DISCORD_COMMAND=./bin/discord
go run ./core/cmd/nexuscore
```

Core passes the two addresses over the environment at spawn time —
`NEXUSCORE_MODULE_ADDR` (where this module serves `ModuleService`) and
`NEXUSCORE_CORE_ADDR` (where it reaches `CoreService`) — never over gRPC. To
run the module process yourself instead, set both variables and point Core at
it with `NEXUSCORE_MODULE_DISCORD_ADDR` rather than `_COMMAND`.

## Lifecycle

- **Start** reads the token, opens the Gateway, registers the message handler,
  and subscribes to `module.discord.send_request` — then returns. Discord being
  unreachable is an ordinary failure: `Start` returns a clear error and does not
  retry indefinitely, and Core's `Manager` isolates it from every other module.
- **Stop** cancels the subscription, closes the Gateway, waits for in-flight
  publishes, and then closes the connection back to Core. It returns only once
  the module is fully stopped, with none of its goroutines left running.
- **HealthCheck** reports whether the Gateway connection is *currently* open,
  tracked from DiscordGo's `Connect`/`Disconnect` events — not merely whether
  the process is alive.

## Rate limits

DiscordGo can retry `429`s itself, but it does so with a bare `time.Sleep` that
`Stop` cannot interrupt. This module turns that off
(`Session.ShouldRetryOnRateLimit = false`) and retries in `sendWithBackoff`
instead, honouring Discord's `Retry-After`, bounded to `maxSendAttempts` tries
and `maxRetryAfterWait` per wait, and cancellable — which is what lets `Stop`
return promptly while a send is being rate-limited. Errors that aren't `429`s
are returned on the first attempt; a bad channel id will not improve on a
retry.

## Known limits

- **The outbound subscription is not re-established if it breaks.** If Core
  restarts or the `SubscribeEvents` stream drops, the watch goroutine exits and
  nothing restarts it: inbound keeps working and `HealthCheck` keeps reporting
  healthy, because the Gateway is still open, while outbound is silently dead.
  Restart the module (`POST /api/v1/modules/discord/start`) to recover.
  Recorded as `AUDIT.md` B-2.
- **Nothing polls `HealthCheck`.** The module answers it truthfully; no part of
  Core asks. `AUDIT.md` B-1.
- **Message length is not pre-validated.** `content` is only checked for being
  non-empty. Discord's own 2000-character limit is enforced by Discord, so an
  over-long message costs a request and comes back as a `400` in the log.
- **A burst of more than 64 send requests may lose some.** Core's event bus
  gives each subscriber a 64-event buffer and drops rather than blocks when it
  is full. That is Core's documented behaviour, not this module's.

## Tests

```bash
go test ./modules/discord/...                       # offline unit tests
go build -o bin/discord ./modules/discord
go run ./core/cmd/discordcheck -discord bin/discord  # cross-process, offline
```

`discordcheck` runs the module through `grpcmodule` and a real `module.Manager`
and proves the contract without contacting Discord: the token comes from Core
under exactly `discord.bot_token`, a missing token is a clean Start failure that
Core survives, no token reaches the error Core receives, and Stop leaves nothing
behind. Setting `NEXUSCORE_DISCORD_BOT_TOKEN` (and optionally
`NEXUSCORE_DISCORD_TEST_CHANNEL_ID`) additionally runs the live checks; without
them that part self-skips. Both are wired into `./autotest.sh`.
