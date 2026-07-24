import { useCallback, useEffect, useRef, useState } from 'react'
import { useApi } from '../api/useApi.js'
import { UnauthorizedError } from '../api/client.js'
import ModuleControls from './ModuleControls.jsx'
import EmptyState from './EmptyState.jsx'

// Map a module status to the dot/pill colour class. The Core reports four
// states (see core/internal/module/module.go): registered, running, stopped,
// failed — all handled here, not just the "running" shown in the contract
// example.
function statusClass(status) {
  switch (status) {
    case 'running':
      return 'status-dot--ok'
    case 'failed':
      return 'status-dot--down'
    case 'stopped':
      return 'status-dot--muted'
    default:
      return 'status-dot--info' // registered, and any future state
  }
}

// ModuleRail is the live module-health view: one row per registered module
// with its status and, inline, the Start/Stop control. It polls so a module
// that starts, stops, or fails on the Core shows up without a manual refresh.
export default function ModuleRail() {
  const api = useApi()
  const [modules, setModules] = useState(null)
  const [error, setError] = useState('')
  const apiRef = useRef(api)
  apiRef.current = api

  const load = useCallback(async (signal) => {
    try {
      const list = await apiRef.current.listModules(signal)
      if (signal?.aborted) return
      setModules(Array.isArray(list) ? list : [])
      setError('')
    } catch (err) {
      if (err && err.name === 'AbortError') return
      if (err instanceof UnauthorizedError) return // useApi logged out
      setError(err?.body?.error || err?.message || 'failed to load modules')
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    load(controller.signal)
    const timer = setInterval(() => load(controller.signal), 5000)
    return () => {
      controller.abort()
      clearInterval(timer)
    }
  }, [load])

  return (
    <section className="panel">
      <div className="panel__header">
        <h2 className="panel__title">Modules</h2>
        {modules ? <span className="panel__count">{modules.length}</span> : null}
      </div>

      {error && !modules ? (
        <EmptyState error title="Couldn't load modules" hint={error} />
      ) : modules && modules.length === 0 ? (
        <EmptyState title="No modules registered" hint="Modules registered on the Core appear here." />
      ) : (
        <ul className="module-list">
          {(modules || []).map((m) => (
            <li key={m.name} className="module-row">
              <div className="module-row__main">
                <span className={`status-dot ${statusClass(m.status)}`} aria-hidden="true" />
                <span className="module-row__name">{m.name}</span>
                <span className="module-row__status">{m.status}</span>
              </div>
              {m.error ? (
                <div className="module-row__error" title={m.error}>
                  {m.error}
                </div>
              ) : null}
              <ModuleControls module={m} onChanged={() => load()} />
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
