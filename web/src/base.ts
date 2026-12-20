declare const __FP_DEV_BASE__: string
declare const __APP_VERSION__: string

declare global {
  interface Window {
    /** 由 Server 在 index.html 中注入的统一 URL 前缀（根路径模式时不注入） */
    __FP_BASE__?: string
  }
}

function clean(p: unknown): string {
  if (typeof p !== 'string') return ''
  let v = p.trim()
  if (!v || v === '/') return ''
  if (!v.startsWith('/')) v = '/' + v
  return v.replace(/\/+$/, '')
}

/**
 * 统一 URL 前缀（默认 /pulse，可用 -base-path / FP_BASE_PATH 调整）
 *
 * - 生产：Server 会在 index.html 注入 window.__FP_BASE__，切换前缀无需重新构建前端；
 * - 开发：vite dev server 无注入，取 vite.config.ts 中 define 的默认前缀；
 * - 根路径模式（-base-path 为空）：注入缺失且非开发模式 -> 空前缀。
 */
export const BASE: string = clean(
  typeof window !== 'undefined' && typeof window.__FP_BASE__ === 'string'
    ? window.__FP_BASE__
    : import.meta.env?.DEV && typeof __FP_DEV_BASE__ === 'string'
      ? __FP_DEV_BASE__
      : ''
)

/** 界面构建版本（取自 web/package.json，与后端同仓发布） */
export const APP_VERSION: string = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'dev'

/** 给站内路径加上统一前缀，例如 /api/nodes -> /pulse/api/nodes */
export function withBase(path: string): string {
  if (!BASE) return path
  return path.startsWith('/') ? BASE + path : `${BASE}/${path}`
}

/** 给站内路径加上统一前缀并补全为绝对地址（用于安装 / 升级命令展示） */
export function absoluteAppURL(path: string): string {
  return window.location.origin + withBase(path)
}

/** WebSocket 地址：ws(s)://host<prefix>/api/ws */
export function wsURL(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}${withBase(path)}`
}
