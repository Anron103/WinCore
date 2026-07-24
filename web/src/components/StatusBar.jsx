import { useEffect, useRef, useState } from 'react'
import { useApi } from '../api/useApi.js'

// Render seconds of uptime as a compact "1h 3m" / "45s" string.
function formatUptime(sec) {
  if (typeof sec !== 'number' || sec < 0) return ''
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const s = Math.floor(sec % 60)
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m ${s}s`
  return `${s}s`
}

// StatusBar is the top bar: brand, live Core connection state (polled from
// the unauthenticated /healthz), and the Lock action that drops the token.
export default function StatusBar({ onLock }) {
  const api = useApi()
  const [health, setHealth] = useState(null)
  const [reachable, setReachable] = useState(null) // null = still checking
  const apiRef = useRef(api)
  apiRef.current = api

  useEffect(() => {
    const controller = new AbortController()
    let timer

    async function poll() {
      try {
        const h = await apiRef.current.getHealth(controller.signal)
        setHealth(h)
        setReachable(true)
      } catch (err) {
        if (err && err.name === 'AbortError') return
        setReachable(false)
      }
    }

    poll()
    timer = setInterval(poll, 10000)
    return () => {
      controller.abort()
      clearInterval(timer)
    }
  }, [])

  let stateClass = 'status-dot--checking'
  let label = 'Checking Core…'
  if (reachable === true) {
    stateClass = 'status-dot--ok'
    const up = formatUptime(health?.uptime_sec)
    label = up ? `Core online · up ${up}` : 'Core online'
  } else if (reachable === false) {
    stateClass = 'status-dot--down'
    label = 'Core unreachable'
  }

  return (
    <header className="statusbar">
      <div className="statusbar__brand">
        <span className="statusbar__logo" aria-hidden="true">◆</span>
        <span className="statusbar__title">NexusCore Control Center</span>
      </div>
      <div className="statusbar__right">
        <span className="status-pill" title={label}>
          <span className={`status-dot ${stateClass}`} aria-hidden="true" />
          {label}
        </span>
        <button type="button" className="btn btn--ghost" onClick={onLock}>
          Lock
        </button>
      </div>
    </header>
  )
}
