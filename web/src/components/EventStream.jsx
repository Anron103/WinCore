import { useEffect, useRef, useState } from 'react'
import { useApi } from '../api/useApi.js'
import { UnauthorizedError } from '../api/client.js'
import { formatEventPayload, formatTimestamp, shortId } from '../lib/format.js'
import EmptyState from './EmptyState.jsx'

const HISTORY_LIMIT = 100
const MAX_EVENTS = 300 // cap the in-memory list so a long session stays light
const RECONNECT_MS = 3000

// A cancelable delay used between reconnect attempts.
function delay(ms, signal) {
  return new Promise((resolve) => {
    const t = setTimeout(resolve, ms)
    signal?.addEventListener('abort', () => { clearTimeout(t); resolve() }, { once: true })
  })
}

// One event's payload, formatted. Decodes the base64 the Core sends when the
// bytes are printable text; otherwise labels it rather than dumping base64.
function Payload({ payload }) {
  const p = formatEventPayload(payload)
  if (p.empty) return <span className="event__payload event__payload--empty">no payload</span>
  if (!p.decoded) {
    return (
      <span className="event__payload event__payload--binary" title={p.text}>
        binary payload ({p.text.length} b64 chars)
      </span>
    )
  }
  const clipped = p.text.length > 300
  return (
    <code className="event__payload" title={clipped ? p.text : undefined}>
      {clipped ? `${p.text.slice(0, 300)}…` : p.text}
    </code>
  )
}

// EventStream shows event history (GET /api/v1/events), then the live SSE
// stream (GET /api/v1/events/stream) layered on top, newest first. It pairs
// the two exactly as the API intends: fetch history once, then subscribe for
// what happens next. It auto-reconnects if the stream drops.
export default function EventStream() {
  const api = useApi()
  const [events, setEvents] = useState(null)
  const [status, setStatus] = useState('connecting') // connecting|live|reconnecting|offline
  const [historyError, setHistoryError] = useState('')
  const apiRef = useRef(api)
  apiRef.current = api

  useEffect(() => {
    const controller = new AbortController()
    let stopped = false

    const addEvent = (evt) => {
      if (!evt || typeof evt !== 'object') return
      setEvents((prev) => {
        const list = prev || []
        if (evt.id && list.some((e) => e.id === evt.id)) return list
        return [evt, ...list].slice(0, MAX_EVENTS)
      })
    }

    async function loadHistory() {
      try {
        const list = await apiRef.current.listEvents(HISTORY_LIMIT, controller.signal)
        if (controller.signal.aborted) return
        setEvents(Array.isArray(list) ? list : [])
        setHistoryError('')
      } catch (err) {
        if (err && err.name === 'AbortError') return
        if (err instanceof UnauthorizedError) return
        setEvents((prev) => prev || [])
        setHistoryError(err?.body?.error || err?.message || 'failed to load history')
      }
    }

    async function run() {
      await loadHistory()
      while (!stopped && !controller.signal.aborted) {
        setStatus('connecting')
        await apiRef.current.streamEvents({
          signal: controller.signal,
          onOpen: () => setStatus('live'),
          onEvent: (evt) => addEvent(evt),
          onError: () => {}, // 401 handled in useApi; transient errors -> reconnect
        })
        if (stopped || controller.signal.aborted) break
        setStatus('reconnecting')
        await delay(RECONNECT_MS, controller.signal)
      }
      if (!controller.signal.aborted) setStatus('offline')
    }

    run()
    return () => {
      stopped = true
      controller.abort()
    }
  }, [])

  const liveLabel = { live: 'live', connecting: 'connecting…', reconnecting: 'reconnecting…', offline: 'offline' }[status]
  const liveClass = status === 'live' ? 'live-badge--on' : status === 'offline' ? 'live-badge--off' : 'live-badge--wait'

  return (
    <section className="panel panel--stream">
      <div className="panel__header">
        <h2 className="panel__title">Event stream</h2>
        <span className={`live-badge ${liveClass}`}>
          <span className="live-badge__dot" aria-hidden="true" />
          {liveLabel}
        </span>
      </div>

      {historyError ? <div className="panel__notice" role="alert">History: {historyError}</div> : null}

      {events && events.length === 0 ? (
        <EmptyState
          title="No events yet"
          hint="Events published on the Core — webhooks, module activity — stream in here."
        />
      ) : (
        <ul className="event-list">
          {(events || []).map((evt, i) => {
            const t = formatTimestamp(evt.created_at)
            return (
              <li key={evt.id || i} className="event">
                <div className="event__head">
                  <span className="event__topic">{evt.topic || '(no topic)'}</span>
                  {evt.source ? <span className="event__source">{evt.source}</span> : null}
                  <time className="event__time" title={t.title}>{t.label}</time>
                </div>
                <Payload payload={evt.payload} />
                {evt.id ? <span className="event__id" title={evt.id}>{shortId(evt.id)}</span> : null}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
