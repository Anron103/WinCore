# NexusCore Control Center (`web/`)

A browser dashboard for viewing live Core status and configuring it. It talks
to the Core **only** over the HTTP/SSE API — no Go, no database, no filesystem,
no assumption it runs in the same process as the Core. Built with Vite + React
(Plan C).

## Quick start

```bash
cd web
npm install

# A) Against a real Core on :8080
npm run dev            # http://localhost:5173  (Vite proxies /api + /healthz to :8080)

# B) Against the bundled mock Core (no Go toolchain needed) — two terminals:
npm run mock           # zero-dependency stand-in on :8080  (token: dev-token)
npm run dev            # then open http://localhost:5173 and enter the token
```

Enter the Core's **admin bearer token** on the entry screen. Against the mock,
the token is `dev-token` (override with `NEXUSCORE_ADMIN_TOKEN`).

```bash
npm run build          # -> ../core/internal/dashboard/dist, which the Core binary embeds
npm test               # unit tests (SSE frame parser + payload/format helpers)
```

The dev proxy target defaults to `http://localhost:8080`; override with
`NEXUSCORE_CORE_URL` (e.g. if the Core listens elsewhere).

## How it talks to the Core

Everything goes through `src/api/client.js` — one function per endpoint in the
contract, nothing else:

| Function | Endpoint |
|---|---|
| `getHealth()` | `GET /healthz` (unauthenticated) |
| `listModules()` | `GET /api/v1/modules` |
| `listEvents(limit)` | `GET /api/v1/events?limit=N` |
| `streamEvents({onEvent})` | `GET /api/v1/events/stream` (SSE) |
| `startModule(name)` / `stopModule(name)` | `POST /api/v1/modules/{name}/start`\|`/stop` |
| `listSecrets()` | `GET /api/v1/secrets` (names only) |
| `putSecret(key, value)` / `deleteSecret(key)` | `PUT`\|`DELETE /api/v1/secrets/{key}` |
| `getConfig()` | `GET /api/v1/config` |

`POST /api/v1/webhooks/{source}` is intentionally **not** here — the UI never
calls it.

The bearer token is sent as `Authorization: Bearer <token>` on every request.
Any `401 {"error":"unauthorized"}` throws `UnauthorizedError`, which drops the
whole app back to the token-entry screen.

## Three decisions worth knowing

**SSE is consumed with `fetch()`, not `EventSource`.** The Core guards the
event stream with the same bearer token as everything else, but the browser's
native `EventSource` can't send an `Authorization` header. So `streamEvents`
reads the stream with `fetch()` + a `ReadableStream` reader and parses the
`id:` / `data:` frames itself (`createSSEParser`, unit-tested).

**Event payloads are base64-decoded for display.** The Core's event `Payload`
is Go `[]byte`, which `encoding/json` marshals as base64 (see
`core/internal/eventbus/eventbus.go`). The event stream best-effort decodes it
to text when the bytes are printable, and otherwise labels it rather than
dumping base64. Purely a display nicety; the raw value is untouched.

**The token lives in memory only.** No `localStorage`/`sessionStorage` (a Plan
C constraint) — it's held in React state (`src/auth/AuthContext.jsx`), so a
page reload returns to the token screen. Whether it should persist across
reloads is a deliberately deferred decision, not this part's to make.

## Component map

```
src/
├── api/
│   ├── client.js        one function per endpoint + SSE parser + error types
│   └── useApi.js         binds the session token to every call; 401 -> logout
├── auth/AuthContext.jsx  in-memory token, validate-before-commit, logout
├── lib/format.js         base64 payload decode, timestamps (pure, tested)
├── components/
│   ├── StatusBar.jsx      Core reachability + uptime (polls /healthz), Lock
│   ├── ModuleRail.jsx     live module health (all 4 statuses), polls
│   ├── EventStream.jsx    history + live SSE, newest first, auto-reconnect
│   ├── EmptyState.jsx     shared "nothing here yet" placeholder
│   ├── ModuleControls.jsx start/stop one module
│   ├── SecretsPanel.jsx   set/delete a credential — WRITE-ONLY
│   ├── ConfigPanel.jsx    read-only view of GET /api/v1/config
│   └── TokenGate.jsx      token-entry screen
└── App.jsx               token gate -> dashboard
```

`SecretsPanel` never renders a stored value under any circumstance: it lists
key names only, the value input is cleared the moment a save succeeds, and
success is a plain confirmation — never an echo of what was stored.

**Secrets list caveat (keyring backend).** The list shows only credentials
written *through the API*. When the Core uses the OS keyring backend, its
key list is a side-index of API writes, so a credential placed in the keyring
out of band won't appear here. That's expected, not a bug.

## The mock Core (`mock/server.js`)

A tiny, zero-dependency Node stand-in that speaks the exact contract so this
dashboard can be developed and verified without a Go toolchain. It is
faithful to the real Core's observable behavior: bearer auth on every route
except `GET /healthz`, the exact `{"error":"unauthorized"}` 401 body, base64
event payloads, the `id: <id>\ndata: <json>\n\n` SSE frame format, and a
heartbeat event every few seconds so the live stream visibly updates. It seeds
three modules (`echo` running, `discord` stopped, `obsidian` failed) so every
status and control path is exercised.

## Verification status

This was actually run, not just written:

- `npm install` + `npm run build` — clean production build. The output goes
  straight into `core/internal/dashboard/dist`, which is committed and embedded,
  so a fresh checkout builds a working binary without npm.
- `npm test` — 14 unit tests pass (SSE frame parser incl. chunk splitting / CRLF / keep-alive; base64 payload decode with graceful fallback; timestamp formatting).
- **Live run in a real headless browser** (Chromium via Playwright) against the mock Core through the Vite proxy: the token screen authenticates, the dashboard renders with **no console errors**, all three modules show with correct statuses and controls, the event stream loads history and goes **live** over SSE, and the config and secrets panels populate. A screenshot was captured from this run.
- Every listed endpoint was also exercised directly against the mock (correct shapes, `401`/`204`/`400` status codes, base64 payloads).

Since then it has also been run against the real Core: the binary serves this
dashboard itself at `/` (`core/internal/dashboard`), the token gate connects,
both modules render with their status, Stop takes effect, and a file saved in a
watched folder appears in the event stream over live SSE — Windows 11,
2026-08-19. The mock stays for developing without a Go toolchain.

Not verified here: a real `npm install` against your registry on your OS
(`node_modules` is intentionally not shipped — install it yourself so you get
the right platform binaries).
