import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// The app is built into the Go binary's embed directory (internal/webui/dist), so
// `go build` bakes it in. Go serves it and owns the SPA fallback, so test those
// against the binary, not against this dev server.
const proxyTarget = process.env.CODEDRIP_DEV_PROXY ?? 'http://localhost:4022'

export default defineConfig({
  plugins: [vue()],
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
    assetsInlineLimit: 0,
    sourcemap: false,
  },
  server: {
    port: 5173,
    proxy: { '/api': proxyTarget, '/healthz': proxyTarget },
  },
  test: {
    environment: 'happy-dom',
    include: ['src/**/*.test.ts'],
  },
})
