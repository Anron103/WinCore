# NexusCore AI module

An out-of-process NexusCore module that answers completion requests. Publish a
`module.ai.completion_request` event on Core's bus and this module calls an
external AI API over HTTP and publishes the answer back as a
`module.ai.completion_result` event, correlated with the request.

It has its own `go.mod` and its own `main`, and talks to Core **only** through
the gRPC contract in `proto/module.proto`. It imports `nexuscore/proto` and the
standard library — never `core/internal/*`, and no third-party HTTP or AI SDK.

It is **provider-agnostic by design**: no vendor is named in its interface or
hardcoded anywhere in its code. The internal seam is one method —

```go
type completer interface {
    Complete(ctx context.Context, req completion) (string, error)
}
```

— and the one implementation wired up (`provider.go`) speaks the
OpenAI-compatible chat-completions request shape against a **configurable base
URL and model name**. That shape was chosen because several providers serve it
under their own base URLs, so a single implementation is not locked to the
vendor that originated it. A second provider that speaks something else is a
second implementation of those two lines and nothing else changes.

**Local model inference is out of scope.** This module calls an API over HTTP.
Running a model in-process would be a different module.

## Event contract

Both topics are in this module's own `module.ai.` namespace, which is what Core
requires of anything a module publishes.

### `module.ai.completion_request` — consumed by this module

Publish one of these onto Core's bus and the module answers it. Anything may
publish it — another module, a rule engine, or the admin API.

```json
{
  "request_id": "digest-2026-07-27",
  "prompt": "Summarise the thread below in three bullets.",
  "system": "You are terse.",
  "model": "some-other-model",
  "max_tokens": 400,
  "temperature": 0.2
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `prompt` | yes | The user message to complete |
| `request_id` | no | Your own correlation key, echoed back on the result. Without one the result is correlated by the request event's Core-assigned id |
| `system` | no | System/instruction message sent ahead of the prompt; omitted entirely when unset |
| `model` | no | Overrides `NEXUSCORE_AI_MODEL` for this one request |
| `max_tokens` | no | Caps the completion length; omitted means the provider's default |
| `temperature` | no | Passed through. An explicit `0` is distinguishable from "not specified", so a deterministic completion is askable for |

Unknown fields are ignored, so fields may be added later without breaking an
existing publisher — the same additive-only rule the proto contract states.

### `module.ai.completion_result` — published by this module

**Every request gets exactly one result**, success or failure.

```json
{
  "request_id": "digest-2026-07-27",
  "event_id": "evt-1f3a…",
  "ok": true,
  "completion": "…",
  "model": "some-model"
}
```

```json
{
  "request_id": "evt-1f3a…",
  "event_id": "evt-1f3a…",
  "ok": false,
  "error": "provider returned 503: upstream unavailable"
}
```

| Field | Meaning |
| --- | --- |
| `request_id` | The request's own `request_id`, or the request event's id when it had none |
| `event_id` | Always the request event's Core-assigned id, so either kind of publisher can correlate |
| `ok` | What to branch on |
| `completion` | The generated text (present when `ok`) |
| `model` | The model the request was actually sent with |
| `error` | Why it failed (present when not `ok`) |

**Correlation.** A publisher that supplies `request_id` matches on that. A
publisher that does not matches on `event_id`, which is the id Core returned to
it from `PublishEvent`. Both are always present on the result.

**Failures are events, not silence.** A malformed payload, a timeout and a
provider refusal all arrive as `ok:false` with a readable `error`. The module
does not crash, does not retry, and does not drop the request — a caller waiting
on a completion needs to see the failure.

## Credentials

The API key is read once per `Start`, over `CoreService.GetSecret`, under the
key `ai.api_key`. It is never read from an environment variable or a config
file, and it never appears in a log line, in an error returned to Core, or in a
result event.

Store it in Core before starting the module:

```bash
curl -X PUT http://localhost:8080/api/v1/secrets/ai.api_key \
  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"value":"<api key>"}'
```

The key travels to the provider as an `Authorization: Bearer` header and nowhere
else — never in a URL, which is the thing that ends up in logs. Some providers
quote the rejected credential back in their own error body, so everything
foreign is passed through `scrub` before it is logged or published; `aicheck`
proves this against a provider that does exactly that.

## Configuration

The base URL and model name are **not** secrets, so they arrive over the
environment at spawn time rather than over gRPC — the convention
`proto/module.proto` states for exactly this kind of setting. Set them on Core;
`grpcmodule` spawns the module with Core's environment.

| Variable | Required | Meaning |
| --- | --- | --- |
| `NEXUSCORE_AI_BASE_URL` | yes | Base URL of an OpenAI-compatible API, e.g. `https://api.example.com/v1`. `/chat/completions` is appended (a URL that already ends in it is used as-is) |
| `NEXUSCORE_AI_MODEL` | yes | Model name sent with each request that does not override it |

Neither has a default, deliberately: a default base URL would hardcode the
vendor this module exists not to name, and a default model would be a name only
one provider recognises. A missing or malformed value is a clear `Start`
failure, before any network call.

## Running it

Core spawns and supervises the module; it is configured, not wired in code:

```bash
go build -o bin/ai ./modules/ai

export NEXUSCORE_MODULES=echo,ai
export NEXUSCORE_MODULE_AI_COMMAND=./bin/ai
export NEXUSCORE_AI_BASE_URL=https://api.example.com/v1
export NEXUSCORE_AI_MODEL=<model name>
go run ./core/cmd/nexuscore
```

Core passes the two addresses over the environment at spawn time —
`NEXUSCORE_MODULE_ADDR` (where this module serves `ModuleService`) and
`NEXUSCORE_CORE_ADDR` (where it reaches `CoreService`) — never over gRPC. To run
the module process yourself instead, set both variables and point Core at it
with `NEXUSCORE_MODULE_AI_ADDR` rather than `_COMMAND`.

## Lifecycle

- **Start** reads the configuration (first, because it needs no network), dials
  Core, reads the API key, and subscribes to `module.ai.completion_request` —
  then returns. The subscription is opened synchronously so that failing to
  subscribe is a `Start` error rather than a module that comes up and quietly
  answers nothing. A missing setting or a missing key is an ordinary failure:
  `Start` returns a clear error and does not retry, and Core's `Manager`
  isolates it from every other module.
- **Stop** cancels the module's context, which ends the subscription and aborts
  every in-flight provider call, then waits for in-flight results to be
  published and only then closes the connection back to Core — in that order,
  because a completion that is still publishing needs Core reachable to finish.
  It returns only once no goroutine of this module's is left running.
- **HealthCheck** reports whether the module can *currently* answer a request:
  it is subscribed **and** the provider is answering. Neither alone is the
  truth. A `429` counts as answering (being rate-limited means we are being
  served); a transport failure, a `401`/`403`, a `404` (the base URL does not
  serve this route) and any `5xx` do not.

## Concurrency and timeouts

- Requests are handled **concurrently, up to `maxInFlight` (4) at a time**. A
  completion takes seconds where a chat message takes milliseconds, so a serial
  loop would make one slow request delay every request behind it — and Core's
  bus buffers only 64 events per subscriber. The cap is what stops a burst from
  opening an unbounded number of connections to the provider.
- One provider call is bounded by `completionTimeout` (120s). A provider that
  stops answering costs one failed result, not a stuck goroutine, and the
  failure says so distinctly rather than as "context canceled".
- Publishing one result is bounded by `publishTimeout` (10s), which is also the
  longest a single stuck publish can hold `Stop` up.

## Known limits

- **A request published in the instant after `Start` may reach nobody.**
  `CoreService.SubscribeEvents` returns a stream to the module as soon as the
  RPC is sent, so Core's handler may not have taken out the bus subscription yet
  when `Start` returns. The contract has no readiness signal to wait for. It is
  microseconds wide in practice, and not specific to this module — every module
  that subscribes has it — but this is the first module a publisher talks to
  *by* publishing, so it is the first place it shows. A publisher that cares
  should republish if no result arrives; `aicheck` does exactly that, and
  `PLAN_BDEFGH_MERGE.md` records the Core-side fix.
- **The subscription is not re-established if it breaks.** If Core restarts or
  the `SubscribeEvents` stream drops, the watch goroutine exits and nothing
  restarts it: the module goes quiet, and `HealthCheck` reports it (unlike the
  Discord and Telegram modules, whose health is not tied to their outbound
  subscription). Restart the module (`POST /api/v1/modules/ai/start`) to
  recover. Same shape as `AUDIT.md` B-2.
- **Nothing polls `HealthCheck`.** The module answers it truthfully; no part of
  Core asks. `AUDIT.md` B-1.
- **No retries.** A failed request is reported, not retried. Retrying a
  completion costs real money and may not be idempotent for the caller, so the
  decision belongs to whoever published the request.
- **A burst of more than 64 requests may lose some.** Core's event bus gives
  each subscriber a 64-event buffer and drops rather than blocks when it is
  full. That is Core's documented behaviour, not this module's.
- **Only the first choice is read**, and streaming responses are not supported —
  the request is a single non-streamed completion.
- **Token usage is not reported.** The provider's `usage` block is ignored; the
  result carries the completion, not what it cost.

## Tests

```bash
go test ./modules/ai/...                     # offline unit tests
go build -o bin/ai ./modules/ai
go run ./core/cmd/aicheck -ai bin/ai         # cross-process, offline
```

`aicheck` runs the module through `grpcmodule` and a real `module.Manager`
against a fake OpenAI-compatible endpoint it serves itself, so the whole
request → completion → result loop is proven without contacting any provider:
`HealthCheck` is unhealthy before `Start`; a missing base URL and a missing
`ai.api_key` are each clean `Start` failures Core survives; a request published
on Core's real bus comes back as a correlated result on the bus and in the
store; the key reached the provider as a bearer token (proving it came from Core
under exactly `ai.api_key`); a provider `500` becomes a failed result event with
the echoed key redacted; and `Stop` leaves nothing behind. Setting
`NEXUSCORE_AI_TEST_BASE_URL`, `NEXUSCORE_AI_TEST_MODEL` and
`NEXUSCORE_AI_TEST_API_KEY` additionally runs one real completion; without them
that part self-skips. Both are wired into `./autotest.sh` (step 8).
