// client.js — the single place this dashboard talks to the NexusCore Core.
//
// One function per endpoint in the Plan C contract. Every function that
// hits an authenticated route takes the bearer `token` as its first
// argument and sends it as `Authorization: Bearer <token>`; the token
// itself lives in React state (see ../auth/AuthContext.jsx), never in
// browser storage. A 401 from any route throws UnauthorizedError, which the
// app treats as "this token is no good" and uses to route back to the
// token-entry screen.
//
// The only listed endpoint with no function here is
// POST /api/v1/webhooks/{source} — the contract says the UI never calls it.

// ApiError carries the HTTP status and the parsed error body ({"error": ...})
// so callers can show the Core's own message.
export class ApiError extends Error {
  constructor(status, body, message) {
    super(message || (body && body.error) || `HTTP ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.body = body
  }
}

// UnauthorizedError is the 401 case, split out so the app can catch it
// specifically and drop back to the token screen. The contract fixes the
// body as {"error":"unauthorized"}.
export class UnauthorizedError extends ApiError {
  constructor(body) {
    super(401, body, 'unauthorized')
    this.name = 'UnauthorizedError'
  }
}

function authHeaders(token) {
  return token ? { Authorization: `Bearer ${token}` } : {}
}

async function parseBody(res) {
  // Every JSON body from the Core is application/json; 204s have no body.
  const text = await res.text()
  if (!text) return null
  try {
    return JSON.parse(text)
  } catch {
    return text
  }
}

// request is the shared fetch wrapper. It centralizes the 401 -> throw
// UnauthorizedError rule so no caller has to special-case it.
async function request(path, { token, method = 'GET', body, signal } = {}) {
  const headers = { ...authHeaders(token) }
  let payload
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    payload = JSON.stringify(body)
  }

  const res = await fetch(path, { method, headers, body: payload, signal })

  if (res.status === 401) {
    throw new UnauthorizedError(await parseBody(res))
  }
  if (res.status === 204) return null
  const parsed = await parseBody(res)
  if (!res.ok) {
    throw new ApiError(res.status, parsed)
  }
  return parsed
}

// --- Read endpoints -------------------------------------------------------

// GET /healthz -> { status: "ok", uptime_sec: N }. The only unauthenticated
// route; no token needed.
export function getHealth(signal) {
  return request('/healthz', { signal })
}

// GET /api/v1/modules -> [{ name, status, error }]
export function listModules(token, signal) {
  return request('/api/v1/modules', { token, signal })
}

// GET /api/v1/events?limit=N -> [{ id, topic, source, payload, created_at }]
export function listEvents(token, limit = 100, signal) {
  return request(`/api/v1/events?limit=${encodeURIComponent(limit)}`, { token, signal })
}

// GET /api/v1/secrets -> ["discord.bot_token", ...] (names only)
export function listSecrets(token, signal) {
  return request('/api/v1/secrets', { token, signal })
}

// GET /api/v1/config -> { listen_addr, cors_origins, database, secrets_backend }
export function getConfig(token, signal) {
  return request('/api/v1/config', { token, signal })
}

// --- Write / admin endpoints ---------------------------------------------

// POST /api/v1/modules/{name}/start -> { name, status: "running" }
export function startModule(token, name) {
  return request(`/api/v1/modules/${encodeURIComponent(name)}/start`, { token, method: 'POST' })
}

// POST /api/v1/modules/{name}/stop -> { name, status: "stopped" }
export function stopModule(token, name) {
  return request(`/api/v1/modules/${encodeURIComponent(name)}/stop`, { token, method: 'POST' })
}

// PUT /api/v1/secrets/{key} body {"value":"..."} -> 204. Write-only: the
// value is sent, never read back anywhere in this client.
export function putSecret(token, key, value) {
  return request(`/api/v1/secrets/${encodeURIComponent(key)}`, {
    token,
    method: 'PUT',
    body: { value },
  })
}

// DELETE /api/v1/secrets/{key} -> 204
export function deleteSecret(token, key) {
  return request(`/api/v1/secrets/${encodeURIComponent(key)}`, { token, method: 'DELETE' })
}

// --- Live event stream (SSE) ---------------------------------------------

// The Core protects GET /api/v1/events/stream with the same bearer token as
// every other route, but the browser's native EventSource cannot send an
// Authorization header. So we consume the stream with fetch() + a
// ReadableStream reader, which lets us set the header, and parse the SSE
// frames ourselves. Each frame from the Core is exactly:
//     id: <id>\n
//     data: <json event>\n
//     \n
//
// createSSEParser is exported and pure so it can be unit-tested without a
// network: push() raw text in, get back a list of decoded frames.
export function createSSEParser() {
  let buffer = ''
  return {
    push(text) {
      buffer += text
      const frames = []
      let sep
      // Frames are separated by a blank line. Tolerate CRLF as well as LF.
      while ((sep = indexOfFrameBreak(buffer)) !== -1) {
        const raw = buffer.slice(0, sep.index)
        buffer = buffer.slice(sep.index + sep.length)
        const frame = parseFrame(raw)
        if (frame) frames.push(frame)
      }
      return frames
    },
  }
}

function indexOfFrameBreak(s) {
  const lf = s.indexOf('\n\n')
  const crlf = s.indexOf('\r\n\r\n')
  if (lf === -1 && crlf === -1) return -1
  if (crlf === -1 || (lf !== -1 && lf < crlf)) return { index: lf, length: 2 }
  return { index: crlf, length: 4 }
}

function parseFrame(raw) {
  let id
  const dataLines = []
  for (const line of raw.split(/\r?\n/)) {
    if (line === '' || line.startsWith(':')) continue // comment / keep-alive
    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    let value = colon === -1 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1) // SSE strips one lead space
    if (field === 'data') dataLines.push(value)
    else if (field === 'id') id = value
  }
  if (dataLines.length === 0) return null
  const data = dataLines.join('\n')
  try {
    return { id, event: JSON.parse(data) }
  } catch {
    return { id, event: data } // hand back raw if it isn't JSON
  }
}

// streamEvents opens the live stream and calls onEvent(event) for each event
// object. Pass an AbortSignal to stop it (the caller does this on unmount).
// onError receives an UnauthorizedError on 401 (so the app can log out) or an
// ApiError on any other non-OK status. Resolves when the stream ends.
export async function streamEvents(token, { onEvent, onError, onOpen, signal } = {}) {
  let res
  try {
    res = await fetch('/api/v1/events/stream', {
      headers: { Accept: 'text/event-stream', ...authHeaders(token) },
      signal,
    })
  } catch (err) {
    if (err && err.name === 'AbortError') return
    if (onError) onError(err)
    return
  }

  if (res.status === 401) {
    if (onError) onError(new UnauthorizedError(await parseBody(res)))
    return
  }
  if (!res.ok || !res.body) {
    if (onError) onError(new ApiError(res.status, await parseBody(res)))
    return
  }
  if (onOpen) onOpen()

  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  const parser = createSSEParser()
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) break
      for (const frame of parser.push(decoder.decode(value, { stream: true }))) {
        if (onEvent) onEvent(frame.event, frame.id)
      }
    }
  } catch (err) {
    if (err && err.name === 'AbortError') return
    if (onError) onError(err)
  } finally {
    reader.releaseLock()
  }
}
