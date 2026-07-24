import { useState } from 'react'
import { useApi } from '../api/useApi.js'
import { UnauthorizedError } from '../api/client.js'

// ModuleControls is the admin action for one module: a single Start or Stop
// button, whichever the current status calls for. A running module can be
// stopped; anything else (stopped, registered, failed) can be started. After
// a successful call it asks the parent to refresh so the rail reflects the
// Core's real new state, including any error it reports.
export default function ModuleControls({ module, onChanged }) {
  const api = useApi()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const isRunning = module.status === 'running'
  const action = isRunning ? 'stop' : 'start'

  async function handleClick() {
    setBusy(true)
    setError('')
    try {
      if (isRunning) await api.stopModule(module.name)
      else await api.startModule(module.name)
      onChanged?.()
    } catch (err) {
      // A 401 already triggered logout inside useApi; no inline error needed.
      if (!(err instanceof UnauthorizedError)) {
        setError(err?.body?.error || err?.message || `failed to ${action} module`)
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="module-controls">
      <button
        type="button"
        className={`btn ${isRunning ? 'btn--danger' : 'btn--primary'}`}
        onClick={handleClick}
        disabled={busy}
      >
        {busy ? `${isRunning ? 'Stopping' : 'Starting'}…` : isRunning ? 'Stop' : 'Start'}
      </button>
      {error ? (
        <span className="module-controls__error" role="alert">
          {error}
        </span>
      ) : null}
    </div>
  )
}
