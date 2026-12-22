import { computed, ref, watch } from 'vue'
import { api } from './api'
import { wsURL } from './base'
import { copyToClipboard } from './clipboard'
import { agentVersionMeta, diskPalette as DISK_SERIES_COLORS, isLocalNode, parseBuildTime } from './display'
import type {
  AgentRelease,
  AlertEvent,
  AlertRule,
  HistoryPoint,
  NodeSnapshot,
  PingHistoryPoint,
  ProbeTarget,
  SystemSettings,
  User
} from './types'

export type HistoryRange = '1h' | '6h' | '24h' | '7d' | '30d' | '90d'

/* ------------------------------- 会话与主题 ------------------------------- */

export const theme = ref<'light' | 'dark'>('dark')
export const user = ref<User | null>(null)
export const checkingAuth = ref(true)
export const loginForm = ref({ username: 'admin', password: '' })
export const loginErr = ref('')

export const isAdmin = computed(() => user.value?.role === 'admin')

/* ------------------------------ 导航菜单元数据 ------------------------------ */

export interface NavItem {
  key: 'board' | 'detail' | 'alerts' | 'settings'
  label: string
  /** 静态路由（detail 为动态节点路由，实际路径由壳层拼接） */
  path: string
  icon: string
  icon2?: string
}

export const navItems: NavItem[] = [
  {
    key: 'board',
    label: '节点看板',
    path: '/nodes',
    icon: 'M4 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2V6zM14 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2V6zM4 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2v-2zM14 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2v-2z'
  },
  {
    key: 'detail',
    label: '节点详情',
    path: '/nodes',
    icon: 'M9 19v-6a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2a2 2 0 002-2zm0 0V9a2 2 0 012-2h2a2 2 0 012 2v10m-6 0a2 2 0 002 2h2a2 2 0 002-2m0 0V5a2 2 0 012-2h2a2 2 0 012 2v14a2 2 0 01-2 2h-2a2 2 0 01-2-2z'
  },
  {
    key: 'alerts',
    label: '告警中心',
    path: '/alerts',
    icon: 'M15 17h5l-1.405-1.405A2.032 2.032 0 0118 14.158V11a6.002 6.002 0 00-4-5.659V5a2 2 0 10-4 0v.341C7.67 6.165 6 8.388 6 11v3.159c0 .538-.214 1.055-.595 1.436L4 17h5m6 0v1a3 3 0 11-6 0v-1m6 0H9'
  },
  {
    key: 'settings',
    label: '系统设置',
    path: '/settings',
    icon: 'M10.325 4.317c.426-1.756 2.924-1.756 3.35 0a1.724 1.724 0 002.573 1.066c1.543-.94 3.31.826 2.37 2.37a1.724 1.724 0 001.065 2.572c1.756.426 1.756 2.924 0 3.35a1.724 1.724 0 00-1.066 2.573c.94 1.543-.826 3.31-2.37 2.37a1.724 1.724 0 00-2.572 1.065c-.426 1.756-2.924 1.756-3.35 0a1.724 1.724 0 01-2.573-1.066c-1.543.94-3.31-.826-2.37-2.37a1.724 1.724 0 00-1.065-2.572c-1.756-.426-1.756-2.924 0-3.35a1.724 1.724 0 011.066-2.573c-.94-1.543.826-3.31 2.37-2.37.996.608 2.296.07 2.572-1.065z',
    icon2: 'M15 12a3 3 0 11-6 0 3 3 0 016 0z'
  }
]

export function setTheme(t: 'light' | 'dark') {
  theme.value = t
  localStorage.setItem('fp_theme', t)
  if (t === 'dark') document.documentElement.classList.add('dark')
  else document.documentElement.classList.remove('dark')
}

export function initTheme() {
  setTheme((localStorage.getItem('fp_theme') as 'light' | 'dark') || 'dark')
}

export function toggleTheme() {
  const next = theme.value === 'dark' ? 'light' : 'dark'
  setTheme(next)
  toast(`已切换至 ${next === 'dark' ? '暗黑模式 🌙' : '明亮模式 ☀️'}`)
}

/* --------------------------------- Toast -------------------------------- */

export type ToastType = 'success' | 'error' | 'info'
export const toastState = ref<{ msg: string; type: ToastType }>({ msg: '', type: 'success' })
export const toastMsg = computed(() => toastState.value.msg)
let toastTimer: number | null = null

export function toast(msg: string, type: ToastType = 'success') {
  if (toastTimer !== null) window.clearTimeout(toastTimer)
  toastState.value = { msg, type }
  toastTimer = window.setTimeout(() => {
    toastState.value = { msg: '', type: 'success' }
    toastTimer = null
  }, 2600)
}

export async function copyText(text: string, msg = '已复制到剪贴板') {
  if (!text) return
  const ok = await copyToClipboard(text)
  toast(ok ? msg : '复制失败，请手动选中文本后按 Ctrl+C', ok ? 'success' : 'error')
}

/* ------------------------------- 确认弹窗 ------------------------------- */

export interface ConfirmOptions {
  title: string
  message: string
  confirmText?: string
  cancelText?: string
  danger?: boolean
}

export const confirmState = ref<(ConfirmOptions & { open: boolean }) | null>(null)
let confirmResolver: ((ok: boolean) => void) | null = null

export function askConfirm(opts: ConfirmOptions): Promise<boolean> {
  if (confirmResolver) confirmResolver(false)
  confirmState.value = { ...opts, open: true }
  return new Promise(resolve => {
    confirmResolver = resolve
  })
}

export function resolveConfirm(ok: boolean) {
  confirmState.value = null
  const r = confirmResolver
  confirmResolver = null
  r?.(ok)
}

/* --------------------------------- 节点 --------------------------------- */

export const nodes = ref<NodeSnapshot[]>([])
export const selectedNodeId = ref<number | null>(null)
export const wsConnected = ref(false)
/** 每个节点最近 24 次 CPU 采样值（用于看板卡片实时微波形） */
export const cpuSparklines = ref<Record<number, number[]>>({})
const MAX_SPARKLINE_POINTS = 24
let ws: WebSocket | null = null

function recordSparklines(list: NodeSnapshot[]) {
  const next = { ...cpuSparklines.value }
  const aliveIds = new Set<number>()
  for (const n of list) {
    aliveIds.add(n.id)
    if (n.status === 'online' && n.metrics) {
      const prev = next[n.id] ? [...next[n.id]] : []
      prev.push(Number((n.metrics.cpu_pct || 0).toFixed(1)))
      if (prev.length > MAX_SPARKLINE_POINTS) prev.splice(0, prev.length - MAX_SPARKLINE_POINTS)
      next[n.id] = prev
    }
  }
  for (const k of Object.keys(next)) {
    if (!aliveIds.has(Number(k))) delete next[Number(k)]
  }
  cpuSparklines.value = next
}

export const selectedNode = computed(
  () => nodes.value.find(n => n.id === selectedNodeId.value) || null
)

export const groups = computed(() => {
  const s = new Set<string>()
  nodes.value.forEach(n => s.add(n.group_name || '默认'))
  return Array.from(s)
})

export const summary = computed(() => {
  let online = 0, unstable = 0, offline = 0, cpuSum = 0, memSum = 0, upSum = 0, dnSum = 0, loadSum = 0
  let maxDiskPct = 0, maxDiskNode = ''
  nodes.value.forEach(n => {
    if (n.status === 'online') online++
    else if (n.status === 'unstable') unstable++
    else offline++
    if (n.metrics && n.status === 'online') {
      cpuSum += n.metrics.cpu_pct
      memSum += n.metrics.mem_pct
      upSum += n.metrics.net_up_bps
      dnSum += n.metrics.net_dn_bps
      loadSum += n.metrics.load1 || 0
    }
    const ds = n.metrics?.disks?.length ? n.metrics.disks : (n.host?.disks || [])
    for (const d of ds) {
      if (d.pct > maxDiskPct) {
        maxDiskPct = d.pct
        maxDiskNode = n.name
      }
    }
  })
  const avgCpu = online ? (cpuSum / online).toFixed(1) : '0.0'
  const avgMem = online ? (memSum / online).toFixed(1) : '0.0'
  const avgLoad = online ? (loadSum / online).toFixed(2) : '0.00'
  const healthPct = nodes.value.length ? Math.round((online / nodes.value.length) * 100) : 100
  return {
    total: nodes.value.length,
    online,
    unstable,
    offline,
    avgCpu,
    avgMem,
    avgLoad,
    upSum,
    dnSum,
    healthPct,
    maxDiskPct: Number(maxDiskPct.toFixed(1)),
    maxDiskNode
  }
})

/** 当前实时异常总数（实时离线/重连节点 + 当前超过启用阈值规则的指标项） */
export const activeIssueCount = computed(() => {
  const enabledRules = rules.value.filter(r => r.enabled)
  let count = 0

  for (const n of nodes.value) {
    // 1) 节点当前处于离线或重连抖动状态
    if (n.status !== 'online') {
      count++
      continue
    }
    // 2) 在线节点中当前触发了已启用告警规则的指标项
    if (!n.metrics) continue
    const ds = n.metrics.disks?.length ? n.metrics.disks : (n.host?.disks || [])
    const maxDiskPct = ds.length ? Math.max(...ds.map(d => d.pct || 0)) : 0
    for (const r of enabledRules) {
      const val =
        r.metric === 'cpu' ? n.metrics.cpu_pct :
        r.metric === 'mem' ? n.metrics.mem_pct :
        r.metric === 'disk' ? maxDiskPct : -1
      if (val >= r.threshold) count++
    }
  }
  return count
})

export async function fetchNodes() {
  const res = await api<{ nodes: NodeSnapshot[] }>('/api/nodes')
  nodes.value = res.nodes || []
  recordSparklines(nodes.value)
  ensureDefaultSelection()
}

/** 保证「节点详情」导航项始终有有效目标 */
export function ensureDefaultSelection() {
  if (!nodes.value.length) {
    if (selectedNodeId.value !== null) {
      selectedNodeId.value = null
      historyLoadedFor.value = null
    }
    return
  }
  if (nodes.value.some(n => n.id === selectedNodeId.value)) return
  const firstOnline = nodes.value.find(n => n.status === 'online')
  selectedNodeId.value = (firstOnline || nodes.value[0]).id
}

/* --------------------------------- 历史 --------------------------------- */

export const historyRange = ref<HistoryRange>('24h')
export const historySource = ref('30s')
export const historyPoints = ref<HistoryPoint[]>([])
export const historyLoadedFor = ref<number | null>(null)
export const historyLoading = ref(false)
export const hiddenDiskMounts = ref<Record<string, boolean>>({})

// 三网延迟与丢包历史
export const pingHistoryPoints = ref<PingHistoryPoint[]>([])
export const pingHistoryTargets = ref<ProbeTarget[]>([])
export const pingHistorySource = ref<'raw' | '5m'>('raw')
export const pingHistoryEnabled = ref(false)
export const pingHistoryLoading = ref(false)

export async function fetchHistory(silent = false) {
  if (!selectedNodeId.value) return
  if (!silent) historyLoading.value = true
  try {
    const res = await api<{ points: HistoryPoint[]; source: string }>(
      `/api/nodes/${selectedNodeId.value}/history?range=${historyRange.value}`
    )
    historyPoints.value = res.points || []
    historySource.value = res.source || '30s'
    historyLoadedFor.value = selectedNodeId.value
  } finally {
    if (!silent) historyLoading.value = false
  }
}

export async function fetchPingHistory(silent = false) {
  if (!selectedNodeId.value) return
  if (!silent) pingHistoryLoading.value = true
  try {
    const res = await api<{
      probe_enabled: boolean
      targets: ProbeTarget[]
      points: PingHistoryPoint[]
      source: 'raw' | '5m'
    }>(`/api/nodes/${selectedNodeId.value}/ping-history?range=${historyRange.value}`)
    pingHistoryEnabled.value = !!res.probe_enabled
    pingHistoryTargets.value = res.targets || []
    pingHistoryPoints.value = res.points || []
    pingHistorySource.value = res.source || 'raw'
  } finally {
    if (!silent) pingHistoryLoading.value = false
  }
}

export function resetHistoryCache() {
  historyPoints.value = []
  historyLoadedFor.value = null
  hiddenDiskMounts.value = {}
  pingHistoryPoints.value = []
  pingHistoryTargets.value = []
  pingHistoryEnabled.value = false
}

export const availableDiskMounts = computed(() => {
  const set = new Set<string>()
  if (selectedNode.value) {
    selectedNode.value.metrics?.disks?.forEach(d => set.add(d.mount))
    selectedNode.value.host?.disks?.forEach(d => set.add(d.mount))
  }
  historyPoints.value.forEach(p => {
    if (p.disk_mounts) Object.keys(p.disk_mounts).forEach(m => set.add(m))
  })
  return Array.from(set).sort((a, b) => {
    if (a === '/') return -1
    if (b === '/') return 1
    return a.localeCompare(b)
  })
})

export const hasHiddenDiskMount = computed(() =>
  availableDiskMounts.value.some(m => hiddenDiskMounts.value[m])
)

export const diskChartSeries = computed(() => {
  const mounts = availableDiskMounts.value
  const hasPerMountData = historyPoints.value.some(
    p => p.disk_mounts && Object.keys(p.disk_mounts).length > 0
  )

  if (!mounts.length || (!hasPerMountData && historyPoints.value.length > 0)) {
    return [
      {
        name: '最高挂载盘',
        color: '#f59e0b',
        data: historyPoints.value.map(p => p.disk_max_pct)
      }
    ]
  }

  return mounts
    .map((mount, idx) => ({
      mount,
      color: DISK_SERIES_COLORS[idx % DISK_SERIES_COLORS.length]
    }))
    .filter(item => !hiddenDiskMounts.value[item.mount])
    .map(item => ({
      name: item.mount,
      color: item.color,
      data: historyPoints.value.map(p =>
        p.disk_mounts && p.disk_mounts[item.mount] !== undefined
          ? p.disk_mounts[item.mount]
          : null
      )
    }))
})

export function setHiddenDiskMounts(mounts: Record<string, boolean>) {
  hiddenDiskMounts.value = mounts
}

/* ------------------------------ 告警 / 设置 / 用户 ------------------------------ */

export const rules = ref<AlertRule[]>([])
export const events = ref<AlertEvent[]>([])
export const settings = ref<SystemSettings>({
  offline_grace_sec: 60,
  raw_retain_days: 7,
  agg_retain_days: 90,
  webhook_url: '',
  feishu_webhook: '',
  feishu_secret: '',
  wecom_webhook: '',
  wecom_app_corp_id: '',
  wecom_app_corp_secret: '',
  wecom_app_agent_id: '',
  wecom_app_to_user: '@all',
  wecom_app_format: 'text',
  tg_bot_token: '',
  tg_chat_id: '',
  public_ip_probe: true,
  public_ip_source: '',
  agent_github_repo: '',
  notify_rich_text: true,
  notify_panel_url: '',
  probe_interval_sec: 300,
  probe_count: 4,
  probe_timeout_ms: 2000,
  probe_targets: []
})

// 最近一次从服务端读到 / 保存成功的快照，用来判断“有改动还没保存”
const savedSnapshot = ref('')
export const settingsDirty = computed(
  () => Boolean(savedSnapshot.value) && JSON.stringify(settings.value) !== savedSnapshot.value
)

function snapshotSettings() {
  savedSnapshot.value = JSON.stringify(settings.value)
}

export const users = ref<User[]>([])
export const newUser = ref({ username: '', password: '', role: 'viewer' })

export const diskEst = computed(() => {
  const count = Math.max(nodes.value.length, 10)
  const rawRows = count * 2 * 60 * 24 * settings.value.raw_retain_days
  const aggRows = count * 12 * 24 * settings.value.agg_retain_days
  const rawMB = Math.round((rawRows * 280) / (1024 * 1024))
  const aggMB = Math.round((aggRows * 280) / (1024 * 1024))
  const totalMB = rawMB + aggMB
  const rawPct = totalMB ? Math.round((rawMB / totalMB) * 100) : 70
  return { count, rawMB, aggMB, totalMB, rawPct, aggPct: 100 - rawPct }
})

export async function fetchSettings() {
  const res = await api<{ settings: SystemSettings }>('/api/settings')
  // 非 admin 的回包会剔掉敏感字段，这里合并而不是直接覆盖，免得本地值被抹成 undefined
  settings.value = { ...settings.value, ...res.settings }
  snapshotSettings()
}

/* ------------------------- Agent 发布版本与手动升级 ------------------------- */

// 服务器上发布的 Agent 版本（data/bin 里的二进制）；拉不到时为 null，界面只显版本不判“可升级”
export const agentRelease = ref<AgentRelease | null>(null)

export async function fetchAgentRelease() {
  try {
    const res = await api<{ release: AgentRelease }>('/api/agent/releases')
    agentRelease.value = res.release || null
  } catch {
    agentRelease.value = null
  }
}

// 手动升级：只有点了“升级”才会下发，服务端不做任何自动升级，也不自动回滚。
// upgradingNodes 记住本浏览器已下发的节点与期望的构建（id → 目标）；
// 同版本重刷时版本号不变，只能靠构建时间确认“升级中”结束。
export interface UpgradeTarget {
  version: string
  build: string
  from: string
  fromBuild: string
}

export const upgradingNodes = ref<Record<number, UpgradeTarget>>({})
export const upgradingAll = ref(false)
const upgradeTimeouts = new Map<number, number>()

// 与后端 upgradeConfirmWindow 保持一致
const UPGRADE_CONFIRM_MS = 5 * 60 * 1000

export function isUpgrading(nodeId: number) {
  return !!upgradingNodes.value[nodeId]
}

/** 需要升级的节点：版本落后（或同版本但服务器上是新构建）且服务器上有对应架构的二进制；本机自监控节点不算 */
export const upgradeableNodes = computed(() =>
  nodes.value.filter(
    (n) => !isLocalNode(n) && agentVersionMeta(n, agentRelease.value).upgradeable && !isUpgrading(n.id)
  )
)

export const upgradeableCount = computed(() => upgradeableNodes.value.length)

/** 与后端 upgradeConfirmed 保持一致：版本必须等于目标；构建能比时要求一致，比不了但确实换了构建也算到位 */
function upgradeArrived(n: NodeSnapshot, t: UpgradeTarget): boolean {
  if ((n.host?.agent_version || '').trim() !== t.version) return false
  const cur = parseBuildTime(n.host?.agent_build_time)
  const want = parseBuildTime(t.build)
  if (cur !== null && want !== null && cur === want) return true
  const from = parseBuildTime(t.fromBuild)
  return cur !== null && from !== null && cur !== from
}

function markUpgrading(n: NodeSnapshot, target: { version: string; build: string }) {
  upgradingNodes.value[n.id] = {
    version: target.version,
    build: target.build || '',
    from: (n.host?.agent_version || '').trim(),
    fromBuild: (n.host?.agent_build_time || '').trim()
  }
  const old = upgradeTimeouts.get(n.id)
  if (old) window.clearTimeout(old)
  // 超时只收界面状态，真实结果以告警中心的事件为准
  upgradeTimeouts.set(
    n.id,
    window.setTimeout(() => {
      if (upgradingNodes.value[n.id]?.version === target.version) {
        delete upgradingNodes.value[n.id]
        toast(`v${target.version} 未在 5 分钟内确认，请到告警中心查看结果（下载慢、sha256 不符或进程未重启都可能）`, 'info')
      }
      upgradeTimeouts.delete(n.id)
    }, UPGRADE_CONFIRM_MS)
  )
}

function clearUpgrading(nodeId: number) {
  const t = upgradeTimeouts.get(nodeId)
  if (t) window.clearTimeout(t)
  upgradeTimeouts.delete(nodeId)
  delete upgradingNodes.value[nodeId]
}

// 节点上报的版本 / 构建达到目标 → 这次升级确认成功
watch(
  nodes,
  (list) => {
    for (const [idStr, t] of Object.entries(upgradingNodes.value)) {
      const id = Number(idStr)
      const n = list.find((x) => x.id === id)
      if (!n) {
        clearUpgrading(id)
        continue
      }
      if (upgradeArrived(n, t)) {
        clearUpgrading(id)
        toast(
          t.from === t.version
            ? `「${n.name}」已重刷到 v${t.version} 的新构建`
            : `「${n.name}」已升级到 v${t.version}`
        )
      }
    }
  },
  { deep: true }
)

/** 升级单个节点（管理员手动触发） */
export async function upgradeNode(n: NodeSnapshot) {
  const rel = agentRelease.value
  const target = rel?.version
  if (!target) {
    toast('还没拿到服务器上的 Agent 版本，请先确认 data/bin 里有二进制（make build-agents）', 'error')
    return
  }
  const from = n.host?.agent_version
    ? `v${n.host.agent_version}${n.host.agent_build_time ? `（构建于 ${n.host.agent_build_time}）` : ''}`
    : '未知（旧版）'
  const sameVersion = (n.host?.agent_version || '').trim() === target
  const head = sameVersion
    ? `「${n.name}」已经是 v${target}，但服务器上有更新编译的构建${rel?.build_time ? `（${rel.build_time}）` : ''}，要重刷吗？`
    : `确认把节点「${n.name}」的 Agent 从 ${from} 升级到 v${target}？`
  const ok = await askConfirm({
    title: sameVersion ? '重刷 Agent 构建' : '升级节点 Agent',
    message: `${head}\n\n节点会自己下载、校验 sha256、替换二进制并重启（约 10 秒指标中断）；失败会保留旧版本继续跑，成功与失败都写入告警中心。`,
    confirmText: sameVersion ? '确认重刷' : `升级到 v${target}`
  })
  if (!ok) return
  try {
    const res = await api<{ target_version: string; target_build_time?: string }>(`/api/nodes/${n.id}/upgrade`, { method: 'POST' })
    markUpgrading(n, {
      version: res.target_version || target,
      build: res.target_build_time || rel?.build_time || ''
    })
    toast(`已向「${n.name}」下发 v${res.target_version || target} 升级指令，等待节点下载重启`, 'info')
  } catch (e: any) {
    toast(`升级下发失败：${e?.message || e}`, 'error')
  }
}

/** 升级所有版本落后的节点（逐个下发，间隔 5 秒） */
export async function upgradeAllNodes() {
  const target = agentRelease.value?.version
  const list = upgradeableNodes.value
  if (!list.length) {
    toast('没有需要升级的节点', 'info')
    return
  }
  const ok = await askConfirm({
    title: '批量升级 Agent',
    message: `确认把 ${list.length} 个节点升级到 v${target}？\n\n服务端逐个下发指令（间隔 5 秒）以免打爆出口带宽，每个节点独立下载与重启，结果写入告警中心。`,
    confirmText: `升级全部 (${list.length})`
  })
  if (!ok) return
  upgradingAll.value = true
  try {
    const res = await api<{
      target_version: string
      target_build_time?: string
      dispatched: { node_id: number; node_name: string }[]
      skipped: { node_id: number; reason: string }[]
    }>('/api/agent/upgrade-all', { method: 'POST' })
    const t = res.target_version || target || ''
    const build = res.target_build_time || agentRelease.value?.build_time || ''
    for (const d of res.dispatched || []) {
      const node = nodes.value.find((x) => x.id === d.node_id)
      if (node) markUpgrading(node, { version: t, build })
    }
    const skipped = res.skipped?.length || 0
    toast(`已向 ${(res.dispatched || []).length} 个节点下发 v${t} 升级指令${skipped ? `，${skipped} 个已跳过` : ''}`)
  } catch (e: any) {
    toast(`批量升级失败：${e?.message || e}`, 'error')
  } finally {
    upgradingAll.value = false
  }
}

/* --------------------------------- 告警事件 --------------------------------- */

export async function fetchAlerts() {
  const [r, e] = await Promise.all([
    api<{ rules: AlertRule[] }>('/api/alerts/rules'),
    api<{ events: AlertEvent[] }>('/api/alerts/events')
  ])
  rules.value = r.rules || []
  events.value = e.events || []
}

export async function fetchUsers() {
  const res = await api<{ users: User[] }>('/api/users')
  users.value = res.users || []
}

export async function toggleRule(rule: AlertRule) {
  rule.enabled = !rule.enabled
  await api(`/api/alerts/rules/${rule.id}`, { method: 'PUT', body: JSON.stringify(rule) })
  toast('规则状态已更新')
  await fetchAlerts().catch(() => {})
}

/* ------------------------------ 告警规则新增 / 编辑 ------------------------------ */

// 引擎只评估这三类指标，下拉框与之对齐，避免建了不生效的规则
export const ruleMetrics: { value: AlertRule['metric']; label: string; hint: string }[] = [
  { value: 'cpu', label: 'CPU 使用率', hint: '取采样周期内平均 CPU 百分比' },
  { value: 'mem', label: '内存使用率', hint: '取采样周期内内存百分比' },
  { value: 'disk', label: '磁盘使用率', hint: '遍历所有物理挂载点，取最高一个' }
]

export const ruleModal = ref(false)
export const ruleErr = ref('')
export const savingRule = ref(false)
export const ruleForm = ref<AlertRule>(blankRule())

function blankRule(): AlertRule {
  return { id: 0, name: '', metric: 'cpu', threshold: 85, consecutive: 3, enabled: true }
}

/** 不传 rule 即新增 */
export function openRuleModal(rule?: AlertRule) {
  ruleErr.value = ''
  ruleForm.value = rule ? { ...rule } : blankRule()
  ruleModal.value = true
}

export function closeRuleModal() {
  ruleModal.value = false
  ruleErr.value = ''
}

export async function saveRule() {
  const f = ruleForm.value
  const name = f.name.trim()
  if (!name) {
    ruleErr.value = '规则名称不能为空'
    return
  }
  if (!ruleMetrics.some(m => m.value === f.metric)) {
    ruleErr.value = '请选择被监控的指标'
    return
  }
  const threshold = Number(f.threshold)
  if (!(threshold > 0) || (f.metric !== 'disk' && threshold > 100)) {
    ruleErr.value = f.metric === 'disk' ? '磁盘阈值需大于 0' : '使用率阈值需在 0-100 之间'
    return
  }
  const consecutive = Math.min(20, Math.max(1, Math.round(Number(f.consecutive) || 1)))

  savingRule.value = true
  ruleErr.value = ''
  const isNew = !f.id
  try {
    await api(isNew ? '/api/alerts/rules' : `/api/alerts/rules/${f.id}`, {
      method: isNew ? 'POST' : 'PUT',
      body: JSON.stringify({ ...f, name, threshold, consecutive })
    })
    await fetchAlerts().catch(() => {})
    closeRuleModal()
    toast(isNew ? `规则「${name}」已创建` : '规则已保存')
  } catch (e: any) {
    ruleErr.value = e?.message || '保存失败'
  } finally {
    savingRule.value = false
  }
}

export async function removeRule(rule: AlertRule) {
  const ok = await askConfirm({
    title: '删除告警规则',
    message: `确定删除规则「${rule.name}」？删除后不可恢复。`,
    confirmText: '确认删除',
    danger: true
  })
  if (!ok) return
  try {
    await api(`/api/alerts/rules/${rule.id}`, { method: 'DELETE' })
    await fetchAlerts().catch(() => {})
    toast('规则已删除')
  } catch (e: any) {
    toast(e?.message || '删除失败', 'error')
  }
}

export async function saveSettings() {
  await api('/api/settings', { method: 'PUT', body: JSON.stringify(settings.value) }).then(
    () => {
      snapshotSettings()
      toast('系统设置已保存并立即生效')
    },
    (e: any) => toast(e?.message || '保存失败', 'error')
  )
}

/* ------------------------------ 通知渠道发送测试 ------------------------------ */

export type NotifyChannel = 'feishu' | 'wecom' | 'wecom_app' | 'webhook' | 'telegram'

// 当前正在测试的渠道（控制按钮 loading）
export const notifyTesting = ref('')
// 每个渠道最近一次的测试结果，就地展示在输入框下方
export const notifyResults = ref<Partial<Record<NotifyChannel, { ok: boolean; detail: string }>>>({})

// 根据输入框当前值组装测试参数（后端会用它覆盖已保存配置，所以不必先保存）
function notifyTestBody(channel: NotifyChannel): Record<string, string | boolean> {
  const s = settings.value
  // 排版相关参数对所有通道生效：测出来的就是真实告警的样子
  const style = { rich_text: s.notify_rich_text, panel_url: s.notify_panel_url.trim() }
  switch (channel) {
    case 'feishu':
      return { channel, ...style, url: s.feishu_webhook.trim(), secret: s.feishu_secret.trim() }
    case 'wecom':
      return { channel, ...style, url: s.wecom_webhook.trim() }
    case 'wecom_app':
      return {
        channel,
        ...style,
        corp_id: s.wecom_app_corp_id.trim(),
        corp_secret: s.wecom_app_corp_secret.trim(),
        agent_id: s.wecom_app_agent_id.trim(),
        to_user: s.wecom_app_to_user.trim(),
        format: s.wecom_app_format
      }
    case 'webhook':
      return { channel, ...style, url: s.webhook_url.trim() }
    default:
      return { channel, ...style, token: s.tg_bot_token.trim(), chat_id: s.tg_chat_id.trim() }
  }
}

// 输入是否足以发起测试
export function notifyChannelReady(channel: NotifyChannel): boolean {
  const s = settings.value
  switch (channel) {
    case 'feishu':
      return Boolean(s.feishu_webhook.trim())
    case 'wecom':
      return Boolean(s.wecom_webhook.trim())
    case 'wecom_app':
      return Boolean(s.wecom_app_corp_id.trim() && s.wecom_app_corp_secret.trim() && s.wecom_app_agent_id.trim())
    case 'webhook':
      return Boolean(s.webhook_url.trim())
    default:
      return Boolean(s.tg_bot_token.trim() && s.tg_chat_id.trim())
  }
}

// 与后端 notify.Config.Enabled 一致：满什么条件才算「已配置、会参与真实告警」
export function notifyChannelConfigured(channel: NotifyChannel): boolean {
  return notifyChannelReady(channel)
}

// 已接入的通道数（告警中心 KPI 与系统信息面板都用）
export const notifyConfiguredCount = computed(
  () => (['feishu', 'wecom', 'wecom_app', 'webhook', 'telegram'] as NotifyChannel[]).filter(c => notifyChannelReady(c)).length
)
export const notifyChannelTotal = 5

export async function testNotify(channel: NotifyChannel) {
  if (notifyTesting.value) return
  notifyTesting.value = channel
  try {
    const res = await api<{ ok: boolean; detail: string; channel_name?: string }>('/api/notify/test', {
      method: 'POST',
      body: JSON.stringify(notifyTestBody(channel))
    })
    const detail = res.detail || (res.ok ? '已送达' : '发送失败')
    notifyResults.value = {
      ...notifyResults.value,
      // 「发送测试」用的是输入框里的即时值；未保存就提醒一下，避免刷新后配好的值“不见了”
      [channel]: {
        ok: res.ok,
        detail: res.ok && settingsDirty.value ? detail + '（当前输入尚未保存，真实告警仍用已保存的配置）' : detail
      }
    }
  } catch (e: any) {
    notifyResults.value = { ...notifyResults.value, [channel]: { ok: false, detail: e?.message || '测试请求失败' } }
  } finally {
    notifyTesting.value = ''
  }
}

export async function addUser() {
  if (!newUser.value.username.trim() || newUser.value.password.length < 6) {
    toast('用户名不能为空且密码至少 6 位', 'error')
    return
  }
  try {
    await api('/api/users', { method: 'POST', body: JSON.stringify(newUser.value) })
    newUser.value = { username: '', password: '', role: 'viewer' }
    await fetchUsers()
    toast('团队成员已添加（默认可见全部分组）')
  } catch (e: any) {
    toast(e?.message || '添加成员失败', 'error')
  }
}

export async function deleteUser(u: User) {
  const ok = await askConfirm({
    title: '删除团队成员',
    message: `确认删除成员「${u.username}」？其已登录会话将立即失效。`,
    confirmText: '确认删除',
    danger: true
  })
  if (!ok) return
  try {
    await api(`/api/users/${u.id}`, { method: 'DELETE' })
    await fetchUsers()
    toast('成员已删除')
  } catch (e: any) {
    toast(e?.message || '删除成员失败', 'error')
  }
}

/* ------------------------------ 账号与成员权限 ------------------------------ */

// 当前登录账号是否处于“按分组”受限模式（看板提示用）
export const restrictedViewer = computed(
  () => !!user.value && user.value.role !== 'admin' && !user.value.allow_all_groups
)

export const profileForm = ref({ username: '', old_password: '', new_password: '', confirm_password: '' })
export const profileErr = ref('')
export const savingProfile = ref(false)

export const pwModalUser = ref<User | null>(null)
export const pwForm = ref({ password: '', confirm: '' })
export const pwErr = ref('')
export const savingPw = ref(false)

// 右上角账号菜单唤起的「账号设置 / 修改密码」弹窗
export const accountModal = ref(false)

export function resetProfileForm() {
  profileForm.value = { username: user.value?.username || '', old_password: '', new_password: '', confirm_password: '' }
  profileErr.value = ''
}

export function openAccountModal() {
  resetProfileForm()
  accountModal.value = true
}

export function closeAccountModal() {
  accountModal.value = false
  resetProfileForm()
}

export async function saveProfile() {
  profileErr.value = ''
  const f = profileForm.value
  const name = f.username.trim()
  if (!name) {
    profileErr.value = '用户名不能为空'
    return
  }
  if (f.new_password && f.new_password.length < 6) {
    profileErr.value = '新密码至少 6 位'
    return
  }
  if (f.new_password && f.new_password !== f.confirm_password) {
    profileErr.value = '两次输入的新密码不一致'
    return
  }
  if (f.new_password && !f.old_password) {
    profileErr.value = '修改密码请输入原密码'
    return
  }
  const nameChanged = name !== (user.value?.username || '')
  if (!nameChanged && !f.new_password) {
    profileErr.value = '没有需要保存的修改'
    return
  }
  savingProfile.value = true
  try {
    const res = await api<{ user: User; updated?: Record<string, boolean> }>('/api/users/me', {
      method: 'PUT',
      body: JSON.stringify({ username: name, old_password: f.old_password, new_password: f.new_password })
    })
    user.value = res.user
    profileForm.value = { username: res.user.username, old_password: '', new_password: '', confirm_password: '' }
    accountModal.value = false
    toast(res.updated?.password ? '密码已更新，当前登录仍有效' : '用户名已更新')
  } catch (e: any) {
    profileErr.value = e?.message || '保存失败'
  } finally {
    savingProfile.value = false
  }
}

export function openPwModal(u: User) {
  pwModalUser.value = u
  pwForm.value = { password: '', confirm: '' }
  pwErr.value = ''
}

export async function saveUserPassword() {
  const u = pwModalUser.value
  if (!u) return
  pwErr.value = ''
  if (pwForm.value.password.length < 6) {
    pwErr.value = '新密码至少 6 位'
    return
  }
  if (pwForm.value.password !== pwForm.value.confirm) {
    pwErr.value = '两次输入的密码不一致'
    return
  }
  savingPw.value = true
  try {
    await api(`/api/users/${u.id}`, { method: 'PUT', body: JSON.stringify({ password: pwForm.value.password }) })
    const self = u.id === user.value?.id
    pwModalUser.value = null
    await fetchUsers()
    toast(self ? '密码已更新' : `已重置「${u.username}」的密码，其已登录会话已失效`)
  } catch (e: any) {
    pwErr.value = e?.message || '重置密码失败'
  } finally {
    savingPw.value = false
  }
}

function patchUser(u: User) {
  const idx = users.value.findIndex(x => x.id === u.id)
  if (idx >= 0) users.value[idx] = u
  if (user.value?.id === u.id) user.value = u
}

export async function setUserRole(u: User, role: 'admin' | 'viewer') {
  if (u.role === role) return
  try {
    const res = await api<{ user: User }>(`/api/users/${u.id}`, { method: 'PUT', body: JSON.stringify({ role }) })
    patchUser(res.user)
    toast(`「${u.username}」角色已改为 ${role === 'admin' ? '管理员' : '只读'}`)
  } catch (e: any) {
    toast(e?.message || '角色切换失败', 'error')
  }
}

export async function setUserAllowAll(u: User, allowAll: boolean) {
  try {
    const res = await api<{ user: User }>(`/api/users/${u.id}`, {
      method: 'PUT',
      body: JSON.stringify({ allow_all_groups: allowAll, allowed_groups: allowAll ? [] : u.allowed_groups || [] })
    })
    patchUser(res.user)
    toast(allowAll ? `「${u.username}」可见全部节点` : `「${u.username}」改为按分组授权`)
  } catch (e: any) {
    toast(e?.message || '权限保存失败', 'error')
  }
}

export async function toggleUserGroup(u: User, group: string) {
  const cur = new Set(u.allowed_groups || [])
  if (cur.has(group)) cur.delete(group)
  else cur.add(group)
  try {
    const res = await api<{ user: User }>(`/api/users/${u.id}`, {
      method: 'PUT',
      body: JSON.stringify({ allow_all_groups: false, allowed_groups: Array.from(cur) })
    })
    patchUser(res.user)
  } catch (e: any) {
    toast(e?.message || '分组授权保存失败', 'error')
  }
}

/* ------------------------------ 节点增删改 & 弹窗 ------------------------------ */

export const showAddModal = ref(false)
export const addNodeForm = ref({ name: '', group_name: '海外' })
export const createdCmd = ref('')

export const showEditModal = ref(false)
export const editNodeForm = ref({ id: 0, name: '', group_name: '', probe_enabled: false })
export const editErr = ref('')
export const savingNode = ref(false)

export const cmdModalNode = ref<NodeSnapshot | null>(null)

export function openAddModal() {
  createdCmd.value = ''
  addNodeForm.value.name = ''
  showAddModal.value = true
}

export async function createNode() {
  if (!addNodeForm.value.name.trim()) return
  const res = await api<{ install_command: string }>('/api/nodes', {
    method: 'POST',
    body: JSON.stringify(addNodeForm.value)
  })
  createdCmd.value = res.install_command
  await fetchNodes()
  toast('节点创建成功，请复制命令安装 Agent')
}

export async function copyCmd() {
  if (!createdCmd.value) return
  const ok = await copyToClipboard(createdCmd.value)
  toast(ok ? '安装命令已复制到剪贴板' : '复制失败，请手动选中命令后按 Ctrl+C', ok ? 'success' : 'error')
}

export function openEditNode(n: NodeSnapshot) {
  editErr.value = ''
  editNodeForm.value = {
    id: n.id,
    name: n.name,
    group_name: n.group_name || '默认',
    probe_enabled: !!n.probe_enabled
  }
  showEditModal.value = true
}

export async function saveEditNode() {
  const name = editNodeForm.value.name.trim()
  if (!name) {
    editErr.value = '节点名称不能为空'
    return
  }
  editErr.value = ''
  savingNode.value = true
  try {
    await api(`/api/nodes/${editNodeForm.value.id}`, {
      method: 'PUT',
      body: JSON.stringify({
        name,
        group_name: editNodeForm.value.group_name.trim() || '默认',
        probe_enabled: editNodeForm.value.probe_enabled
      })
    })
    showEditModal.value = false
    await fetchNodes()
    if (selectedNodeId.value === editNodeForm.value.id) {
      fetchPingHistory(true).catch(() => {})
    }
    toast('节点信息已更新')
  } catch (e: any) {
    editErr.value = e.message || '保存失败'
  } finally {
    savingNode.value = false
  }
}

export async function reorderNodes(ids: number[]) {
  if (!ids.length) return
  const prev = nodes.value.slice()
  const byId = new Map(prev.map(n => [n.id, n]))
  const next: NodeSnapshot[] = []
  const seen = new Set<number>()
  for (const id of ids) {
    const item = byId.get(id)
    if (item && !seen.has(id)) {
      seen.add(id)
      next.push(item)
    }
  }
  for (const item of prev) {
    if (!seen.has(item.id)) next.push(item)
  }
  // 乐观更新，拖拽松手立即生效，无需等服务端返回
  nodes.value = next.map((n, i) => ({ ...n, sort_order: i + 1 }))
  try {
    await api('/api/nodes/reorder', {
      method: 'PUT',
      body: JSON.stringify({ ids: next.map(n => n.id) })
    })
    toast('节点顺序已保存')
  } catch (e: any) {
    nodes.value = prev
    await fetchNodes().catch(() => {})
    toast(e?.message || '保存排序失败', 'error')
  }
}

/** 删除节点，返回是否删除的是当前正在查看的节点 */
export async function deleteNode(n: NodeSnapshot) {
  const ok = await askConfirm({
    title: '删除节点',
    message: `确认删除节点「${n.name}」及其所有历史监控数据？此操作不可撤销。`,
    confirmText: '确认删除',
    danger: true
  })
  if (!ok) return false
  const wasSelected = selectedNodeId.value === n.id
  await api(`/api/nodes/${n.id}`, { method: 'DELETE' })
  if (wasSelected) {
    selectedNodeId.value = null
    resetHistoryCache()
  }
  await fetchNodes()
  toast('节点已删除')
  return wasSelected
}

export async function openNodeCmd(n: NodeSnapshot) {
  if (isAdmin.value && !n.token) {
    await fetchNodes()
    cmdModalNode.value = nodes.value.find(item => item.id === n.id) || n
    return
  }
  cmdModalNode.value = n
}

/* --------------------------------- 会话流程 -------------------------------- */

function connectWS() {
  ws?.close()
  ws = new WebSocket(wsURL('/api/ws'))
  ws.onopen = () => { wsConnected.value = true }
  ws.onmessage = ev => {
    try {
      const msg = JSON.parse(ev.data)
      if (msg.type === 'nodes' && Array.isArray(msg.nodes)) {
        const tokenById = new Map<number, string>()
        nodes.value.forEach(n => {
          if (n.token) tokenById.set(n.id, n.token)
        })
        nodes.value = (msg.nodes as NodeSnapshot[]).map(n => ({
          ...n,
          token: n.token || tokenById.get(n.id)
        }))
        recordSparklines(nodes.value)
      }
    } catch {}
  }
  ws.onclose = () => {
    wsConnected.value = false
    if (user.value) window.setTimeout(connectWS, 3000)
  }
}

export function closeWS() {
  ws?.close()
  ws = null
}

export async function bootstrap() {
  await Promise.all([fetchNodes(), fetchSettings(), fetchAlerts(), fetchAgentRelease()])
  if (isAdmin.value) await fetchUsers()
  connectWS()
}

export async function checkAuth() {
  try {
    const res = await api<{ user: User }>('/api/auth/me')
    user.value = res.user
    await bootstrap()
  } catch {
    user.value = null
  } finally {
    checkingAuth.value = false
  }
}

export async function doLogin() {
  loginErr.value = ''
  try {
    const res = await api<{ user: User }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify(loginForm.value)
    })
    user.value = res.user
    await bootstrap()
  } catch (e: any) {
    loginErr.value = e.message || '登录失败'
  }
}

export async function doLogout() {
  await api('/api/auth/logout', { method: 'POST' }).catch(() => {})
  closeWS()
  user.value = null
  nodes.value = []
  cpuSparklines.value = {}
  selectedNodeId.value = null
  resetHistoryCache()
}
