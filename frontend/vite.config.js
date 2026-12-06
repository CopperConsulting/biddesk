import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  server: {
    port: 5173,
    // Dev only: forward /api to the Go backend on :8080.
    proxy: { '/api': 'http://localhost:8080' }
  }
})
