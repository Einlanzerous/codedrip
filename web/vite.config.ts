import { fileURLToPath, URL } from 'node:url'
import { defineConfig, type PluginOption } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fontLicenses } from './build/fontLicenses'

// The app is built into the Go binary's embed directory (internal/webui/dist), so
// `go build` bakes it in. Go serves it and owns the SPA fallback, so test those
// against the binary, not against this dev server.
const proxyTarget = process.env.CODEDRIP_DEV_PROXY ?? 'http://localhost:4022'

// CODEDRIP_MOCK=1 answers /api/v1 from an in-memory fixture server (web/dev/), for
// running the UI without a backend. It is a dev-server plugin only: it is never
// imported from src/ and `apply: 'serve'` keeps it out of `vite build`.
// CODEDRIP_MOCK_AS=learner shows the UI as a signed-in non-owner, =expired as a
// lapsed Access session (every request 401); the default is the local owner.
const mock: PluginOption[] = []
if (process.env.CODEDRIP_MOCK) {
  const { mockApi } = await import('./dev/mockApi')
  mock.push(mockApi())
}

export default defineConfig({
  // fontLicenses: the OFL texts of the bundled fonts, at /licenses/fonts.txt.
  plugins: [vue(), fontLicenses(fileURLToPath(new URL('./package.json', import.meta.url))), ...mock],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  build: {
    // Firefox is the primary browser: Baseline Widely available plus a Firefox 160
    // floor. Anything newer is progressive enhancement.
    target: ['es2022', 'firefox160', 'chrome120', 'safari17'],
    outDir: fileURLToPath(new URL('../internal/webui/dist', import.meta.url)),
    // outDir is outside the Vite root, so Vite only empties it when told to.
    // That removes .gitkeep too; `make web-build` puts it back.
    emptyOutDir: true,
    // A data: URI would be blocked by font-src 'self'.
    assetsInlineLimit: 0,
    sourcemap: false,
  },
  server: {
    port: 5173,
    proxy: process.env.CODEDRIP_MOCK ? undefined : { '/api': proxyTarget, '/healthz': proxyTarget },
  },
  test: {
    environment: 'happy-dom',
    include: ['src/**/*.test.ts', 'build/**/*.test.ts'],
  },
})
