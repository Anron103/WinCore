import { useCallback, useEffect, useRef, useState } from 'react'
import { useApi } from '../api/useApi.js'
import { UnauthorizedError } from '../api/client.js'
import EmptyState from './EmptyState.jsx'

// SecretsPanel manages credentials WRITE-ONLY. It lists which keys are set
// (names only — GET /api/v1/secrets never returns values) and lets an
// operator set or delete one. A stored value is never requested from the
// Core and never rendered anywhere: the value <input> is cleared the moment
// a save succeeds, and success is reported as a plain confirmation, never by
// echoing what was stored. This is the panel's core invariant (Plan C).
export default function SecretsPanel() {
  const api = useApi()
  const [keys, setKeys] = useState(null)
  const [loadError, setLoadError] = useState('')
  const [form, setForm] = useState({ key: '', value: '' })
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState(null) // { type: 'ok'|'err', text }
  const apiRef = useRef(api)
  apiRef.current = api

  const load = useCallback(async (signal) => {
    try {
      const names = await apiRef.current.listSecrets(signal)
      if (signal?.aborted) return
      setKeys(Array.isArray(names) ? names : [])
      setLoadError('')
    } catch (err) {
      if (err && err.name === 'AbortError') return
      if (err instanceof UnauthorizedError) return
      setLoadError(err?.body?.error || err?.message || 'failed to load secrets')
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    load(controller.signal)
    return () => controller.abort()
  }, [load])

  async function handleSave(e) {
    e.preventDefault()
    const key = form.key.trim()
    const value = form.value
    if (!key) return setMessage({ type: 'err', text: 'A key name is required.' })
    if (!value) return setMessage({ type: 'err', text: 'A value is required.' })

    setBusy(true)
    setMessage(null)
    try {
      await api.putSecret(key, value)
      // Never keep or show the value again. Clear it immediately on success.
      setForm({ key: '', value: '' })
      setMessage({ type: 'ok', text: `Saved “${key}”.` })
      await load()
    } catch (err) {
      if (!(err instanceof UnauthorizedError)) {
        setMessage({ type: 'err', text: err?.body?.error || err?.message || 'failed to save secret' })
      }
    } finally {
      setBusy(false)
    }
  }

  async function handleDelete(key) {
    setBusy(true)
    setMessage(null)
    try {
      await api.deleteSecret(key)
      setMessage({ type: 'ok', text: `Deleted “${key}”.` })
      await load()
    } catch (err) {
      if (!(err instanceof UnauthorizedError)) {
        setMessage({ type: 'err', text: err?.body?.error || err?.message || 'failed to delete secret' })
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="panel">
      <div className="panel__header">
        <h2 className="panel__title">Secrets</h2>
        {keys ? <span className="panel__count">{keys.length}</span> : null}
      </div>

      <form className="secrets-form" onSubmit={handleSave}>
        <input
          className="input"
          type="text"
          placeholder="key, e.g. discord.bot_token"
          value={form.key}
          onChange={(e) => setForm((f) => ({ ...f, key: e.target.value }))}
          autoComplete="off"
          spellCheck={false}
          disabled={busy}
        />
        <input
          className="input"
          type="password"
          placeholder="value (write-only)"
          value={form.value}
          onChange={(e) => setForm((f) => ({ ...f, value: e.target.value }))}
          autoComplete="new-password"
          disabled={busy}
        />
        <button type="submit" className="btn btn--primary" disabled={busy}>
          {busy ? 'Saving…' : 'Save'}
        </button>
      </form>

      {message ? (
        <div className={`panel__notice ${message.type === 'ok' ? 'notice--ok' : 'notice--err'}`} role="status">
          {message.text}
        </div>
      ) : null}

      <p className="secrets-note">Values are write-only — the Core never returns a stored value, and this panel never displays one.</p>

      {loadError && !keys ? (
        <EmptyState error title="Couldn't load secrets" hint={loadError} />
      ) : keys && keys.length === 0 ? (
        <EmptyState title="No credentials set" hint="Keys you save appear here by name only." />
      ) : (
        <ul className="secrets-list">
          {(keys || []).map((key) => (
            <li key={key} className="secrets-row">
              <code className="secrets-row__key">{key}</code>
              <button
                type="button"
                className="btn btn--danger btn--sm"
                onClick={() => handleDelete(key)}
                disabled={busy}
              >
                Delete
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
