# Plan D — guidance for the next plan

Forward-looking notes from merging Plan D (the Discord module). The factual
record — what it added, file disposition, the event payload shapes, how to run
and test it, verification performed — lives in `mention.md`. This file is only
the things worth acting on in a later plan.

- **The module seam exists now; add modules through it, not through `main.go`.**
  `NEXUSCORE_MODULES` plus `NEXUSCORE_MODULE_<NAME>_COMMAND` / `_ADDR` is how a
  module is registered. Parts E–H should need no edit to `core/cmd/nexuscore`
  at all — the only reason to touch it again is to add an *in-process* module
  to `inProcessModules`, which no remaining part should need.

- **Copy `modules/discord`, not `modules/ping`, for the next real module.** Ping
  proves the contract; Discord is the first module that actually has to hold a
  credential, run a long-lived connection, consume a topic, and shut down
  cleanly. Telegram (Part E) is nearly the same shape: a bot token from
  `GetSecret`, an inbound `message_received` topic, an outbound `send_request`
  topic. Keep the payload field names parallel across modules so a consumer can
  treat "a chat message arrived" uniformly.

- **Consider promoting the send-request shape to a shared convention.** Discord
  defined `{channel_id, content, reply_to_message_id}` on its own, per its
  part's instructions. Once Telegram defines its own near-identical shape,
  the two are worth reconciling — either a documented convention or a shared
  message in `proto/`. Doing it once both exist is cheaper than guessing now.

- **A module's health is now more than "the process is up".** `HealthCheck`
  reports the live Gateway connection. Nothing consumes it yet: `Manager` has no
  periodic probe and `GET /api/v1/modules` still reports only the lifecycle
  status. Wiring a poll into `Manager` and surfacing it as a fourth status would
  make the dashboard's module rail show a module that is *running but
  disconnected* — the failure mode a long-lived connection actually has.

- **Nothing restarts a module whose Start failed.** `Manager.StartAll` isolates
  the failure and moves on, which is right, but a Discord module that started
  before its token was stored stays `failed` until an operator calls
  `POST /api/v1/modules/discord/start`. A supervised-restart policy is worth a
  plan of its own; don't bolt retry loops into individual modules, which is
  exactly what Plan D was told not to do.

- **`discordcheck` is a `cmd`, like `pingcheck` before it.** The Plan B note
  about promoting `pingcheck` into a build-tagged `go test` integration test now
  applies to two harnesses. Doing both at once, with a shared helper for
  "stand up real Core infrastructure and register one out-of-process module",
  is less work than doing either alone.
