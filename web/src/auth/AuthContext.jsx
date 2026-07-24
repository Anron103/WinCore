import { createContext, useCallback, useContext, useMemo, useState } from 'react'
import { getConfig } from '../api/client.js'

// AuthContext holds the bearer token for the session — in memory only.
//
// Plan C constraint: no browser storage. The token lives in React state and
// nowhere else, so a page reload drops it and returns to the token screen.
// Where (or whether) it should persist across reloads is a deliberately
// deferred decision, not this part's to make.
const AuthContext = createContext(null)

export function AuthProvider({ children }) {
  const [token, setToken] = useState(null)

  // authenticate validates a candidate token before committing to it, so we
  // never flash the dashboard for a token the Core will reject. GET
  // /api/v1/config is a cheap authenticated read; a bad token throws
  // UnauthorizedError, which the token screen surfaces to the user. A
  // network failure propagates too, distinctly, so the screen can say
  // "can't reach the Core" rather than "token rejected".
  const authenticate = useCallback(async (candidate) => {
    await getConfig(candidate)
    setToken(candidate)
  }, [])

  const logout = useCallback(() => setToken(null), [])

  const value = useMemo(
    () => ({ token, isAuthenticated: token != null, authenticate, logout }),
    [token, authenticate, logout],
  )

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth() {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth must be used within <AuthProvider>')
  return ctx
}
