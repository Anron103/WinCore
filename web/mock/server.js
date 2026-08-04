// mock/server.js — a tiny, zero-dependency stand-in for the NexusCore Core,
// speaking the exact Plan C contract so the dashboard can be developed and
// verified without a Go toolchain (this repo's environment has none).
//
// It is deliberately faithful to the real Core's observable behavior:
//   * bearer auth on every route except GET /healthz and OPTIONS
//   * 401 body is exactly {"error":"unauthorized"}
//   * event payloads are base64 (the Core's Payload is Go []byte)
//   * the SSE stream frames each event as: id: <id>\ndata: <json>\n\n
//   * CORS mirrors the real server (GET/POST/OPTIONS) — which is why the
//     dashboard talks to it through the Vite proxy, same-origin, in dev.
//
// Run:  npm run mock     (listens on :8080; set PORT / NEXUSCORE_ADMIN_TOKEN)

import http from 'node:http'
import { randomUUID } from 'node:crypto'

const PORT = Number(process.env.PORT || 8080)
const TOKEN = process.env.NEXUSCORE_ADMIN_TOKEN || 'dev-token'
const WEBHOOK_SIGNATURE_HEADER = 'x-nexuscore-signature'

const startedAt = Date.now()

// ---- In-memory state -------------------------------------------------------

const modules = new Map([
  ['echo', { name: 'echo', status: 'running', error: '' }],
  ['discord', { name: 'discord', status: 'stopped', error: '' }],
  ['obsidian', { name: 'obsidian', status: 'failed', error: 'secrets backend unavailable' }],
])

const secrets = new Map([['discord.bot_token', 'seed-value-never-returned']])

const config = {
  listen_addr: `:${PORT}`,
  cors_origins: '*',
  database: 'memory',
  secrets_backend: 'keyring',
}

/** @type {Array<{id:string,topic:string,source:string,payload?:string,created_at:string}>} */
const events = []
const sseClients = new Set()

function b64(obj) {
  return Buffer.from(JSON.stringify(obj)).toString('base64')
}

function makeEvent(topic, source, payloadObj) {
  return {
    id: randomUUID(),
    topic,
    source,
    payload: b64(payloadObj),
    created_at: new Date().toISOString(),
  }
}

// publish appends to history (newest-first) and pushes to every live SSE
// client, mirroring how the Core saves then publishes.
function publish(evt) {
  events.unshift(evt)
  if (events.length > 1000) events.length = 1000
  const frame = `id: ${evt.id}\ndata: ${JSON.stringify(evt)}\n\n`
  for (const res of sseClients) res.write(frame)
}

// EMPTY=1 starts with no modules, no events and no heartbeat.
//
// MANUAL_TESTS.md §5 asks whether the panels explain themselves when there is
// nothing to show — the state a fresh Core is actually in, and the one a
// developer never sees, because this mock seeds three modules and starts
// ticking before the browser connects. Without a way to ask for it, that check
// could only be performed by editing this file, which means it was not being
// performed.
const EMPTY = process.env.NEXUSCORE_MOCK_EMPTY === '1'

// NEXUSCORE_MOCK_FAIL makes chosen routes answer 500, for the same reason
// EMPTY exists: §5 asks what the dashboard does when an action fails, and
// every route here succeeds. Without a switch, that check could only be
// performed by editing this file — which means it was not being performed.
//
// Comma-separated, any of: start, config, secrets, events.
const FAILABLE = ['start', 'config', 'secrets', 'events']
const FAIL = new Set(
  (process.env.NEXUSCORE_MOCK_FAIL || '')
    .split(',')
    .map((s) => s.trim().toLowerCase())
    .filter(Boolean),
)

// A typo must not read as "fail nothing". NEXUSCORE_MOCK_FAIL=strat would
// otherwise run the whole checklist against a mock that never fails, and
// report a pass for a check that was never performed.
for (const name of FAIL) {
  if (!FAILABLE.includes(name)) {
    // eslint-disable-next-line no-console
    console.error(
      `mock: NEXUSCORE_MOCK_FAIL contains ${JSON.stringify(name)}; ` +
        `expected any of ${FAILABLE.join(', ')}`,
    )
    process.exit(2)
  }
}

const fails = (name) => FAIL.has(name)

if (EMPTY) {
  modules.clear()
  secrets.clear()
} else {
  // Seed a little history so the stream isn't empty on first load.
  publish(makeEvent('module.echo.started', 'echo', { message: 'echo module ready' }))
  publish(makeEvent('webhook.github', 'github', { action: 'push', ref: 'refs/heads/main' }))

  // A heartbeat so the live stream visibly updates during development.
  //
  // It only ticks while echo is running. That is not decoration: this interval
  // used to fire unconditionally, so stopping echo in the module rail left
  // `module.echo.tick` arriving every five seconds, and MANUAL_TESTS.md §5's
  // start/stop check looked like it had failed when the dashboard was correct
  // and the mock was the inconsistent one. A fixture that contradicts itself
  // costs more than the fidelity it saves.
  let tick = 0
  setInterval(() => {
    if (modules.get('echo')?.status !== 'running') return
    tick += 1
    publish(makeEvent('module.echo.tick', 'echo', { tick, at: new Date().toISOString() }))
  }, 5000).unref?.()
}

// ---- HTTP helpers ----------------------------------------------------------

function setCORS(req, res) {
  const origin = req.headers.origin
  if (origin) {
    res.setHeader('Access-Control-Allow-Origin', origin)
    res.setHeader('Vary', 'Origin')
  }
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, OPTIONS')
  res.setHeader('Access-Control-Allow-Headers', `Content-Type, ${WEBHOOK_SIGNATURE_HEADER}`)
}

function sendJSON(res, status, body) {
  const text = JSON.stringify(body)
  res.writeHead(status, { 'Content-Type': 'application/json' })
  res.end(text + '\n')
}

function unauthorized(res) {
  res.writeHead(401, { 'Content-Type': 'application/json' })
  res.end(JSON.stringify({ error: 'unauthorized' }) + '\n')
}

function isAuthed(req) {
  return req.headers.authorization === `Bearer ${TOKEN}`
}

function readBody(req) {
  return new Promise((resolve) => {
    let data = ''
    req.on('data', (c) => (data += c))
    req.on('end', () => resolve(data))
  })
}

// ---- Router ----------------------------------------------------------------

const server = http.createServer(async (req, res) => {
  setCORS(req, res)
  const { pathname, searchParams } = new URL(req.url, `http://localhost:${PORT}`)
  const method = req.method

  if (method === 'OPTIONS') {
    res.writeHead(204)
    return res.end()
  }

  // GET /healthz — unauthenticated liveness probe.
  if (method === 'GET' && pathname === '/healthz') {
    return sendJSON(res, 200, { status: 'ok', uptime_sec: Math.floor((Date.now() - startedAt) / 1000) })
  }

  // Every other route requires the bearer token.
  if (!isAuthed(req)) return unauthorized(res)

  // GET /api/v1/modules
  if (method === 'GET' && pathname === '/api/v1/modules') {
    return sendJSON(res, 200, [...modules.values()])
  }

  // GET /api/v1/events?limit=N
  if (method === 'GET' && pathname === '/api/v1/events') {
    if (fails('events')) return sendJSON(res, 500, { error: 'event store unavailable' })
    const raw = Number(searchParams.get('limit'))
    const limit = Number.isFinite(raw) && raw > 0 ? raw : 100
    return sendJSON(res, 200, events.slice(0, limit))
  }

  // GET /api/v1/events/stream (SSE)
  if (method === 'GET' && pathname === '/api/v1/events/stream') {
    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      Connection: 'keep-alive',
    })
    res.write(':' + ' ok\n\n') // comment line: opens the stream
    sseClients.add(res)
    req.on('close', () => sseClients.delete(res))
    return
  }

  // POST /api/v1/modules/{name}/start | /stop
  let m = pathname.match(/^\/api\/v1\/modules\/([^/]+)\/(start|stop)$/)
  if (m && method === 'POST') {
    const name = decodeURIComponent(m[1])
    if (fails('start')) return sendJSON(res, 500, { error: 'module manager unavailable' })
    const mod = modules.get(name)
    if (!mod) return sendJSON(res, 500, { error: `module "${name}" is not registered` })
    const status = m[2] === 'start' ? 'running' : 'stopped'
    mod.status = status
    mod.error = ''
    // "core.module.started", source "core" — matching what the Core's
    // handleStartModule/handleStopModule publish, byte for byte.
    //
    // This used to publish `module.${name}.started` from the server side, which
    // no Core has ever done: `module.<id>.*` is the *module's* namespace (see
    // module.ValidName and modules/ping, which publishes its own start event
    // there). So the mock invented traffic the real system does not produce,
    // and MANUAL_TESTS.md §5 told operators to start and stop a module to make
    // events — which worked here and did nothing against a Core.
    // docs/KNOWN_BUGS.md KB-43.
    publish(makeEvent(`core.module.${m[2] === 'start' ? 'started' : 'stopped'}`, 'core', {
      module: name,
      status,
    }))
    return sendJSON(res, 200, { name, status })
  }

  // GET /api/v1/secrets — names only.
  if (method === 'GET' && pathname === '/api/v1/secrets') {
    if (fails('secrets')) return sendJSON(res, 500, { error: 'secrets backend unavailable' })
    return sendJSON(res, 200, [...secrets.keys()])
  }

  // PUT/DELETE /api/v1/secrets/{key}
  m = pathname.match(/^\/api\/v1\/secrets\/([^/]+)$/)
  if (m) {
    const key = decodeURIComponent(m[1])
    if (method === 'PUT') {
      let body
      try {
        body = JSON.parse((await readBody(req)) || '{}')
      } catch {
        return sendJSON(res, 400, { error: 'invalid JSON body: expected {"value":"..."}' })
      }
      if (!body || typeof body.value !== 'string' || body.value === '') {
        return sendJSON(res, 400, { error: 'value is required and must be non-empty' })
      }
      secrets.set(key, body.value) // stored, but never returned by any route
      res.writeHead(204)
      return res.end()
    }
    if (method === 'DELETE') {
      secrets.delete(key)
      res.writeHead(204)
      return res.end()
    }
  }

  // GET /api/v1/config
  if (method === 'GET' && pathname === '/api/v1/config') {
    if (fails('config')) return sendJSON(res, 500, { error: 'configuration unavailable' })
    return sendJSON(res, 200, config)
  }

  // POST /api/v1/webhooks/{source} — not used by the UI, but supported so a
  // manual curl can inject an event into the live stream during testing.
  m = pathname.match(/^\/api\/v1\/webhooks\/([^/]+)$/)
  if (m && method === 'POST') {
    const source = decodeURIComponent(m[1])
    const raw = (await readBody(req)) || '{}'
    let parsed
    try {
      parsed = JSON.parse(raw)
    } catch {
      parsed = { raw }
    }
    const evt = makeEvent(`webhook.${source}`, source, parsed)
    publish(evt)
    return sendJSON(res, 202, { id: evt.id, topic: evt.topic })
  }

  sendJSON(res, 404, { error: 'not found' })
})

server.listen(PORT, () => {
  // eslint-disable-next-line no-console
  console.log(`mock NexusCore Core listening on http://localhost:${PORT} (token: ${TOKEN})`)
  if (EMPTY) console.log('NEXUSCORE_MOCK_EMPTY=1 — no modules, no secrets, no events, no heartbeat')
  if (FAIL.size) console.log(`NEXUSCORE_MOCK_FAIL=${[...FAIL].join(',')} — those routes answer 500`)
})
