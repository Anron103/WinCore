# Testing NexusCore

Everything you need to build, configure, and exercise the admin routes
(module start/stop, secrets, config), auth, and the gRPC module contract.

## 0. One command: `./autotest.sh`

For a full pass at any time (e.g. from a second terminal), run from the repo
root:

```bash
./autotest.sh
```

It runs, and reports PASS/FAIL for, every automated check: `gofmt`, `go vet`,
`go build` (host + `linux` + `windows` cross-compile), `go test ./...` (unit +
integration), the gRPC end-to-end loop (`pingcheck` — spawns the out-of-process
`ping` module and confirms its event reaches the real bus and store), the
Discord module end-to-end check (`discordcheck` — below), the HTTP smoke test
below, and the web dashboard's own tests + build. Exit code is 0 only if
everything passed. Needs Go 1.22+; `curl` + `openssl` are only needed for the
HTTP smoke step and `npm` for the dashboard step (both auto-skipped if absent).
Set `NEXUSCORE_DATABASE_URL` to also run the pgstore integration test
(otherwise it self-skips).

What the Go tests cover: `memstore` events + `module_records`; `grpcmodule`
scope enforcement (topic namespace, `module_id`, secret prefix) and the full
Proxy→module→CoreService loop in-process; the config-driven module list and how
`main.go` turns each entry into an in-process module or a `grpcmodule.Proxy`;
the Discord module's event payload shapes, 429 backoff, Gateway-backed health,
and token scrubbing; and `pgstore` events + records against a real database
when one is configured.

### The Discord module check (`discordcheck`)

Step 6 builds `modules/discord` and drives it through `grpcmodule` and a real
`module.Manager`. It is **offline by default** — Discord is never contacted —
and asserts the module's side of the contract: the bot token is read from Core
over `CoreService.GetSecret` under exactly `discord.bot_token`, a missing token
is a clean `Start` failure that Core survives with the module marked `failed`,
no token appears in the error Core receives, and `Stop` leaves no module
process behind.

To also exercise the real Gateway, set a bot token before running:

```bash
export NEXUSCORE_DISCORD_BOT_TOKEN='<bot token>'
# optional: also send one real message and confirm the module stays connected
export NEXUSCORE_DISCORD_TEST_CHANNEL_ID='<channel id>'
./autotest.sh
```

Without those variables the live part self-skips, exactly like the pgstore test
does without `NEXUSCORE_DATABASE_URL`. See `modules/discord/README.md` for the
event payload shapes and how to run the module under Core.

## Plan A admin surface (manual)

## 1. Prerequisites

- **Go 1.22+**. The repo is a Go *workspace* (`go.work` uses both `./core`
  and `./core/internal/store/pgstore`), so build from the repo root.
- **curl** (any recent version) for the manual tests below.
- Nothing else for the default in-memory setup.

## 2. Build

From the repo root:

```bash
# Linux / macOS
go build -o nexuscore ./core/cmd/nexuscore

# Windows (PowerShell)
go build -o nexuscore.exe ./core/cmd/nexuscore
```

Cross-compile checks (optional):

```bash
GOOS=linux   GOARCH=amd64 go build ./core/...
GOOS=windows GOARCH=amd64 go build ./core/...
```

## 3. Configuration (environment variables)

| Variable                  | Required | Default   | Purpose |
|---------------------------|----------|-----------|---------|
| `NEXUSCORE_WEBHOOK_SECRET`| **yes**  | —         | HMAC secret for `/api/v1/webhooks/*`. Core refuses to start without it. |
| `NEXUSCORE_ADMIN_TOKEN`   | **yes**  | —         | Bearer token for every admin route. Core refuses to start without it. |
| `NEXUSCORE_LISTEN_ADDR`   | no       | `:8080`   | HTTP listen address. |
| `NEXUSCORE_CORS_ORIGINS`  | no       | `*`       | Comma-separated allowlist, or `*`. |
| `NEXUSCORE_DATABASE_URL`  | no       | (unset)   | If set → PostgreSQL (`database: postgres`); else in-memory (`database: memory`). |
| `NEXUSCORE_SECRETS_KEY`   | see §4   | —         | Base64 of 32 bytes; enables the file secrets backend on machines with no OS keyring. |

### Generating the token and the secrets key

```bash
# Admin bearer token (any strong secret string works)
openssl rand -hex 32

# Secrets encryption key — must decode to exactly 32 bytes
openssl rand -base64 32
```

Windows PowerShell, no openssl:

```powershell
# 32 random bytes as base64 (used for both, though the token can be any string)
$b = New-Object byte[] 32
[Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
[Convert]::ToBase64String($b)
```

## 4. Which secrets backend you get

`GET /api/v1/config` reports it as `secrets_backend`. Selection is automatic:

- **`keyring`** — a desktop machine with an OS credential store (Windows
  Credential Manager, macOS Keychain, or Linux with GNOME Keyring / Secret
  Service running). Nothing to configure; this is the default. Key *names*
  are tracked in a small side-index file next to the config dir so
  `GET /api/v1/secrets` can list them (the OS keyring has no enumeration
  API); the values live only in the keyring.
- **`file`** — a headless Linux server with no keyring. Set
  `NEXUSCORE_SECRETS_KEY` and the Core stores secrets in an AES-256-GCM
  encrypted file (`<config-dir>/nexuscore/secrets.enc`). This is the
  easiest way to test the secrets routes on a machine without a keyring.
- **`unavailable`** — no keyring *and* no key. The Core still runs and the
  module/config routes work, but the `/api/v1/secrets` routes return 500.

## 5. Run

Linux / macOS:

```bash
export NEXUSCORE_WEBHOOK_SECRET=dev-secret
export NEXUSCORE_ADMIN_TOKEN=$(openssl rand -hex 32)
export NEXUSCORE_LISTEN_ADDR=:8080
# On a headless box (no keyring), also:
export NEXUSCORE_SECRETS_KEY=$(openssl rand -base64 32)
./nexuscore
```

Windows PowerShell:

```powershell
$env:NEXUSCORE_WEBHOOK_SECRET = "dev-secret"
$env:NEXUSCORE_ADMIN_TOKEN    = "paste-a-strong-token-here"
$env:NEXUSCORE_LISTEN_ADDR    = ":8080"
.\nexuscore.exe
```

On Windows the OS keyring is present, so you'll get `secrets_backend: keyring`
and don't need `NEXUSCORE_SECRETS_KEY`.

Note your token so you can send it below. Keep the process running in one
terminal and run the tests from another.

## 6. Exercise every route

Set a couple of shell variables first:

```bash
ADDR=localhost:8080
TOKEN=<the NEXUSCORE_ADMIN_TOKEN you used>
AUTH="Authorization: Bearer $TOKEN"
```

### Auth checks

```bash
# No token -> 401 {"error":"unauthorized"}
curl -i $ADDR/api/v1/config

# Wrong token -> 401
curl -i -H "Authorization: Bearer nope" $ADDR/api/v1/config

# /healthz is exempt -> 200 even with no token
curl -i $ADDR/healthz
```

### Config

```bash
curl -H "$AUTH" $ADDR/api/v1/config
# -> {"cors_origins":"*","database":"memory","listen_addr":":8080","secrets_backend":"file"}
```

### Secrets (names only ever come back — never a value)

```bash
# Empty list -> []
curl -H "$AUTH" $ADDR/api/v1/secrets

# Store two -> 204 each
curl -i -X PUT -H "$AUTH" -d '{"value":"my-discord-token"}'  $ADDR/api/v1/secrets/discord.bot_token
curl -i -X PUT -H "$AUTH" -d '{"value":"my-telegram-token"}' $ADDR/api/v1/secrets/telegram.bot_token

# List -> ["discord.bot_token","telegram.bot_token"]  (names only)
curl -H "$AUTH" $ADDR/api/v1/secrets

# Bad body -> 400 ; empty value -> 400
curl -i -X PUT -H "$AUTH" -d 'not-json'      $ADDR/api/v1/secrets/x
curl -i -X PUT -H "$AUTH" -d '{"value":""}'  $ADDR/api/v1/secrets/x

# Delete existing -> 204 ; delete missing -> 204 (idempotent)
curl -i -X DELETE -H "$AUTH" $ADDR/api/v1/secrets/telegram.bot_token
curl -i -X DELETE -H "$AUTH" $ADDR/api/v1/secrets/does-not-exist
```

### Modules

```bash
# echo is registered and running at startup
curl -X POST -H "$AUTH" $ADDR/api/v1/modules/echo/stop
# -> {"name":"echo","status":"stopped"}

curl -X POST -H "$AUTH" $ADDR/api/v1/modules/echo/start
# -> {"name":"echo","status":"running"}

# Unknown module -> 500 {"error":"module: \"nope\" is not registered"}
curl -i -X POST -H "$AUTH" $ADDR/api/v1/modules/nope/start

# Confirm state
curl -H "$AUTH" $ADDR/api/v1/modules
# -> [{"name":"echo","status":"running"}]
```

### (Optional) existing webhook route — unchanged by Plan A

```bash
SIG=$(printf '{}' | openssl dgst -sha256 -hmac "$NEXUSCORE_WEBHOOK_SECRET" | cut -d' ' -f2)
curl -X POST $ADDR/api/v1/webhooks/github -H "X-NexusCore-Signature: $SIG" -d '{}'
# -> 202 {"id":"...","topic":"webhook.github"}
```

## 7. Confirm values never leak (file backend)

With the `file` backend, look at the on-disk file — you'll see the key
*name* but only AES-GCM ciphertext for the value:

```bash
cat "${XDG_CONFIG_HOME:-$HOME/.config}/nexuscore/secrets.enc"
# {"values":{"discord.bot_token":"<base64 nonce+ciphertext, not plaintext>"}}
```

`GET /api/v1/secrets` reads names only and never touches these values.

## 8. Testing the PostgreSQL path (optional)

```bash
# Bring up Postgres and apply the schema, then point the Core at it.
psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0001_init.sql
export NEXUSCORE_DATABASE_URL=postgres://user:pass@localhost:5432/nexuscore?sslmode=disable
./nexuscore   # GET /api/v1/config now reports "database":"postgres"
```

`deploy/docker-compose.dev.yml` has a ready Postgres for local use.
