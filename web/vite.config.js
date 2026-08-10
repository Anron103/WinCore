import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The dashboard talks to the Core only over HTTP/SSE (Plan C). In dev the
// browser loads this app from Vite's origin (http://localhost:5173) while
// the Core listens on http://localhost:8080, so we proxy the API paths
// through Vite. That keeps every request same-origin from the browser's
// point of view — no CORS preflight, and the `Authorization: Bearer` header
// (including on the SSE stream) reaches the Core untouched.
//
// Override the target with NEXUSCORE_CORE_URL when the Core (or the mock in
// mock/server.js) listens elsewhere.
const CORE_TARGET = process.env.NEXUSCORE_CORE_URL || 'http://localhost:8080'

export default defineConfig({
  plugins: [react()],
  // Built straight into the Go package that embeds it. The output is committed
  // for the reason proto/gen is: a fresh checkout has to build without npm.
  build: { outDir: '../core/internal/dashboard/dist', emptyOutDir: true },
  server: {
    proxy: {
      // http-proxy streams responses, so GET /api/v1/events/stream works as
      // a live Server-Sent Events channel through this same rule.
      '/api': { target: CORE_TARGET, changeOrigin: true },
      '/healthz': { target: CORE_TARGET, changeOrigin: true },
    },
  },
})
