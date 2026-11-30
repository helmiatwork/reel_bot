import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'

// Build output goes into analytics-dashboard/, embedded in the Go binary and served at :8090.
export default defineConfig({
  plugins: [tailwindcss(), svelte()],
  base: '/',
  build: { outDir: '../analytics-dashboard', emptyOutDir: true },
  server: {
    port: 5180,
    proxy: { '/library': 'http://localhost:8090', '/learnings': 'http://localhost:8090', '/health': 'http://localhost:8090' }
  }
})
