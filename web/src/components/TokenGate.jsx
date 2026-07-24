import { useState } from 'react'
import { useAuth } from '../auth/AuthContext.jsx'
import { UnauthorizedError } from '../api/client.js'

// TokenGate is the entry screen. The operator pastes the admin bearer token
// once; it's validated against the Core and then held in memory for the
// session (see AuthContext). Nothing is written to browser storage, so a
// reload brings the operator back here.
export default function TokenGate() {
  const { authenticate } = useAuth()
  const [token, setToken] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function handleSubmit(e) {
    e.preventDefault()
    const candidate = token.trim()
    if (!candidate) return setError('Enter the admin bearer token.')

    setBusy(true)
    setError('')
    try {
      await authenticate(candidate)
      // On success AuthContext stores the token and the app swaps to the
      // dashboard; this component unmounts.
    } catch (err) {
      if (err instanceof UnauthorizedError) {
        setError('The Core rejected that token.')
      } else {
        setError(`Couldn't reach the Core: ${err?.message || 'network error'}`)
      }
      setBusy(false)
    }
  }

  return (
    <div className="gate">
      <form className="gate__card" onSubmit={handleSubmit}>
        <div className="gate__brand">
          <span className="gate__logo" aria-hidden="true">◆</span>
          <span className="gate__brandtext">NexusCore Control Center</span>
        </div>
        <p className="gate__hint">Enter the admin bearer token to connect to the Core.</p>

        <input
          className="input gate__input"
          type="password"
          placeholder="Admin bearer token"
          value={token}
          onChange={(e) => setToken(e.target.value)}
          autoComplete="off"
          autoFocus
          disabled={busy}
        />

        {error ? (
          <div className="gate__error" role="alert">{error}</div>
        ) : null}

        <button type="submit" className="btn btn--primary gate__submit" disabled={busy}>
          {busy ? 'Connecting…' : 'Connect'}
        </button>

        <p className="gate__note">
          Held in memory for this session only — never stored in the browser.
        </p>
      </form>
    </div>
  )
}
