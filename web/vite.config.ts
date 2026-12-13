import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const origin = 'http://127.0.0.1:5173'
const backend = 'http://127.0.0.1:17430'

export default defineConfig({
  plugins: [react()],
  server: {
    host: '127.0.0.1', port: 5173, strictPort: true, cors: false,
    proxy: {
      '/api': {
        target: backend, changeOrigin: true,
        configure(proxy) {
          proxy.on('proxyReq', (outgoing, incoming) => {
            if (incoming.headers.origin === origin && incoming.headers.host === '127.0.0.1:5173') {
              outgoing.setHeader('origin', backend)
            }
          })
        },
      },
    },
  },
})
