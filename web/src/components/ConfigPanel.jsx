import { useEffect, useRef, useState } from 'react'
import { useApi } from '../api/useApi.js'
import { UnauthorizedError } from '../api/client.js'
import EmptyState from './EmptyState.jsx'

// The fields GET /api/v1/config reports, in display order, with friendly
// labels. These are descriptive only — the config view is strictly
// read-only; nothing here changes Core behavior.
const FIELDS = [
  ['listen_addr', 'Listen address'],
  ['database', 'Database'],
  ['secrets_backend', 'Secrets backend'],
  ['cors_origins', 'CORS origins'],
]

// ConfigPanel is a read-only view of how the running Core is configured.
export default function ConfigPanel() {
  const api = useApi()
  const [config, setConfig] = useState(null)
  const [error, setError] = useState('')
  const apiRef = useRef(api)
  apiRef.current = api

  useEffect(() => {
    const controller = new AbortController()
    ;(async () => {
      try {
        const cfg = await apiRef.current.getConfig(controller.signal)
        if (controller.signal.aborted) return
        setConfig(cfg || {})
        setError('')
      } catch (err) {
        if (err && err.name === 'AbortError') return
        if (err instanceof UnauthorizedError) return
        setError(err?.body?.error || err?.message || 'failed to load config')
      }
    })()
    return () => controller.abort()
  }, [])

  return (
    <section className="panel">
      <div className="panel__header">
        <h2 className="panel__title">Configuration</h2>
        <span className="panel__tag">read-only</span>
      </div>

      {error && !config ? (
        <EmptyState error title="Couldn't load config" hint={error} />
      ) : !config ? (
        <div className="panel__notice">Loading…</div>
      ) : (
        <dl className="config-list">
          {FIELDS.map(([key, label]) => (
            <div key={key} className="config-row">
              <dt className="config-row__label">{label}</dt>
              <dd className="config-row__value">
                <code>{config[key] !== undefined && config[key] !== '' ? String(config[key]) : '—'}</code>
              </dd>
            </div>
          ))}
        </dl>
      )}
    </section>
  )
}
