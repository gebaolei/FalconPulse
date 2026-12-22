import { ref } from 'vue'
import { absoluteAppURL } from './base'
import type { AgentRelease, DiskMount, NodeSnapshot } from './types'

/** 状态灯 / 徽标样式元数据 */
export function statusMeta(s: NodeSnapshot['status']) {
  if (s === 'online') {
    return {
      label: '在线',
      badgeClass: 'bg-emerald-500/10 text-emerald-500 dark:text-emerald-400 border border-emerald-500/20',
      dotClass: 'bg-emerald-500',
      ping: true
    }
  }
  if (s === 'unstable') {
    return {
      label: '重连中',
      badgeClass: 'bg-amber-500/10 text-amber-500 border border-amber-500/20',
      dotClass: 'bg-amber-400',
      ping: false
    }
  }
  return {
    label: '已离线',
    badgeClass: 'bg-rose-500/10 text-rose-500 border border-rose-500/20',
    dotClass: 'bg-rose-500',
    ping: false
  }
}

export function barGradient(pct: number) {
  if (pct >= 85) return 'from-rose-500 to-red-600'
  if (pct >= 70) return 'from-amber-400 to-orange-500'
  return 'from-cyan-400 to-blue-500'
}

export function barColor(pct: number) {
  if (pct >= 85) return 'bg-rose-500'
  if (pct >= 70) return 'bg-amber-400'
  return 'bg-cyan-500'
}

export const diskPalette = [
  '#38bdf8', '#f59e0b', '#10b981', '#a855f7',
  '#fb7185', '#22d3ee', '#f97316', '#84cc16'
]

/** 本机自监控节点的哨兵 Token（不参与 Agent 安装 / 升级） */
export function isLocalNode(n: NodeSnapshot) {
  return n.token === 'fp_local_self'
}

export function getDisks(n: NodeSnapshot): DiskMount[] {
  return n.metrics?.disks?.length ? n.metrics.disks : (n.host?.disks || [])
}

export function maxDisk(n: NodeSnapshot) {
  const ds = getDisks(n)
  if (!ds.length) return { mount: '/', pct: 0, count: 0 }
  const m = ds.reduce((a, b) => (b.pct > a.pct ? b : a), ds[0])
  return { mount: m.mount, pct: m.pct, count: ds.length }
}

/** 节点卡片挂载点：默认只展示前 2 个（/ 置顶，其余按使用率降序），可手动展开全部 */
export const MAX_CARD_DISKS = 2
export const expandedDisks = ref<Record<number, boolean>>({})

export function sortedDisks(n: NodeSnapshot) {
  return [...getDisks(n)].sort((a, b) => {
    if (a.mount === '/') return -1
    if (b.mount === '/') return 1
    return b.pct - a.pct
  })
}

export function visibleDisks(n: NodeSnapshot) {
  const ds = sortedDisks(n)
  return expandedDisks.value[n.id] ? ds : ds.slice(0, MAX_CARD_DISKS)
}

export function toggleDisks(n: NodeSnapshot) {
  expandedDisks.value = { ...expandedDisks.value, [n.id]: !expandedDisks.value[n.id] }
}

/** Agent 一键安装 / 原地平滑升级命令（自动适配统一 URL 前缀） */
export function nodeDeployCmd(n: NodeSnapshot) {
  const tok = n.token || '<NODE_TOKEN>'
  return `curl -fsSL ${absoluteAppURL('/install.sh')} | sudo bash -s -- ${tok}`
}

/* ------------------------- 告警中心展示辅助 ------------------------- */

/** 相对时间（中文）；超过 7 天回到绝对时间，便于回溯历史告警 */
export function relTime(ts: number): string {
  if (!ts) return '未知时间'
  const diff = Math.floor(Date.now() / 1000) - ts
  if (diff < 0) return new Date(ts * 1000).toLocaleString('zh-CN', { hour12: false })
  if (diff < 60) return `${diff} 秒前`
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  if (diff < 7 * 86400) return `${Math.floor(diff / 86400)} 天前`
  return new Date(ts * 1000).toLocaleString('zh-CN', {
    month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false
  })
}

/** 事件 kind 的中文名（后端 kind 为 offline / recover / cpu / mem / disk / notify / agent 等） */
const KIND_LABELS: Record<string, string> = {
  offline: '节点心跳断开（离线）',
  recover: '节点恢复上线',
  cpu: 'CPU 超阈值',
  mem: '内存超阈值',
  disk: '磁盘容量超阈值',
  load: '系统负载超阈值',
  net: '网络异常',
  notify: '通知渠道推送失败',
  agent: 'Agent 版本升级'
}

export function eventKindLabel(kind: string): string {
  return KIND_LABELS[kind] || (kind || '事件').toUpperCase()
}

export type EventLevelKey = 'critical' | 'warning' | 'resolved' | 'notify'

export interface EventLevelMeta {
  key: EventLevelKey
  label: string
  /** 图标 / 徒章使用的 Tailwind 类，与原型一致 */
  iconWrap: string
  chip: string
  icon: string
}

const LEVEL_ICONS = {
  critical: 'M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z',
  warning: 'M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z',
  resolved: 'M5 13l4 4L19 7',
  notify: 'M13.828 10.172a4 4 0 00-5.656 0l-4 4a4 4 0 105.656 5.656l1.102-1.101m-.758-4.899a4 4 0 005.656 0l4-4a4 4 0 00-5.656-5.656l-1.1 1.1'
}

/** 把后端的 severity/kind 映射成原型的四个级别：严重 / 预警 / 已恢复 / 推送失败 */
export function eventLevel(e: { severity: string; kind: string }): EventLevelMeta {
  if (e.kind === 'recover') {
    return { key: 'resolved', label: '已恢复', iconWrap: 'bg-emerald-500/15 text-emerald-500 border-emerald-500/20', chip: 'bg-emerald-500/15 text-emerald-500', icon: LEVEL_ICONS.resolved }
  }
  if (e.kind === 'notify') {
    return { key: 'notify', label: '推送失败', iconWrap: 'bg-violet-500/15 text-violet-500 border-violet-500/20', chip: 'bg-violet-500/15 text-violet-500', icon: LEVEL_ICONS.notify }
  }
  if (e.severity === 'error') {
    return { key: 'critical', label: '严重', iconWrap: 'bg-rose-500/15 text-rose-500 border-rose-500/20', chip: 'bg-rose-500/15 text-rose-500', icon: LEVEL_ICONS.critical }
  }
  if (e.severity === 'warning') {
    return { key: 'warning', label: '预警', iconWrap: 'bg-amber-500/15 text-amber-500 border-amber-500/20', chip: 'bg-amber-500/15 text-amber-500', icon: LEVEL_ICONS.warning }
  }
  return { key: 'resolved', label: '信息', iconWrap: 'bg-sky-500/15 text-sky-500 border-sky-500/20', chip: 'bg-sky-500/15 text-sky-500', icon: LEVEL_ICONS.warning }
}

/**
 * 语义化版本比较：a<b 返回 -1，相等 0，a>b 返回 1。
 * 空串或无法解析的版本视为最旧（旧版 Agent 不带版本号）；带 rc/dev 后缀的按段比较。
 */
export function compareVersions(a?: string, b?: string): number {
  const seg = (v?: string) =>
    (v || '')
      .trim()
      .replace(/^v/i, '')
      .split(/[.\-+]/)
      .map(s => (/^\d+$/.test(s) ? Number(s) : -1))
  const x = seg(a)
  const y = seg(b)
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const xv = x[i] ?? 0
    const yv = y[i] ?? 0
    if (xv === yv) continue
    return xv < yv ? -1 : 1
  }
  return 0
}

export type AgentVersionState = 'unknown' | 'outdated' | 'current' | 'newer'

export interface AgentVersionMeta {
  version: string
  label: string
  /** 展示用的 Tailwind 文字色类，空串表示用默认正文色 */
  cls: string
  state: AgentVersionState
  /** 版本落后且服务器上有对应架构二进制时才能点升级（在线与否由调用方判断） */
  upgradeable: boolean
  /** 不能升级 / 需要关注的原因，用作 tooltip */
  reason: string
}

/**
 * 把节点上报的 Agent 版本与服务器发布版本对比，结果驱动界面的版本徐章与“升级”按钮。
 * 判定规则与后端 cmd/server/upgrade.go 的 upgradeEligible 保持一致：
 * 版本落后要升，版本号相同但服务器上的构建更新也要升。
 * release 为 null（还没拉到发布清单）时只做展示，不判可升级。
 */
export function agentVersionMeta(n: NodeSnapshot, release: AgentRelease | null): AgentVersionMeta {
  const v = (n.host?.agent_version || '').trim()
  if (!v) {
    return {
      version: '',
      label: '旧版',
      cls: 'text-slate-400',
      state: 'unknown',
      upgradeable: false,
      reason: '旧版 Agent 不上报版本号，也听不懂升级指令；先用一键安装命令重跑一次，之后就能在界面点升级。'
    }
  }
  const arch = n.host?.agent_arch || ''
  const buildTime = n.host?.agent_build_time || ''
  const self = `上报版本 v${v}${buildTime ? `，构建于 ${buildTime}` : ''}${arch ? `（${arch}）` : ''}`

  if (!release || placeholderVersion(release.version)) {
    return {
      version: v,
      label: `v${v}`,
      cls: 'text-slate-400',
      state: 'unknown',
      upgradeable: false,
      reason: `${self}；服务器上的 Agent 还没发布或没注入版本号（直接 go build 的产物），请用一键安装命令`
    }
  }

  const cmp = compareVersions(v, release.version)
  // 版本号相同但服务器上的二进制是重新编译的：改代码没 bump 版本号时靠构建时间分辨新旧
  const sameVersionNewerBuild = cmp === 0 && newerBuildAvailable(buildTime, release.build_time)

  if (cmp < 0 || sameVersionNewerBuild) {
    const file = release.files?.[arch]
    if (arch && !file) {
      return {
        version: v,
        label: `v${v}`,
        cls: 'text-amber-500',
        state: 'outdated',
        upgradeable: false,
        reason: `${self} 落后于发布版本 v${release.version}，但服务器上没有 ${arch} 的二进制（make build-agents 会产出 linux-amd64 / linux-arm64）`
      }
    }
    const why =
      cmp < 0
        ? `落后于发布版本 v${release.version}；点升级会替换二进制并重启进程，指标中断约 5~10 秒`
        : `版本号相同，但服务器上是更新编译的构建（${buildTime || '?'} → ${release.build_time || '?'}）；点升级会重刷同一版本的新二进制`
    return {
      version: v,
      label: `v${v}`,
      cls: 'text-amber-500',
      state: 'outdated',
      upgradeable: true,
      reason: `${self}；${why}；失败会保留旧版本，失败与成功都会写进告警中心`
    }
  }
  if (cmp === 0) {
    return {
      version: v,
      label: `v${v}`,
      cls: '',
      state: 'current',
      upgradeable: false,
      reason: `${self}；已是服务器发布的最新构建${release.build_time ? `（${release.build_time}）` : ''}`
    }
  }
  return {
    version: v,
    label: `v${v}`,
    cls: 'text-cyan-500',
    state: 'newer',
    upgradeable: false,
    reason: `${self} 比服务器发布版本 v${release.version} 更新；不自动降级，如需回退请替换 data/bin 下的二进制，或手动跑低版本的安装命令`
  }
}

/** 构建时间解析（与后端 parseBuildTime 一致）：空 / unknown / 非 RFC3339 都算比不了 */
export function parseBuildTime(s?: string): number | null {
  const t = (s || '').trim()
  if (!t || t.toLowerCase() === 'unknown') return null
  const ms = Date.parse(t)
  return Number.isNaN(ms) ? null : ms
}

/** 节点正在跑的构建是否旧于服务器发布的构建 */
function newerBuildAvailable(nodeBuild?: string, releaseBuild?: string): boolean {
  const a = parseBuildTime(nodeBuild)
  const b = parseBuildTime(releaseBuild)
  if (a === null || b === null) return false
  return a < b
}

/** 版本号是不是没注入时的占位值（直接 go build 的产物会是 dev / unknown） */
export function placeholderVersion(v?: string): boolean {
  const s = (v || '').trim().replace(/^v/, '')
  if (!s || s === 'unknown' || s === 'dev') return true
  return !/^[0-9]/.test(s)
}

/**
 * 把最近几次 CPU 采样值（0~100）转成平滑 SVG Sparkline 路径（viewBox 0 0 48 16）。
 * 只有 1 个点时画一条水平基线；多点时结合绝对比例与局部波动，既能体现高低又能看出趋势。
 */
export function sparklinePath(values: number[] | undefined, fallbackPct = 0): string {
  const w = 48
  const h = 16
  const pad = 2
  const usableH = h - pad * 2
  const pts = values && values.length ? values : [fallbackPct]
  const series = pts.length === 1 ? [pts[0], pts[0]] : pts
  const maxVal = Math.max(25, ...series)
  const stepX = w / (series.length - 1)
  return series
    .map((v, i) => {
      const clamped = Math.max(0, Math.min(100, v))
      const ratio = clamped / maxVal
      const x = +(i * stepX).toFixed(1)
      const y = +(h - pad - ratio * usableH).toFixed(1)
      return `${i === 0 ? 'M' : 'L'}${x},${y}`
    })
    .join(' ')
}

export function sparklineAreaPath(values: number[] | undefined, fallbackPct = 0): string {
  const line = sparklinePath(values, fallbackPct)
  return `${line} L48,16 L0,16 Z`
}

/** 三网探测曲线配色（电信 / 联通 / 移动 + 扩展色） */
export const probePalette = ['#06b6d4', '#8b5cf6', '#10b981', '#f59e0b', '#ec4899', '#3b82f6']

export function probeColor(idx: number): string {
  return probePalette[idx % probePalette.length]
}

/** 判断节点是否支持三网探测（内置自监控恒支持；远程 Agent 需 proto >= 3） */
export function supportsProbe(n: NodeSnapshot): boolean {
  if (isLocalNode(n)) return true
  return (n.host?.agent_protocol || 0) >= 3
}

/** 格式化延迟值（ms） */
export function fmtRTT(v: number | null | undefined): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return '—'
  return v >= 100 ? `${Math.round(v)}ms` : `${v.toFixed(1)}ms`
}

/** 格式化丢包率百分比 */
export function fmtLoss(v: number | null | undefined): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return '—'
  return v === 0 ? '0%' : `${v.toFixed(1)}%`
}

/** 丢包率颜色分级 */
export function lossTextClass(v: number | null | undefined): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return 'text-slate-400'
  if (v >= 20) return 'text-rose-500 font-bold'
  if (v >= 5) return 'text-amber-500 font-semibold'
  return 'text-emerald-500'
}

/**
 * 把延迟序列（单位 ms，全丢包为 null）转为 SVG Sparkline 路径（viewBox 0 0 64 16）。
 * null 点断开路径不连线，避免把全丢包画成 0ms。
 */
export function rttSparklinePath(values: (number | null)[] | undefined, w = 64, h = 16): string {
  if (!values || !values.length) return ''
  const valid = values.filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
  if (!valid.length) return ''

  const pad = 2
  const usableH = h - pad * 2
  const minVal = Math.min(...valid)
  const maxVal = Math.max(...valid)
  const span = Math.max(maxVal - minVal, Math.max(minVal * 0.25, 1))
  const stepX = values.length === 1 ? w : w / (values.length - 1)

  const segs: string[] = []
  let penDown = false
  for (let i = 0; i < values.length; i++) {
    const v = values[i]
    if (typeof v !== 'number' || !Number.isFinite(v)) {
      penDown = false
      continue
    }
    const x = +(i * stepX).toFixed(1)
    const ratio = (v - minVal) / span
    const y = +(h - pad - ratio * usableH).toFixed(1)
    segs.push(`${penDown ? 'L' : 'M'}${x},${y}`)
    penDown = true
  }
  return segs.join(' ')
}
