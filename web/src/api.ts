import { withBase } from './base'

export async function api<T = any>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(withBase(path), {
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      ...(init.headers || {})
    },
    ...init
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new Error(data.error || `请求失败 (${res.status})`)
  }
  return data as T
}

export function formatBytesPerSec(bps: number): string {
  if (!bps || bps < 1024) return `${(bps || 0).toFixed(0)} B/s`
  if (bps < 1024 * 1024) return `${(bps / 1024).toFixed(1)} KB/s`
  return `${(bps / (1024 * 1024)).toFixed(2)} MB/s`
}

export function formatBytesTotal(b: number): string {
  if (!b || b < 1024 * 1024) return `${((b || 0) / 1024).toFixed(1)} KB`
  if (b < 1024 ** 3) return `${(b / (1024 ** 2)).toFixed(1)} MB`
  if (b < 1024 ** 4) return `${(b / (1024 ** 3)).toFixed(2)} GB`
  return `${(b / (1024 ** 4)).toFixed(2)} TB`
}

export function formatUptime(sec: number): string {
  if (!sec) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}天${h}小时`
  if (h > 0) return `${h}小时${m}分`
  return `${m}分钟`
}
