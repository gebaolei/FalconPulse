<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocationQueryRaw } from 'vue-router'
import HistoryChart from '../components/HistoryChart.vue'
import { formatBytesPerSec, formatBytesTotal, formatUptime } from '../api'
import { absoluteAppURL } from '../base'
import {
  agentVersionMeta,
  barColor,
  diskPalette,
  fmtLoss,
  fmtRTT,
  getDisks,
  isLocalNode,
  lossTextClass,
  nodeDeployCmd,
  probeColor,
  statusMeta,
  supportsProbe
} from '../display'
import {
  agentRelease,
  availableDiskMounts,
  copyText,
  deleteNode,
  diskChartSeries,
  fetchHistory,
  fetchNodes,
  fetchPingHistory,
  hasHiddenDiskMount,
  hiddenDiskMounts,
  historyLoadedFor,
  historyLoading,
  historyPoints,
  historyRange,
  historySource,
  isAdmin,
  isUpgrading,
  nodes,
  openEditNode,
  openNodeCmd,
  pingHistoryEnabled,
  pingHistoryLoading,
  pingHistoryPoints,
  pingHistorySource,
  pingHistoryTargets,
  resetHistoryCache,
  restrictedViewer,
  selectedNode,
  selectedNodeId,
  setHiddenDiskMounts,
  toast,
  upgradeNode,
  type HistoryRange
} from '../store'

const route = useRoute()
const router = useRouter()

const goBoard = () => router.replace('/nodes')

// 内置自监控节点自己的升级命令不适用，展示通用安装入口
const installScriptURL = absoluteAppURL('/install.sh')

// 当前节点的 Agent 版本状态（落后时带可升级提示，后续升级按钮也读这个）
const ver = computed(() => (selectedNode.value ? agentVersionMeta(selectedNode.value, agentRelease.value) : null))

// 手动升级入口：管理员 + 在线 + 版本落后（或同版本但服务器上有新构建）且有对应架构二进制
const canUpgrade = computed(
  () =>
    !!selectedNode.value &&
    isAdmin.value &&
    selectedNode.value.status === 'online' &&
    !!ver.value?.upgradeable &&
    !isUpgrading(selectedNode.value.id)
)

// 同版本重刷时不要写成“升级到 v0.5.0”，否则看起来像没生效
const upgradeLabel = computed(() => {
  const rel = agentRelease.value
  const cur = (selectedNode.value?.host?.agent_version || '').trim()
  if (rel && cur && cur === rel.version) return '重刷新构建'
  return rel ? `升级到 v${rel.version}` : '升级'
})

// Agent 安装 / 升级命令卡片默认折叠，避免长命令喧宾夺主
const showDeployCmd = ref(false)

/** 删除当前节点；若删除的是正在查看的节点则回到看板 */
async function removeNode() {
  const n = selectedNode.value
  if (!n) return
  const deleted = await deleteNode(n)
  if (deleted) goBoard()
}

function currentId() {
  return Number(route.params.id)
}

/* ------------------ 时间范围与挂载点显隐写入 URL Query ------------------ */

function pushQuery() {
  const q: LocationQueryRaw = {}
  if (historyRange.value !== '24h') q.range = historyRange.value
  const all = availableDiskMounts.value
  const visible = all.filter(m => !hiddenDiskMounts.value[m])
  if (all.length && visible.length !== all.length) q.mounts = visible.join(',')
  router.replace({ query: q }).catch(() => {})
}

async function setRange(r: HistoryRange) {
  if (historyRange.value === r) return
  historyRange.value = r
  pushQuery()
  await Promise.all([fetchHistory(), fetchPingHistory()])
}

function refreshAllHistory() {
  fetchHistory(false)
  fetchPingHistory(false)
}

/* --------------------- 三网延迟与丢包时间轴对齐与统计 --------------------- */

const probeTargets = computed(() => pingHistoryTargets.value)

/** 按采样桶对齐多目标时间戳（30s 原始视图按 60s 桶，5m 聚合视图按 300s 桶），让多条曲线共用 X 轴 */
const pingAligned = computed(() => {
  const bucketSec = pingHistorySource.value === '5m' ? 300 : 60
  const tsSet = new Set<number>()
  const cell = new Map<string, { rtt: number | null; loss: number }>()
  for (const p of pingHistoryPoints.value) {
    const b = Math.floor(p.ts / bucketSec) * bucketSec
    tsSet.add(b)
    cell.set(`${p.target_id}:${b}`, {
      rtt: typeof p.rtt_avg_ms === 'number' ? p.rtt_avg_ms : null,
      loss: p.loss_pct
    })
  }
  const timestamps = Array.from(tsSet).sort((a, b) => a - b)
  const rttSeries = probeTargets.value.map((t, idx) => ({
    name: t.name,
    color: probeColor(idx),
    data: timestamps.map(ts => cell.get(`${t.id}:${ts}`)?.rtt ?? null)
  }))
  const lossSeries = probeTargets.value.map((t, idx) => ({
    name: t.name,
    color: probeColor(idx),
    data: timestamps.map(ts => cell.get(`${t.id}:${ts}`)?.loss ?? null)
  }))
  return { timestamps, rttSeries, lossSeries }
})

/** 当前所选时间窗口内各目标汇总（最新延迟、加权均值、总丢包率） */
const pingSummaryCards = computed(() => {
  return probeTargets.value.map((t, idx) => {
    const rows = pingHistoryPoints.value.filter(p => p.target_id === t.id)
    let sent = 0
    let recv = 0
    let rttWeighted = 0
    let rttWeight = 0
    let lastRTT: number | null = null
    let lastTS = 0
    for (const r of rows) {
      sent += r.sent
      recv += r.recv
      if (typeof r.rtt_avg_ms === 'number' && r.recv > 0) {
        rttWeighted += r.rtt_avg_ms * r.recv
        rttWeight += r.recv
      }
      if (r.ts >= lastTS) {
        lastTS = r.ts
        lastRTT = typeof r.rtt_avg_ms === 'number' ? r.rtt_avg_ms : null
      }
    }
    const avgRTT = rttWeight > 0 ? rttWeighted / rttWeight : null
    const lossPct = sent > 0 ? ((sent - recv) / sent) * 100 : null
    // 看板摘要里自带的固定 24h 丢包率（若当前节点快照有值）
    const snapSum = selectedNode.value?.probe_targets?.find(x => x.target_id === t.id)
    return {
      id: t.id,
      name: t.name,
      type: t.type,
      color: probeColor(idx),
      lastRTT,
      avgRTT,
      lossPct,
      loss24hPct: snapSum?.loss_24h_pct ?? null
    }
  })
})

function toggleDiskMount(mount: string) {
  setHiddenDiskMounts({
    ...hiddenDiskMounts.value,
    [mount]: !hiddenDiskMounts.value[mount]
  })
  pushQuery()
}

function showAllDiskMounts() {
  setHiddenDiskMounts({})
  pushQuery()
}

/** URL 里的 mounts= 是「可见挂载点」快照，缺省表示全部可见 */
function applyMountsFromQuery() {
  const raw = route.query.mounts
  if (typeof raw !== 'string' || !raw) {
    setHiddenDiskMounts({})
    return
  }
  const visible = new Set(raw.split(',').filter(Boolean))
  const hidden: Record<string, boolean> = {}
  availableDiskMounts.value.forEach(m => {
    if (!visible.has(m)) hidden[m] = true
  })
  setHiddenDiskMounts(hidden)
}

async function loadNode() {
  const id = currentId()
  if (!Number.isFinite(id) || id <= 0) return goBoard()

  if (!nodesHas(id)) {
    await fetchNodes().catch(() => {})
    if (!nodesHas(id)) {
      // 受限账号看到的服务端已过滤节点，因此“不存在”也可能是分组未授权
      toast(restrictedViewer.value ? '该节点不存在，或属于你未授权的分组' : '节点不存在或已被删除')
      return goBoard()
    }
  }
  if (selectedNodeId.value !== id) {
    selectedNodeId.value = id
    resetHistoryCache()
  }
  const range = route.query.range
  if (typeof range === 'string' && ['1h', '6h', '24h', '7d', '30d', '90d'].includes(range)) {
    historyRange.value = range as HistoryRange
  }
  if (historyLoadedFor.value !== id) {
    await Promise.all([
      fetchHistory().catch(() => toast('历史数据加载失败')),
      fetchPingHistory().catch(() => {})
    ])
  }
  applyMountsFromQuery()
}

function nodesHas(id: number) {
  return nodes.value.some(n => n.id === id)
}

watch(() => [route.params.id, route.query.range], loadNode)
onMounted(loadNode)
</script>

<template>
  <!-- 节点数据尚未就绪 / 节点不存在时的占位 -->
  <section v-if="!selectedNode" class="glass-card rounded-2xl py-16 text-center text-xs font-mono" style="color: var(--text-muted);">
    <div class="flex items-center justify-center gap-2">
      <span class="h-2 w-2 animate-ping rounded-full bg-cyan-500"></span>
      正在加载节点数据...
    </div>
  </section>

  <section v-else class="space-y-6">
    
    <!-- 详情页头部栏 -->
    <div class="glass-card rounded-2xl p-5 space-y-4">
      <!-- 第一行：返回、节点身份标识 与 管理操作 -->
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex min-w-0 items-center gap-3">
          <button @click="goBoard" title="返回看板" class="glass-sub flex h-9 w-9 shrink-0 items-center justify-center rounded-xl transition hover:scale-105 active:scale-95" style="color: var(--text-main);">
            <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M10 19l-7-7m0 0l7-7m-7 7h18"/></svg>
          </button>
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <h2 class="truncate text-lg font-bold sm:text-xl" style="color: var(--text-main);">{{ selectedNode.name }}</h2>
              <span :class="statusMeta(selectedNode.status).badgeClass" class="inline-flex shrink-0 items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-semibold">
                <span :class="statusMeta(selectedNode.status).dotClass" class="h-1.5 w-1.5 rounded-full"></span>
                {{ statusMeta(selectedNode.status).label }}
              </span>
              <span class="glass-sub shrink-0 rounded-lg px-2 py-0.5 text-[11px] font-mono" style="color: var(--text-muted);">
                {{ selectedNode.group_name || '默认' }}
              </span>
              <span
                v-if="isLocalNode(selectedNode)"
                title="指标由 Server 进程内置采集，无需安装 falconpulse-agent"
                class="shrink-0 rounded-lg border border-cyan-500/25 bg-cyan-500/10 px-2 py-0.5 text-[11px] font-semibold text-cyan-600 dark:text-cyan-400"
              >
                内置自监控
              </span>
            </div>
          </div>
        </div>

        <div v-if="isAdmin" class="flex shrink-0 items-center gap-2">
          <button v-if="!isLocalNode(selectedNode)" @click="openNodeCmd(selectedNode)" class="glass-sub inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs font-semibold transition hover:border-cyan-500/50 hover:text-cyan-500" style="color: var(--text-secondary);">
            <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"/></svg>
            <span>安装 / 升级命令</span>
          </button>
          <button @click="openEditNode(selectedNode)" class="glass-sub inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs font-semibold transition hover:border-cyan-500/50 hover:text-cyan-500" style="color: var(--text-secondary);">
            <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15.232 5.232l3.536 3.536m-2.036-5.036a2.5 2.5 0 113.536 3.536L6.5 21.036H3v-3.572L16.732 3.732z"/></svg>
            <span>编辑节点</span>
          </button>
          <button @click="removeNode" class="inline-flex items-center gap-1.5 rounded-xl border border-rose-500/30 px-3 py-1.5 text-xs font-semibold text-rose-500 hover:bg-rose-500/10 transition">
            <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"/></svg>
            <span>删除节点</span>
          </button>
        </div>
      </div>

      <!-- 第二行：结构化主机信息 与 图表时间轴控制 -->
      <div class="flex flex-col gap-3 border-t pt-3.5 lg:flex-row lg:items-center lg:justify-between" style="border-color: var(--header-border);">
        <div class="tabular flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs font-mono" style="color: var(--text-muted);">
          <span v-if="selectedNode.host" class="inline-flex items-center gap-1.5">
            <span class="opacity-60">系统</span>
            <span class="font-medium" style="color: var(--text-secondary);">{{ selectedNode.host.platform || selectedNode.host.os }} ({{ selectedNode.host.arch }})</span>
          </span>
          <span v-if="selectedNode.host?.cpu_cores" class="inline-flex items-center gap-1.5" :title="selectedNode.host.cpu_model || ''">
            <span class="opacity-60">规格</span>
            <span class="font-medium" style="color: var(--text-secondary);">{{ selectedNode.host.cpu_cores }}C / {{ Math.round(selectedNode.host.mem_total_gb || 0) }}G</span>
          </span>
          <span v-if="selectedNode.host?.cpu_model" class="hidden xl:inline-flex items-center gap-1.5 max-w-[14rem] truncate" :title="selectedNode.host.cpu_model">
            <span class="opacity-60">CPU</span>
            <span class="truncate" style="color: var(--text-secondary);">{{ selectedNode.host.cpu_model }}</span>
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="opacity-60">内网</span>
            <span
              v-if="selectedNode.private_ip"
              @click="copyText(selectedNode.private_ip, '内网 IP 已复制')"
              class="cursor-copy font-medium hover:text-cyan-500 transition"
              title="点击复制内网 IP"
              style="color: var(--text-secondary);"
            >{{ selectedNode.private_ip }}</span>
            <span v-else class="font-medium" style="color: var(--text-secondary);">—</span>
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="opacity-60">公网</span>
            <span
              v-if="selectedNode.public_ip"
              @click="copyText(selectedNode.public_ip, '公网 IP 已复制')"
              class="cursor-copy font-semibold text-cyan-500 hover:underline transition"
              title="点击复制公网 IP"
            >{{ selectedNode.public_ip }}</span>
            <span v-else class="font-semibold text-cyan-500">—</span>
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="opacity-60">运行</span>
            <span class="font-medium" style="color: var(--text-secondary);">{{ formatUptime(selectedNode.metrics?.uptime_sec || 0) }}</span>
          </span>
          <span v-if="selectedNode.host?.kernel" class="inline-flex items-center gap-1.5">
            <span class="opacity-60">内核</span>
            <span style="color: var(--text-secondary);">{{ selectedNode.host.kernel }}</span>
          </span>
          <span class="inline-flex items-center gap-1.5" :title="ver?.reason">
            <span class="opacity-60">Agent</span>
            <span class="font-medium" :class="ver?.cls" :style="{ color: ver?.cls ? '' : 'var(--text-secondary)' }">{{ ver?.label || '—' }}</span>
            <span v-if="ver && selectedNode.host?.agent_build_time" class="opacity-50" v-text="selectedNode.host.agent_build_time"></span>
          </span>
        </div>

        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <!-- 手动升级：只有管理员点了才会下发指令，服务端不做任何自动升级 -->
          <button
            v-if="canUpgrade"
            @click="upgradeNode(selectedNode)"
            title="节点会自行下载、校验 sha256、替换二进制并重启（约 10 秒中断）；失败保留旧版本"
            class="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-xs font-semibold text-amber-600 transition hover:bg-amber-500/20 dark:text-amber-400"
          >
            {{ upgradeLabel }}
          </button>
          <span v-else-if="selectedNode && isUpgrading(selectedNode.id)" class="animate-pulse text-xs font-semibold text-amber-500">
            升级中…
          </span>
          <div class="glass-sub flex rounded-xl p-1 text-xs font-mono">
            <button v-for="r in (['1h', '6h', '24h', '7d', '30d', '90d'] as const)" :key="r" @click="setRange(r)" :class="historyRange === r ? 'bg-cyan-500 font-semibold text-white shadow' : 'text-slate-400 hover:text-cyan-500'" class="range-btn rounded-lg px-2.5 py-1 transition">
              {{ r }}
            </button>
          </div>
          <button
            @click="refreshAllHistory()"
            :disabled="historyLoading || pingHistoryLoading"
            title="重新拉取当前区间的历史数据"
            class="glass-sub flex h-7 w-7 items-center justify-center rounded-xl transition hover:border-cyan-500/50 hover:text-cyan-500"
            style="color: var(--text-muted);"
          >
            <svg class="h-3.5 w-3.5" :class="historyLoading || pingHistoryLoading ? 'animate-spin text-cyan-500' : ''" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15" />
            </svg>
          </button>
          <span class="glass-sub rounded-xl px-2.5 py-1 text-[11px] font-mono text-cyan-500 font-semibold">
            {{ historySource === '5m' ? '5m 聚合' : '30s 原始' }}
          </span>
        </div>
      </div>
    </div>

    <!-- 硬件指标 4 宫格 -->
    <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
      <div class="glass-card rounded-2xl p-4">
        <div class="flex items-center justify-between text-xs" style="color: var(--text-muted);">
          <span>实时 CPU 占用</span>
          <span v-if="selectedNode.host?.cpu_cores" class="font-mono text-[10px]">{{ selectedNode.host.cpu_cores }} 核</span>
        </div>
        <div class="tabular mt-1 flex items-baseline gap-2 font-mono">
          <span class="text-2xl font-bold" style="color: var(--text-main);">{{ (selectedNode.metrics?.cpu_pct || 0).toFixed(1) }}%</span>
          <span class="text-xs truncate" style="color: var(--text-faint);" :title="`Load 1/5/15: ${selectedNode.metrics?.load1?.toFixed(2) || '—'} / ${selectedNode.metrics?.load5?.toFixed(2) || '—'} / ${selectedNode.metrics?.load15?.toFixed(2) || '—'}`">
            L1: {{ selectedNode.metrics?.load1?.toFixed(2) || '—' }}
          </span>
        </div>
      </div>
      <div class="glass-card rounded-2xl p-4">
        <div class="flex items-center justify-between text-xs" style="color: var(--text-muted);">
          <span>实时内存占用</span>
          <span v-if="typeof selectedNode.metrics?.swap_pct === 'number'" class="font-mono text-[10px]" :class="(selectedNode.metrics.swap_pct || 0) > 50 ? 'text-amber-500' : ''">
            Swap: {{ selectedNode.metrics.swap_pct.toFixed(0) }}%
          </span>
        </div>
        <div class="tabular mt-1 flex items-baseline gap-2 font-mono">
          <span class="text-2xl font-bold" style="color: var(--text-main);">{{ (selectedNode.metrics?.mem_pct || 0).toFixed(1) }}%</span>
          <span class="text-xs" style="color: var(--text-faint);">{{ selectedNode.metrics?.mem_used_gb?.toFixed(1) || 0 }} / {{ selectedNode.host?.mem_total_gb?.toFixed(1) || 0 }} GB</span>
        </div>
      </div>
      <div class="glass-card rounded-2xl p-4">
        <div class="text-xs" style="color: var(--text-muted);">实时网络速率</div>
        <div class="tabular mt-1 flex items-baseline gap-3 font-mono">
          <span class="text-sm font-bold text-emerald-500">↑ {{ formatBytesPerSec(selectedNode.metrics?.net_up_bps || 0) }}</span>
          <span class="text-sm font-bold text-sky-500">↓ {{ formatBytesPerSec(selectedNode.metrics?.net_dn_bps || 0) }}</span>
        </div>
      </div>
      <div class="glass-card rounded-2xl p-4">
        <div class="text-xs" style="color: var(--text-muted);">累计网络流量</div>
        <div class="tabular mt-1 flex items-baseline gap-3 font-mono">
          <span class="text-sm" style="color: var(--text-secondary);">↑ {{ formatBytesTotal(selectedNode.metrics?.net_tx_tot || 0) }}</span>
          <span class="text-sm" style="color: var(--text-secondary);">↓ {{ formatBytesTotal(selectedNode.metrics?.net_rx_tot || 0) }}</span>
        </div>
      </div>
    </div>

    <!-- 多挂载点磁盘详情明细 -->
    <div class="glass-card rounded-2xl p-5 space-y-3">
      <div class="flex items-center justify-between text-xs font-mono">
        <div class="flex items-center gap-2">
          <h4 class="font-bold text-sm" style="color: var(--text-main);">多磁盘物理挂载点明细</h4>
          <span class="glass-sub rounded px-2 py-0.5" style="color: var(--text-muted);">共 {{ getDisks(selectedNode).length }} 块物理分区</span>
        </div>
        <span style="color: var(--text-muted);">多挂载实时探测</span>
      </div>

      <div v-if="getDisks(selectedNode).length" class="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
        <div v-for="d in getDisks(selectedNode)" :key="d.mount" class="glass-sub rounded-xl p-4 space-y-2">
          <div class="flex items-center justify-between font-mono">
            <div>
              <span class="font-bold text-sm" style="color: var(--text-main);">{{ d.mount }}</span>
              <span class="text-xs ml-2" style="color: var(--text-muted);">{{ d.device }} · {{ d.fs_type }}</span>
            </div>
            <span :class="d.pct >= 85 ? 'text-rose-500' : 'text-cyan-500'" class="font-bold text-sm">{{ d.pct.toFixed(1) }}%</span>
          </div>
          <div class="h-2 w-full overflow-hidden rounded-full" style="background-color: var(--track-bg);">
            <div class="h-full rounded-full" :class="barColor(d.pct)" :style="{ width: d.pct + '%' }"></div>
          </div>
          <div class="flex justify-between text-xs font-mono" style="color: var(--text-muted);">
            <span>已用 {{ d.used_gb.toFixed(1) }} GB</span>
            <span>总量 {{ d.total_gb.toFixed(1) }} GB</span>
          </div>
        </div>
      </div>
      <div v-else class="text-xs font-mono" style="color: var(--text-muted);">暂无挂载点数据</div>
    </div>

    <!-- Agent 安装 / 升级命令（默认折叠，点标题展开；复制按钮常驻） -->
    <div v-if="isAdmin && !isLocalNode(selectedNode)" class="glass-card rounded-2xl p-5">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <button
          @click="showDeployCmd = !showDeployCmd"
          :title="showDeployCmd ? '收起完整命令' : '展开查看完整命令'"
          class="flex flex-wrap items-center gap-2 text-left"
        >
          <svg class="h-4 w-4 text-cyan-500" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"/></svg>
          <h4 class="font-bold text-sm" style="color: var(--text-main);">Agent 安装 / 一键升级命令</h4>
          <span class="glass-sub rounded px-2 py-0.5 text-[11px] font-mono text-cyan-500">原地平滑升级并重启</span>
          <svg
            class="h-3.5 w-3.5 transition-transform duration-200"
            :class="showDeployCmd ? 'rotate-180' : ''"
            style="color: var(--text-muted);"
            fill="none" viewBox="0 0 24 24" stroke="currentColor"
          ><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7"/></svg>
        </button>
        <button @click="copyText(nodeDeployCmd(selectedNode), '安装 / 升级命令已复制')" class="rounded-xl bg-cyan-500 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-cyan-400 transition">
          复制命令
        </button>
      </div>
      <div v-if="showDeployCmd" class="glass-sub mt-3 rounded-xl px-4 py-3 font-mono text-xs text-cyan-600 dark:text-cyan-300 break-all select-all">
        {{ nodeDeployCmd(selectedNode) }}
      </div>
    </div>

    <!-- 本机自监控节点没有独立 Agent：说明为何看不到安装 / 升级命令（默认折叠） -->
    <div v-else-if="isLocalNode(selectedNode)" class="glass-card rounded-2xl p-5">
      <button
        @click="showDeployCmd = !showDeployCmd"
        :title="showDeployCmd ? '收起说明' : '展开查看说明'"
        class="flex flex-wrap items-center gap-2 text-left"
      >
        <svg class="h-4 w-4 text-cyan-500" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"/></svg>
        <h4 class="font-bold text-sm" style="color: var(--text-main);">本节点无需安装 / 升级 Agent</h4>
        <span class="glass-sub rounded px-2 py-0.5 text-[11px] font-mono text-cyan-500">内置自监控</span>
        <svg
          class="h-3.5 w-3.5 transition-transform duration-200"
          :class="showDeployCmd ? 'rotate-180' : ''"
          style="color: var(--text-muted);"
          fill="none" viewBox="0 0 24 24" stroke="currentColor"
        ><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7"/></svg>
      </button>
      <div v-if="showDeployCmd" class="mt-3 space-y-3">
        <p class="text-[11px] leading-relaxed" style="color: var(--text-muted);">
          「{{ selectedNode.name }}」是 Server 进程内置的本机自监控节点（Token <code class="font-mono">fp_local_self</code>），指标由 Server 直接采集，不运行 <code class="font-mono">falconpulse-agent</code> 守护进程，因此没有属于它的安装 / 升级命令。需要升级其他节点或新增节点时，可用下面这条命令（Token 换成对应节点）：
        </p>
        <div class="glass-sub rounded-xl px-4 py-3 font-mono text-xs text-cyan-600 dark:text-cyan-300 break-all select-all">
          curl -fsSL {{ installScriptURL }} | sudo bash -s -- &lt;NODE_TOKEN&gt;
        </div>
      </div>
    </div>

    <!-- 4 组历史曲线图表（已支持多图十字准星联动与自适应速率） -->
    <div class="grid grid-cols-1 gap-6 lg:grid-cols-2">
      <HistoryChart
        title="CPU & 内存使用率趋势 (%)"
        connect-group="fp-node-detail"
        :loading="historyLoading"
        :timestamps="historyPoints.map(p => p.ts)"
        :series="[
          { name: 'CPU', color: '#38bdf8', data: historyPoints.map(p => p.cpu_pct) },
          { name: '内存', color: '#a855f7', data: historyPoints.map(p => p.mem_pct) }
        ]"
        unit="%"
        :max-y="100"
      />
      <HistoryChart
        title="网络吞吐走势"
        connect-group="fp-node-detail"
        :loading="historyLoading"
        :auto-bytes="true"
        :timestamps="historyPoints.map(p => p.ts)"
        :series="[
          { name: '上传', color: '#10b981', data: historyPoints.map(p => p.net_up_bps) },
          { name: '下载', color: '#0284c7', data: historyPoints.map(p => p.net_dn_bps) }
        ]"
      />
      <HistoryChart
        title="各挂载点磁盘使用率趋势 (%)"
        connect-group="fp-node-detail"
        :loading="historyLoading"
        :timestamps="historyPoints.map(p => p.ts)"
        :series="diskChartSeries"
        unit="%"
        :max-y="100"
      >
        <template v-if="availableDiskMounts.length" #header-extra>
          <div class="flex flex-wrap items-center gap-1.5">
            <button
              v-for="(mount, idx) in availableDiskMounts"
              :key="mount"
              @click="toggleDiskMount(mount)"
              :class="!hiddenDiskMounts[mount] ? 'border-cyan-500/40 bg-cyan-500/10 font-semibold' : 'opacity-45'"
              class="glass-sub inline-flex items-center gap-1.5 rounded-lg border px-2 py-0.5 font-mono text-[11px] transition hover:opacity-100"
              :style="{
                borderColor: !hiddenDiskMounts[mount] ? '' : 'var(--sub-glass-border)',
                color: !hiddenDiskMounts[mount] ? 'var(--text-main)' : 'var(--text-muted)'
              }"
              :title="!hiddenDiskMounts[mount] ? `点击隐藏 ${mount}` : `点击显示 ${mount}`"
            >
              <span
                class="h-2 w-2 rounded-full"
                :style="{ backgroundColor: diskPalette[idx % diskPalette.length] }"
              ></span>
              <span>{{ mount }}</span>
            </button>
            <button
              v-if="hasHiddenDiskMount"
              @click="showAllDiskMounts"
              class="rounded-lg px-2 py-0.5 text-[11px] font-medium text-cyan-500 hover:underline"
            >
              全选
            </button>
          </div>
        </template>
      </HistoryChart>
      <HistoryChart
        title="系统平均负载趋势 (Load 1)"
        connect-group="fp-node-detail"
        :loading="historyLoading"
        :timestamps="historyPoints.map(p => p.ts)"
        :series="[
          { name: 'Load 1', color: '#ec4899', data: historyPoints.map(p => p.load1) }
        ]"
        unit=""
      />
    </div>

    <!-- 三网延迟与丢包监控 -->
    <div class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <h4 class="font-bold text-sm" style="color: var(--text-main);">三网延迟与丢包</h4>
          <span class="glass-sub rounded px-2 py-0.5 font-mono text-[10px]" style="color: var(--text-muted);">
            {{ pingHistoryEnabled || selectedNode.probe_enabled ? (pingHistorySource === '5m' ? '5m 聚合' : '原始采样') : '未开启' }}
          </span>
        </div>
        <button
          v-if="isAdmin"
          @click="openEditNode(selectedNode)"
          class="glass-sub rounded-lg px-2.5 py-1 text-[11px] font-medium transition hover:border-cyan-500/50 hover:text-cyan-500"
          style="color: var(--text-secondary);"
        >
          {{ selectedNode.probe_enabled ? '探测开关' : '开启探测' }}
        </button>
      </div>

      <div v-if="!selectedNode.probe_enabled && !pingHistoryPoints.length" class="glass-card rounded-2xl p-5 text-xs" style="color: var(--text-muted);">
        该节点尚未开启三网探测。
        <button v-if="isAdmin" @click="openEditNode(selectedNode)" class="ml-1 font-semibold text-cyan-500 hover:underline">点击开启</button>
        <span v-else>请联系管理员在节点设置中开启。</span>
      </div>

      <template v-else>
        <div v-if="selectedNode.probe_enabled && !supportsProbe(selectedNode)" class="glass-card rounded-2xl border border-amber-500/30 bg-amber-500/5 p-4 text-xs text-amber-600 dark:text-amber-400">
          该节点已开启三网探测，但当前 Agent 协议版本较旧（需 v3+）。请先升级 Agent 后即可自动开始采集。
        </div>

        <div v-if="pingSummaryCards.length" class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <div v-for="card in pingSummaryCards" :key="card.id" class="glass-card rounded-2xl p-4 space-y-1.5">
            <div class="flex items-center justify-between text-xs">
              <span class="flex items-center gap-1.5 font-semibold" style="color: var(--text-main);">
                <span class="h-2 w-2 rounded-full" :style="{ backgroundColor: card.color }"></span>
                {{ card.name }}
              </span>
              <span class="glass-sub rounded px-1.5 py-0.5 font-mono text-[10px] uppercase" style="color: var(--text-muted);">{{ card.type }}</span>
            </div>
            <div class="tabular flex items-baseline justify-between font-mono">
              <span class="text-xl font-bold" style="color: var(--text-main);">{{ fmtRTT(card.lastRTT) }}</span>
              <span class="text-xs" :class="lossTextClass(card.lossPct)">
                {{ historyRange }} 丢包 {{ fmtLoss(card.lossPct) }}
              </span>
            </div>
            <div class="tabular flex items-center justify-between text-[11px] font-mono" style="color: var(--text-muted);">
              <span>区间均值 {{ fmtRTT(card.avgRTT) }}</span>
              <span>24h 丢包 <b :class="lossTextClass(card.loss24hPct)">{{ fmtLoss(card.loss24hPct) }}</b></span>
            </div>
          </div>
        </div>

        <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <HistoryChart
            title="三网延迟趋势 (ms)"
            connect-group="fp-node-detail"
            :loading="pingHistoryLoading"
            :timestamps="pingAligned.timestamps"
            :series="pingAligned.rttSeries"
            unit="ms"
          />
          <HistoryChart
            title="三网丢包率趋势 (%)"
            connect-group="fp-node-detail"
            :loading="pingHistoryLoading"
            :timestamps="pingAligned.timestamps"
            :series="pingAligned.lossSeries"
            unit="%"
            :max-y="100"
          />
        </div>
      </template>
    </div>
  </section>
</template>
