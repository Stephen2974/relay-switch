import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The production bundle is embedded into the native Wails application.
export default defineConfig({
  plugins: [react()],
  build: { target: 'es2022' },
})
