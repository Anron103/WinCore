import { AuthProvider, useAuth } from './auth/AuthContext.jsx'
import TokenGate from './components/TokenGate.jsx'
import StatusBar from './components/StatusBar.jsx'
import ModuleRail from './components/ModuleRail.jsx'
import EventStream from './components/EventStream.jsx'
import ConfigPanel from './components/ConfigPanel.jsx'
import SecretsPanel from './components/SecretsPanel.jsx'

// Dashboard is everything shown once a valid token is held. The event stream
// gets the wide column; modules, config, and secrets share the side column.
function Dashboard() {
  const { logout } = useAuth()
  return (
    <div className="app">
      <StatusBar onLock={logout} />
      <main className="layout">
        <div className="layout__main">
          <EventStream />
        </div>
        <div className="layout__side">
          <ModuleRail />
          <ConfigPanel />
          <SecretsPanel />
        </div>
      </main>
    </div>
  )
}

function Root() {
  const { isAuthenticated } = useAuth()
  return isAuthenticated ? <Dashboard /> : <TokenGate />
}

export default function App() {
  return (
    <AuthProvider>
      <Root />
    </AuthProvider>
  )
}
