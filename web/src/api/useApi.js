import { useMemo } from 'react'
import { useAuth } from '../auth/AuthContext.jsx'
import {
  UnauthorizedError,
  getHealth,
  listModules,
  listEvents,
  listSecrets,
  getConfig,
  startModule,
  stopModule,
  putSecret,
  deleteSecret,
  streamEvents,
} from './client.js'

// useApi binds the current session token to every endpoint function and
// routes any 401 back to the token screen by calling logout(). Components
// call e.g. api.listModules() without ever handling the token themselves.
export function useApi() {
  const { token, logout } = useAuth()

  return useMemo(() => {
    // guard injects the token as the first argument and, on a 401, logs out
    // (which unmounts the dashboard) before rethrowing so the caller can
    // stop whatever it was doing.
    const guard = (fn) => async (...args) => {
      try {
        return await fn(token, ...args)
      } catch (err) {
        if (err instanceof UnauthorizedError) logout()
        throw err
      }
    }

    return {
      // Unauthenticated liveness probe — no token, no logout-on-401.
      getHealth: (signal) => getHealth(signal),

      listModules: guard(listModules),
      listEvents: guard(listEvents),
      listSecrets: guard(listSecrets),
      getConfig: guard(getConfig),
      startModule: guard(startModule),
      stopModule: guard(stopModule),
      putSecret: guard(putSecret),
      deleteSecret: guard(deleteSecret),

      // streamEvents keeps its callback shape; we just wrap onError so a 401
      // mid-stream logs out the same way a failed request would.
      streamEvents: (opts = {}) =>
        streamEvents(token, {
          ...opts,
          onError: (err) => {
            if (err instanceof UnauthorizedError) logout()
            opts.onError?.(err)
          },
        }),
    }
  }, [token, logout])
}
