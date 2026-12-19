import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'

export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    port: 5173,
    proxy: {
      // 默认代理到 Go 后端（server，默认 8082）；后端未就绪时可用 `npm run dev:mock` 走 mock
      '/api': {
        target: process.env.VITE_PROXY_TARGET || 'http://localhost:8082',
        changeOrigin: true,
      },
    },
  },
  build: {
    rollupOptions: {
      output: {
        // 简单分包：框架 / UI 库 / AI 组件库 各自成块，便于缓存
        manualChunks: {
          vue: ['vue', 'vue-router', 'pinia'],
          'element-plus': ['element-plus', '@element-plus/icons-vue'],
          'element-plus-x': ['vue-element-plus-x'],
        },
      },
    },
  },
})
