import { fileURLToPath } from 'node:url'
import { resolve } from 'node:path'
import './scripts/esm-drive-hook.mjs'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import UnoCSS from 'unocss/vite'

/**
 * dev：/v1 代理到 Compose 中的 control-api（http://127.0.0.1:8080），避免 CORS 与 SSE 缓冲问题。
 * 可用 VITE_API_BASE_URL 直接指定后端绝对地址（跨域时后端需允许 CORS）。
 */
/** Windows 绝对路径要转成 file:// URL，否则 ESM loader 拒绝 d:\ 协议。 */
function toUrl(path: string): URL {
  return path.startsWith('file:') ? new URL(path) : new URL(`file:///${path.replaceAll('\\', '/')}`)
}

export default defineConfig({
  plugins: [vue(), UnoCSS()],
  resolve: {
    alias: {
      '@': fileURLToPath(toUrl(resolve(import.meta.dirname, 'src'))),
    },
  },
  server: {
    port: 5173,
    host: '127.0.0.1',
    proxy: {
      '/v1': {
        target: process.env.VITE_PROXY_TARGET ?? 'http://127.0.0.1:8080',
        changeOrigin: true,
        // SSE：关闭代理缓冲，保证事件即时下发
        configure(proxy) {
          proxy.on('proxyRes', (proxyRes) => {
            if (proxyRes.headers['content-type']?.includes('text/event-stream')) {
              proxyRes.headers['cache-control'] = 'no-cache, no-transform'
            }
          })
        },
      },
    },
  },
  build: {
    target: 'es2022',
    sourcemap: true,
    chunkSizeWarningLimit: 700,
  },
})
