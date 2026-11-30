import { defineConfig } from 'vite'

// 开发时：npm run dev 启动 Vite（默认 5173 端口），/api 请求（包括 WebSocket）
// 转发给本机 8080 端口上的 Go 网关。这样改前端不用重新编译 Go。
export default defineConfig({
  server: {
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', ws: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
})
