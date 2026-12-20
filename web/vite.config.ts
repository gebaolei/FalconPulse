import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { readFileSync } from 'node:fs'

// 界面与后端共用同一个版本号：优先读仓库根目录 VERSION，回退到 package.json
const readText = (u: string) => {
  try {
    return readFileSync(new URL(u, import.meta.url), 'utf8')
  } catch {
    return ''
  }
}
const appVersion =
  readText('../VERSION').trim() ||
  (() => {
    try {
      return JSON.parse(readText('./package.json')).version || 'dev'
    } catch {
      return 'dev'
    }
  })()

// 统一 URL 前缀，需与 Server 的 -base-path / FP_BASE_PATH 保持一致（默认 /pulse）
const DEV_BASE = process.env.FP_BASE_PATH ?? '/pulse'
const cleanBase = (v: string) => {
  const t = (v || '').trim()
  if (!t || t === '/') return ''
  const withSlash = t.startsWith('/') ? t : `/${t}`
  return withSlash.replace(/\/+$/, '')
}
const DEV_PREFIX = cleanBase(DEV_BASE)

export default defineConfig(({ command }) => ({
  // 生产构建产出相对资源路径，由 Server 注入的 <base href> 决定实际前缀（切前缀无需重构前端）；
  // 开发模式沿用绝对 base，避免 vite 热更新资源路径失配。
  base: command === 'build' ? './' : '/',
  define: {
    __FP_DEV_BASE__: JSON.stringify(DEV_PREFIX),
    __APP_VERSION__: JSON.stringify(appVersion)
  },
  plugins: [
    vue(),
    tailwindcss(),
    {
      // 开发模式下模拟 Server 的 / -> /pulse/ 跳转
      name: 'fp-dev-base-redirect',
      configureServer(server: any) {
        if (!DEV_PREFIX) return
        server.middlewares.use((req: any, res: any, next: any) => {
          if (req.url === '/' || req.url === '/index.html') {
            res.writeHead(302, { Location: `${DEV_PREFIX}/` })
            res.end()
            return
          }
          next()
        })
      }
    }
  ],
  build: {
    outDir: '../cmd/server/dist',
    emptyOutDir: true,
    rollupOptions: {
      output: {
        // 拆出 echarts / vendor 长缓存分包，路由懒加载块保持轻量
        manualChunks(id: string) {
          if (id.includes('node_modules/echarts') || id.includes('node_modules/zrender')) return 'echarts'
          if (id.includes('node_modules')) return 'vendor'
        }
      }
    },
    chunkSizeWarningLimit: 700
  },
  server: {
    port: 5173,
    proxy: {
      // 统一前缀整体转发到 Server（生产模式下 API 同样带前缀）
      ...(DEV_PREFIX ? { [DEV_PREFIX]: { target: 'http://127.0.0.1:8080', changeOrigin: true, ws: true } } : {}),
      '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true, ws: true }
    }
  }
}))
