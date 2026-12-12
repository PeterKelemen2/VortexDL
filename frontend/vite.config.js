import { fileURLToPath, URL } from 'node:url'

import { defineConfig, loadEnv } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

// Paths the Go server answers (everything else is the SPA).
const API_PATHS = ['/auth', '/jobs', '/destinations', '/admin', '/media', '/health']

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '') // load all vars, not just VITE_*
  const BACKEND_PROXY_TARGET = env.BACKEND_PROXY_URL || 'http://localhost:8080'

  // changeOrigin stays false: the Go server's cross-origin protection compares
  // the Origin header with Host when a browser sends no Sec-Fetch-Site, and the
  // session cookie is set for the dev server's host.
  const backend = { target: BACKEND_PROXY_TARGET, changeOrigin: false }

  return {
    plugins: [
      vue(),
      tailwindcss(),
    ],
    // Every component uses <script setup>, so the Options API code can go.
    define: { __VUE_OPTIONS_API__: 'false' },
    resolve: {
      alias: {
        '@': fileURLToPath(new URL('./src', import.meta.url))
      },
    },
    server: {
      host: true,
      proxy: {
        ...Object.fromEntries(API_PATHS.map((path) => [path, backend])),
        // Server-Sent Events: stream each event through as it arrives. No
        // timeout (the server pings every 20 s) and nothing that buffers or
        // compresses the response.
        '/events': {
          ...backend,
          timeout: 0,
          proxyTimeout: 0,
          configure: (proxy) => {
            proxy.on('proxyReq', (proxyReq) => {
              proxyReq.setHeader('Accept-Encoding', 'identity')
            })
            proxy.on('proxyRes', (proxyRes) => {
              proxyRes.headers['cache-control'] = 'no-cache, no-transform'
              proxyRes.headers['x-accel-buffering'] = 'no'
            })
          },
        },
      },
    },
  }
})
