import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    strictPort: true,
    fs: { deny: ['**/.env', '**/.env.*', '**/*.{crt,pem,key}', '**/.git/**', '**/data/**', '**/bin/**', '**/release/**', '**/.venv*/**', '**/test-results/**', '**/cmd/**', '**/scripts/**'] },
    proxy: { '/api': 'http://127.0.0.1:8080' },
  },
  preview: { host: '127.0.0.1', strictPort: true, proxy: { '/api': 'http://127.0.0.1:8080' } },
})
