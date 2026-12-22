<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocationQueryRaw } from 'vue-router'
import { formatBytesPerSec, formatUptime } from '../api'
import {
  MAX_CARD_DISKS,
  agentVersionMeta,
  barColor,
  barGradient,
  expandedDisks,
  fmtLoss,
  fmtRTT,
  getDisks,
  isLocalNode,
  lossTextClass,
  maxDisk,
  probeColor,
  relTime,
  rttSparklinePath,
  sparklinePath,
  statusMeta,
  supportsProbe,
  toggleDisks,
  visibleDisks,
  type AgentVersionMeta
} from '../display'
import {
  agentRelease,
  copyText,
  cpuSparklines,
  fetchNodes,
  groups,
  isAdmin,
  isUpgrading,
  nodes,
  openEditNode,
  openNodeCmd,
  activeIssueCount,
  reorderNodes,
  restrictedViewer,
  summary,
  upgradeAllNodes,
  upgradeNode,
  upgradeableCount,
  upgradingAll,
  user
} from '../store'
import type { NodeSnapshot } from '../types'

const route = useRoute()
const router = useRouter()

const layout = ref<'grid' | 'table'>('grid')
const filterGroup = ref('all')
const search = ref('')
const sortBy = ref<'default' | 'cpu' | 'mem' | 'disk' | 'net' | 'status'>('default')

const groupCounts = computed(() => {
  const map: Record<string, number> = {}
  nodes.value.forEach(n => {
    const g = n.group_name || '默认'
    map[g] = (map[g] || 0) + 1
  })
  return map
})

const filteredNodes = computed(() => {
  const q = search.value.trim().toLowerCase()
  const list = nodes.value.filter(n => {
    if (filterGroup.value === 'issue' && n.status === 'online') return false
    if (filterGroup.value === 'online' && n.status !== 'online') return false
    if (filterGroup.value !== 'all' && filterGroup.value !== 'issue' && filterGroup.value !== 'online' && (n.group_name || '默认') !== filterGroup.value) return false
    if (q) {
      const hay = `${n.name} ${n.private_ip} ${n.public_ip} ${n.host?.hostname || ''}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })

  // 排序
  if (sortBy.value === 'cpu') {
    return list.slice().sort((a, b) => (b.metrics?.cpu_pct || 0) - (a.metrics?.cpu_pct || 0))
  }
  if (sortBy.value === 'mem') {
    return list.slice().sort((a, b) => (b.metrics?.mem_pct || 0) - (a.metrics?.mem_pct || 0))
  }
  if (sortBy.value === 'disk') {
    return list.slice().sort((a, b) => maxDisk(b).pct - maxDisk(a).pct)
  }
  if (sortBy.value === 'net') {
    return list.slice().sort((a, b) => {
      const netA = (a.metrics?.net_up_bps || 0) + (a.metrics?.net_dn_bps || 0)
      const netB = (b.metrics?.net_up_bps || 0) + (b.metrics?.net_dn_bps || 0)
      return netB - netA
    })
  }
  if (sortBy.value === 'status') {
    const weight: Record<string, number> = { offline: 3, unstable: 2, online: 1 }
    return list.slice().sort((a, b) => (weight[b.status] || 0) - (weight[a.status] || 0))
  }
  return list
})

// Agent 版本徽章：预先按节点算一次，卡片 / 表格 / 升级按钮共用
const versionMeta = computed<Record<number, AgentVersionMeta>>(() => {
  const map: Record<number, AgentVersionMeta> = {}
  nodes.value.forEach(n => {
    const meta = agentVersionMeta(n, agentRelease.value)
    if (isLocalNode(n)) {
      meta.reason = `Server 进程内置采集，版本 v${meta.version || '?'}（不需安装 / 升级 Agent）`
      meta.upgradeable = false
    }
    map[n.id] = meta
  })
  return map
})

// 升级按钮的出现条件：管理员 + 节点在线 + 版本落后且服务器上有对应架构的二进制
function canUpgrade(n: NodeSnapshot) {
  return isAdmin.value && n.status === 'online' && !!versionMeta.value[n.id]?.upgradeable && !isUpgrading(n.id)
}

// 仅管理员在「默认顺序」下可拖拽排序
const canDrag = computed(() => isAdmin.value && sortBy.value === 'default')
const draggingId = ref<number | null>(null)
const dragOverId = ref<number | null>(null)
let suppressClick = false

function onDragStart(n: NodeSnapshot, e: DragEvent) {
  if (!canDrag.value) {
    e.preventDefault()
    return
  }
  draggingId.value = n.id
  dragOverId.value = n.id
  suppressClick = true
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', String(n.id))
  }
}

function onDragOver(n: NodeSnapshot, e: DragEvent) {
  if (!canDrag.value || draggingId.value === null) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  if (dragOverId.value !== n.id) {
    dragOverId.value = n.id
  }
}

function onDragEnd() {
  draggingId.value = null
  dragOverId.value = null
  window.setTimeout(() => {
    suppressClick = false
  }, 120)
}

async function onDrop(target: NodeSnapshot, e: DragEvent) {
  e.preventDefault()
  const fromId = draggingId.value
  draggingId.value = null
  dragOverId.value = null
  window.setTimeout(() => {
    suppressClick = false
  }, 120)

  if (!canDrag.value || fromId === null || fromId === target.id) return

  // 先重排当前可见列表（兼容分组/搜索筛选态），再写回全量 nodes 对应槽位
  const visibleIds = filteredNodes.value.map(item => item.id)
  const fromIdx = visibleIds.indexOf(fromId)
  const toIdx = visibleIds.indexOf(target.id)
  if (fromIdx === -1 || toIdx === -1) return

  const reorderedVisible = visibleIds.slice()
  const [moved] = reorderedVisible.splice(fromIdx, 1)
  reorderedVisible.splice(toIdx, 0, moved)

  const visibleSet = new Set(visibleIds)
  let ptr = 0
  const fullIds = nodes.value.map(item => (visibleSet.has(item.id) ? reorderedVisible[ptr++] : item.id))
  await reorderNodes(fullIds)
}

function openDetail(n: NodeSnapshot) {
  if (suppressClick) return
  router.push(`/nodes/${n.id}`)
}

/* -------------------- 筛选条件与 URL Query 双向同步 -------------------- */

let applyingQuery = false

function applyQuery() {
  applyingQuery = true
  layout.value = route.query.layout === 'table' ? 'table' : 'grid'
  const g = route.query.group
  filterGroup.value = typeof g === 'string' && g ? g : 'all'
  const q = route.query.q
  search.value = typeof q === 'string' ? q : ''
  const s = route.query.sort
  sortBy.value = typeof s === 'string' && ['default', 'cpu', 'mem', 'disk', 'net', 'status'].includes(s)
    ? (s as any)
    : 'default'
  window.setTimeout(() => { applyingQuery = false })
}

function pushQuery() {
  if (applyingQuery) return
  const q: LocationQueryRaw = {}
  if (layout.value === 'table') q.layout = 'table'
  if (filterGroup.value !== 'all') q.group = filterGroup.value
  const keyword = search.value.trim()
  if (keyword) q.q = keyword
  if (sortBy.value !== 'default') q.sort = sortBy.value
  router.replace({ query: q }).catch(() => {})
}

watch([layout, filterGroup, search, sortBy], pushQuery)
watch(() => route.query, applyQuery)

onMounted(() => {
  applyQuery()
  if (!nodes.value.length) fetchNodes().catch(() => {})
})
</script>

<template>
<section class="space-y-6">
    
    <!-- 4 大 KPI 毛玻璃卡片 -->
    <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
      <!-- KPI 1 -->
      <div class="glass-card rounded-2xl p-5">
        <div class="flex items-center justify-between text-xs font-medium" style="color: var(--text-muted);">
          <span>节点拓扑总览</span>
          <span class="flex items-center gap-1 text-emerald-500 font-mono text-[11px] font-semibold">
            <span class="h-1.5 w-1.5 rounded-full bg-emerald-500"></span> {{ summary.healthPct }}% 健康
          </span>
        </div>
        <div class="mt-2 flex items-baseline gap-2">
          <span class="tabular font-mono text-3xl font-bold tracking-tight" style="color: var(--text-main);">{{ summary.total }}</span>
          <span class="text-xs" style="color: var(--text-faint);">台节点</span>
        </div>
        <div class="tabular mt-3 flex items-center gap-2 text-xs font-mono font-medium">
          <button @click="filterGroup = 'online'" class="hover:underline transition text-emerald-500" title="点击快筛在线节点">
            ● {{ summary.online }} 在线
          </button>
          <button v-if="summary.unstable" @click="filterGroup = 'issue'" class="hover:underline transition text-amber-500" title="点击快筛抖动节点">
            ▲ {{ summary.unstable }} 抖动
          </button>
          <button v-if="summary.offline" @click="filterGroup = 'issue'" class="hover:underline transition text-rose-500" title="点击快筛离线节点">
            ✕ {{ summary.offline }} 离线
          </button>
        </div>
        <div class="mt-3 flex h-1.5 w-full overflow-hidden rounded-full" style="background-color: var(--track-bg);">
          <div class="bg-emerald-500" :style="{ width: (summary.total ? (summary.online / summary.total) * 100 : 100) + '%' }"></div>
          <div class="bg-amber-400" :style="{ width: (summary.total ? (summary.unstable / summary.total) * 100 : 0) + '%' }"></div>
          <div class="bg-rose-500" :style="{ width: (summary.total ? (summary.offline / summary.total) * 100 : 0) + '%' }"></div>
        </div>
      </div>

      <!-- KPI 2 -->
      <div class="glass-card rounded-2xl p-5">
        <div class="flex items-center justify-between text-xs font-medium" style="color: var(--text-muted);">
          <span>在线算力均值</span>
          <span class="text-xs font-mono font-semibold text-cyan-500">CPU & RAM</span>
        </div>
        <div class="mt-2 flex items-baseline gap-3">
          <div class="flex items-baseline gap-1">
            <span class="text-xs font-mono" style="color: var(--text-faint);">CPU</span>
            <span class="tabular font-mono text-3xl font-bold" style="color: var(--text-main);">{{ summary.avgCpu }}</span>
            <span class="text-xs" style="color: var(--text-faint);">%</span>
          </div>
          <div class="flex items-baseline gap-1 border-l pl-3" style="border-color: var(--header-border);">
            <span class="text-xs font-mono" style="color: var(--text-faint);">MEM</span>
            <span class="tabular font-mono text-2xl font-bold" style="color: var(--text-secondary);">{{ summary.avgMem }}</span>
            <span class="text-xs" style="color: var(--text-faint);">%</span>
          </div>
        </div>
        <div class="mt-3 flex items-center justify-between text-xs" style="color: var(--text-muted);">
          <span>采样间隔: <b class="font-mono" style="color: var(--text-secondary);">2 秒实时</b></span>
          <span>Load1 均值: <b class="font-mono text-cyan-500 font-semibold">{{ summary.avgLoad }}</b></span>
        </div>
        <div class="mt-3 h-1.5 w-full overflow-hidden rounded-full" style="background-color: var(--track-bg);">
          <div class="h-full bg-gradient-to-r from-cyan-400 to-blue-500 rounded-full" :style="{ width: summary.avgCpu + '%' }"></div>
        </div>
      </div>

      <!-- KPI 3 -->
      <div class="glass-card rounded-2xl p-5">
        <div class="flex items-center justify-between text-xs font-medium" style="color: var(--text-muted);">
          <span>实时聚合网速</span>
          <span class="font-mono text-[11px] text-sky-500 font-semibold">● 差分计算</span>
        </div>
        <div class="tabular mt-2 flex flex-col gap-1">
          <div class="flex items-center justify-between font-mono">
            <span class="flex items-center gap-1 text-xs text-emerald-500 font-medium">
              <span>↑</span> 发送 (Tx)
            </span>
            <span class="text-lg font-bold" style="color: var(--text-main);">{{ formatBytesPerSec(summary.upSum) }}</span>
          </div>
          <div class="flex items-center justify-between font-mono">
            <span class="flex items-center gap-1 text-xs text-sky-500 font-medium">
              <span>↓</span> 接收 (Rx)
            </span>
            <span class="text-lg font-bold" style="color: var(--text-main);">{{ formatBytesPerSec(summary.dnSum) }}</span>
          </div>
        </div>
        <div class="mt-2 flex justify-between border-t pt-1.5 text-[11px] font-mono" style="border-color: var(--header-border); color: var(--text-muted);">
          <span>节点数: {{ summary.online }} 在线</span>
          <span>心跳周期: 10s</span>
        </div>
      </div>

      <!-- KPI 4：集群磁盘峰值与当前实时异常 -->
      <div class="glass-card rounded-2xl p-5">
        <div class="flex items-center justify-between text-xs font-medium" style="color: var(--text-muted);">
          <span>磁盘峰值与当前异常</span>
          <router-link to="/alerts" class="text-cyan-500 hover:underline font-mono text-[11px] font-semibold">告警中心 →</router-link>
        </div>
        <div class="mt-2 flex items-baseline justify-between">
          <div class="flex items-baseline gap-1.5">
            <span class="font-mono text-3xl font-bold" :class="summary.maxDiskPct >= 85 ? 'text-rose-500' : 'text-cyan-500'">{{ summary.maxDiskPct }}<span class="text-sm font-normal">%</span></span>
            <span class="text-xs max-w-[5rem] truncate" style="color: var(--text-muted);" :title="summary.maxDiskNode ? `最高分区所在节点: ${summary.maxDiskNode}` : ''">{{ summary.maxDiskNode || '磁盘峰值' }}</span>
          </div>
          <div class="text-right">
            <span
              class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-mono font-semibold"
              :class="activeIssueCount > 0 ? 'bg-rose-500/10 text-rose-500 border border-rose-500/20' : 'bg-emerald-500/10 text-emerald-500 border border-emerald-500/20'"
              title="统计当前离线/重连节点数 + 当前超出已启用规则阈值的指标数（实时变化）"
            >
              {{ activeIssueCount > 0 ? `${activeIssueCount} 项异常` : '运行正常' }}
            </span>
          </div>
        </div>
        <div class="mt-3 flex items-center justify-between text-xs font-mono" style="color: var(--text-muted);">
          <span>集群最高挂载盘</span>
          <span :class="summary.maxDiskPct >= 85 ? 'text-rose-500 font-semibold' : 'text-emerald-500 font-semibold'">{{ summary.maxDiskPct >= 85 ? '需扩容' : '空间充裕' }}</span>
        </div>
        <div class="mt-3 h-1.5 w-full overflow-hidden rounded-full" style="background-color: var(--track-bg);">
          <div class="h-full rounded-full transition-all duration-300" :class="barColor(summary.maxDiskPct)" :style="{ width: summary.maxDiskPct + '%' }"></div>
        </div>
      </div>
    </div>

    <!-- 受限账号的可见范围提示（服务端已按分组过滤） -->
    <div v-if="restrictedViewer" class="glass-card flex flex-wrap items-center gap-2 rounded-xl px-3.5 py-2.5 text-[11px]">
      <svg class="h-3.5 w-3.5 shrink-0 text-cyan-500" fill="none" viewBox="0 0 24 24" stroke="currentColor">
        <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 15v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2zm10-10V7a4 4 0 00-8 0v4h8z" />
      </svg>
      <span style="color: var(--text-secondary);">当前账号按分组授权，仅展示已授权分组：</span>
      <span v-for="g in user?.allowed_groups || []" :key="g" class="rounded-md px-1.5 py-0.5 font-mono text-[10px] text-cyan-500" style="background: rgba(6, 182, 212, 0.12);">{{ g }}</span>
      <span v-if="!(user?.allowed_groups || []).length" style="color: var(--text-faint);">（暂无授权分组）</span>
    </div>

    <!-- 筛选栏与视图切换 -->
    <div class="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
      <div class="flex flex-wrap items-center gap-1.5 text-xs">
        <button
          @click="filterGroup = 'all'"
          :class="filterGroup === 'all' ? 'border-cyan-500/30 bg-cyan-500/10 text-cyan-500 dark:text-cyan-400 font-semibold' : 'glass-sub'"
          class="rounded-xl border px-3 py-1.5 transition"
          :style="{
            borderColor: filterGroup === 'all' ? '' : 'var(--sub-glass-border)',
            color: filterGroup === 'all' ? '' : 'var(--text-secondary)'
          }"
        >
          全部节点 ({{ nodes.length }})
        </button>
        <button
          v-for="g in groups"
          :key="g"
          @click="filterGroup = g"
          :class="filterGroup === g ? 'border-cyan-500/30 bg-cyan-500/10 text-cyan-500 dark:text-cyan-400 font-semibold' : 'glass-sub'"
          class="rounded-xl border px-3 py-1.5 transition"
          :style="{
            borderColor: filterGroup === g ? '' : 'var(--sub-glass-border)',
            color: filterGroup === g ? '' : 'var(--text-secondary)'
          }"
        >
          {{ g }} ({{ groupCounts[g] || 0 }})
        </button>
        <button
          @click="filterGroup = 'issue'"
          :class="filterGroup === 'issue' ? 'border-rose-500/30 bg-rose-500/10 text-rose-500 font-semibold' : 'glass-sub'"
          class="rounded-xl border px-3 py-1.5 transition"
          :style="{
            borderColor: filterGroup === 'issue' ? '' : 'var(--sub-glass-border)',
            color: filterGroup === 'issue' ? '' : 'var(--text-secondary)'
          }"
        >
          ⚠️ 异常与抖动 ({{ summary.unstable + summary.offline }})
        </button>
      </div>

      <div class="flex flex-wrap items-center gap-2.5">
        <!-- 排序选择器 -->
        <div class="flex items-center gap-1 text-xs font-mono">
          <span class="hidden sm:inline" style="color: var(--text-faint);">排序:</span>
          <select
            v-model="sortBy"
            class="glass-sub rounded-xl px-2.5 py-1.5 text-xs font-mono outline-none focus:border-cyan-500"
            style="color: var(--text-main);"
          >
            <option value="default">默认顺序</option>
            <option value="cpu">按 CPU 降序</option>
            <option value="mem">按 内存 降序</option>
            <option value="disk">按 最高磁盘 降序</option>
            <option value="net">按 实时总网速 降序</option>
            <option value="status">异常状态优先</option>
          </select>
          <span
            v-if="canDrag && filteredNodes.length > 1"
            class="hidden lg:inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[10px]"
            style="color: var(--text-faint);"
            title="拖拽节点卡片或表格行可调整全局默认顺序"
          >
            ⋮⋮ 可拖拽排序
          </span>
        </div>

        <div class="relative w-full sm:w-52">
          <svg class="absolute left-3 top-2.5 h-3.5 w-3.5" style="color: var(--text-faint);" fill="none" viewBox="0 0 24 24" stroke="currentColor">
            <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z"/>
          </svg>
          <input v-model="search" type="text" placeholder="搜索节点、IP 或主机..." class="glass-sub w-full rounded-xl pl-8 pr-3 py-1.5 text-xs outline-none transition focus:border-cyan-500 focus:ring-1 focus:ring-cyan-500" style="color: var(--text-main);" />
        </div>

        <!-- 手动升级：只在界面上点了才下发指令，服务端不做任何自动升级 -->
        <button
          v-if="isAdmin && upgradeableCount"
          @click="upgradeAllNodes"
          :disabled="upgradingAll"
          title="给所有版本落后且在线的节点逐个下发升级指令（间隔 5 秒，避免打爆出口带宽）"
          class="shrink-0 whitespace-nowrap rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-xs font-semibold text-amber-600 transition hover:bg-amber-500/20 disabled:opacity-50 dark:text-amber-400"
        >
          {{ upgradingAll ? '下发中…' : `升级全部 (${upgradeableCount})` }}
        </button>
        <div class="glass-sub flex rounded-xl p-0.5">
          <button @click="layout = 'grid'" :class="layout === 'grid' ? 'bg-sky-500/15 text-cyan-500 dark:bg-slate-800 dark:text-cyan-400' : 'text-slate-400'" class="rounded-lg p-1.5 shadow transition" title="毛玻璃卡片视图">
            <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2V6zM14 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2V6zM4 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2v-2zM14 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2v-2z"/></svg>
          </button>
          <button @click="layout = 'table'" :class="layout === 'table' ? 'bg-sky-500/15 text-cyan-500 dark:bg-slate-800 dark:text-cyan-400' : 'text-slate-400'" class="rounded-lg p-1.5 transition hover:text-cyan-500" title="密集表格视图">
            <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 6h16M4 10h16M4 14h16M4 18h16"/></svg>
          </button>
        </div>
      </div>
    </div>

    <!-- 空状态 -->
    <div v-if="!filteredNodes.length" class="glass-card rounded-2xl py-16 text-center text-xs" style="color: var(--text-muted);">
      <template v-if="restrictedViewer && !nodes.length">当前账号未获任何分组授权，请联系管理员在「系统设置 · 团队成员与权限」中开放分组。</template>
      <template v-else-if="!nodes.length">暂无节点。{{ isAdmin ? '点击右上角「+ 添加节点」生成一键安装命令。' : '等待管理员接入服务器。' }}</template>
      <template v-else>暂无匹配节点，试试清空搜索或切换分组。</template>
    </div>

    <!-- 卡片网格视图 (Grid Mode - 核心毛玻璃卡片，支持顶沿状态指示线与独立浮起质感) -->
    <div v-else-if="layout === 'grid'" class="grid grid-cols-1 gap-5 md:grid-cols-2 lg:grid-cols-3">
      <div
        v-for="n in filteredNodes"
        :key="n.id"
        :draggable="canDrag"
        @dragstart="onDragStart(n, $event)"
        @dragover="onDragOver(n, $event)"
        @drop="onDrop(n, $event)"
        @dragend="onDragEnd"
        @click="openDetail(n)"
        class="glass-card fp-node-card group relative cursor-pointer overflow-hidden rounded-2xl p-5.5 hover:-translate-y-1 transition-all"
        :class="[
          n.status === 'online' ? 'status-online' : n.status === 'unstable' ? 'status-unstable' : 'status-offline border-rose-500/30',
          canDrag ? 'active:cursor-grabbing' : '',
          draggingId === n.id ? 'opacity-45 scale-[0.99]' : '',
          dragOverId === n.id && draggingId !== null && draggingId !== n.id ? 'ring-2 ring-cyan-500/70 -translate-y-1' : ''
        ]"
      >
        
        <!-- 头部状态行 -->
        <div class="flex items-start justify-between gap-3">
          <div class="flex min-w-0 flex-1 items-center gap-2.5">
            <span
              v-if="canDrag"
              class="shrink-0 cursor-grab select-none text-xs leading-none opacity-35 transition group-hover:opacity-80 active:cursor-grabbing"
              style="color: var(--text-muted);"
              title="按住拖拽调整顺序"
            >⋮⋮</span>
            <span class="relative flex h-3 w-3 shrink-0">
              <span v-if="statusMeta(n.status).ping" class="absolute inline-flex h-full w-full animate-ping-slow rounded-full bg-emerald-400 opacity-60"></span>
              <span :class="statusMeta(n.status).dotClass" class="relative inline-flex h-3 w-3 rounded-full shadow-sm"></span>
            </span>
            <div class="min-w-0 flex-1">
              <!-- 行一：节点名 + 操作 + 分组（单行，长名称省略号截断） -->
              <div class="flex items-center gap-2">
                <h3 class="min-w-0 truncate font-bold text-sm transition group-hover:text-cyan-500" style="color: var(--text-main);">{{ n.name }}</h3>
                <button v-if="isAdmin" @click.stop="openEditNode(n)" title="修改节点名称 / 分组" class="shrink-0 rounded-md p-1 opacity-60 transition hover:bg-cyan-500/15 hover:text-cyan-500 hover:opacity-100" style="color: var(--text-muted);">
                  <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15.232 5.232l3.536 3.536m-2.036-5.036a2.5 2.5 0 113.536 3.536L6.5 21.036H3v-3.572L16.732 3.732z"/></svg>
                </button>
                <button v-if="isAdmin && !isLocalNode(n)" @click.stop="openNodeCmd(n)" title="查看安装 / 升级命令" class="shrink-0 rounded-md p-1 opacity-60 transition hover:bg-cyan-500/15 hover:text-cyan-500 hover:opacity-100" style="color: var(--text-muted);">
                  <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"/></svg>
                </button>
                <span class="glass-sub shrink-0 whitespace-nowrap rounded px-1.5 py-0.5 text-[10px] font-mono" style="color: var(--text-muted);">{{ n.group_name }}</span>
              </div>
              <!-- 行二：元信息（按整项折行，不会把文字拆断） -->
              <div class="tabular mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs font-mono" style="color: var(--text-muted);">
                <span
                  v-if="n.private_ip"
                  @click.stop="copyText(n.private_ip, '内网 IP 已复制')"
                  class="cursor-copy hover:text-cyan-500 transition"
                  title="点击复制内网 IP"
                >内网 {{ n.private_ip }}</span>
                <span v-else>内网 —</span>
                <span
                  v-if="n.public_ip"
                  @click.stop="copyText(n.public_ip, '公网 IP 已复制')"
                  class="cursor-copy hover:underline transition"
                  title="点击复制公网 IP"
                >· <span class="text-cyan-500 font-semibold">{{ n.public_ip }}</span></span>
                <span v-if="n.host?.cpu_cores" class="glass-sub shrink-0 whitespace-nowrap rounded px-1.5 py-0.5 text-[10px]" style="color: var(--text-secondary);">
                  {{ n.host.cpu_cores }}C / {{ Math.round(n.host.mem_total_gb || 0) }}G
                </span>
                <span
                  v-if="isLocalNode(n)"
                  title="指标由 Server 进程内置采集，无需安装 / 升级 falconpulse-agent"
                  class="shrink-0 whitespace-nowrap rounded border border-cyan-500/25 bg-cyan-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-cyan-600 dark:text-cyan-400"
                >内置自监控</span>
              </div>
            </div>
          </div>
          <div class="flex shrink-0 flex-col items-end">
            <span :class="statusMeta(n.status).badgeClass" class="rounded-full px-2.5 py-0.5 text-[11px] font-semibold">
              {{ statusMeta(n.status).label }}
            </span>
            <span v-if="n.status !== 'online' && n.last_seen" class="mt-1 font-mono text-[10px] text-rose-400" :title="`上次在线: ${new Date(n.last_seen * 1000).toLocaleString()}`">
              {{ relTime(n.last_seen) }}
            </span>
            <span v-else-if="n.rtt_ms" class="mt-1 font-mono text-[10px]" style="color: var(--text-faint);">RTT {{ n.rtt_ms }}ms</span>
          </div>
        </div>

        <!-- 动态指标 -->
        <div class="mt-4 space-y-3">
          <!-- CPU -->
          <div>
            <div class="flex justify-between text-xs font-mono">
              <span style="color: var(--text-muted);">CPU 使用率</span>
              <span class="tabular font-bold" style="color: var(--text-main);">{{ (n.metrics?.cpu_pct || 0).toFixed(1) }}%</span>
            </div>
            <div class="mt-1.5 flex items-center gap-2">
              <div class="h-2 flex-1 overflow-hidden rounded-full" style="background-color: var(--track-bg);">
                <div class="h-full rounded-full bg-gradient-to-r transition-all duration-500" :class="barGradient(n.metrics?.cpu_pct || 0)" :style="{ width: (n.metrics?.cpu_pct || 0) + '%' }"></div>
              </div>
              <!-- 真实动态 CPU 采样微波形（最近 24 次上报采样） -->
              <svg class="h-4 w-12 text-cyan-500 stroke-current fill-none stroke-[1.8] overflow-visible" viewBox="0 0 48 16">
                <path :d="sparklinePath(cpuSparklines[n.id], n.metrics?.cpu_pct || 0)" />
              </svg>
            </div>
          </div>

          <!-- 内存 -->
          <div>
            <div class="flex justify-between text-xs font-mono">
              <span style="color: var(--text-muted);">内存 ({{ n.metrics?.mem_used_gb?.toFixed(1) || 0 }} / {{ n.host?.mem_total_gb?.toFixed(1) || 0 }} GB)</span>
              <span class="tabular font-bold" style="color: var(--text-main);">{{ (n.metrics?.mem_pct || 0).toFixed(1) }}%</span>
            </div>
            <div class="mt-1.5 h-2 w-full overflow-hidden rounded-full" style="background-color: var(--track-bg);">
              <div class="h-full rounded-full bg-gradient-to-r from-purple-400 to-indigo-500 transition-all duration-500" :style="{ width: (n.metrics?.mem_pct || 0) + '%' }"></div>
            </div>
          </div>

          <!-- 多挂载点磁盘微卡片 -->
          <div class="space-y-1.5">
            <div class="flex items-center justify-between gap-2 text-xs font-mono">
              <span class="flex min-w-0 items-center gap-1 whitespace-nowrap" style="color: var(--text-muted);">
                磁盘挂载点 <span v-if="maxDisk(n).count > 1" class="glass-sub shrink-0 whitespace-nowrap rounded px-1 text-[10px]">{{ maxDisk(n).count }} 挂载</span>
              </span>
              <span class="flex shrink-0 items-center gap-2 whitespace-nowrap">
                <span :class="maxDisk(n).pct >= 85 ? 'text-rose-500 font-bold' : ''" :style="{ color: maxDisk(n).pct >= 85 ? '' : 'var(--text-secondary)' }">
                  最高 {{ maxDisk(n).pct.toFixed(0) }}%
                </span>
                <button
                  v-if="getDisks(n).length > MAX_CARD_DISKS"
                  @click.stop="toggleDisks(n)"
                  :title="expandedDisks[n.id] ? '收起部分挂载点' : `展开全部 ${maxDisk(n).count} 个挂载点`"
                  class="glass-sub shrink-0 whitespace-nowrap rounded px-1.5 py-0.5 text-[10px] transition hover:border-cyan-500/50 hover:text-cyan-500"
                  style="color: var(--text-muted);"
                >
                  {{ expandedDisks[n.id] ? '收起 ▴' : `+${getDisks(n).length - MAX_CARD_DISKS} ▾` }}
                </button>
              </span>
            </div>

            <div v-if="getDisks(n).length" class="grid grid-cols-2 gap-2 text-[11px] font-mono">
              <div v-for="d in visibleDisks(n)" :key="d.mount" class="glass-sub rounded-xl p-2.5">
                <div class="flex justify-between gap-1 whitespace-nowrap text-xs" style="color: var(--text-muted);">
                  <span class="min-w-0 truncate font-semibold" style="color: var(--text-main);">{{ d.mount }}</span>
                  <span class="shrink-0 font-bold" :class="d.pct >= 85 ? 'text-rose-500' : 'text-cyan-500'">{{ d.pct.toFixed(0) }}%</span>
                </div>
                <div class="mt-1.5 h-1 w-full overflow-hidden rounded-full" style="background-color: var(--track-bg);">
                  <div class="h-full rounded-full" :class="barColor(d.pct)" :style="{ width: d.pct + '%' }"></div>
                </div>
              </div>
            </div>
          </div>

          <!-- 三网延迟迷你趋势与 24h 丢包率（仅开启探测的节点展示） -->
          <div v-if="n.probe_enabled" class="space-y-1.5 border-t pt-2.5" style="border-color: var(--header-border);">
            <div class="flex items-center justify-between text-[11px] font-mono">
              <span style="color: var(--text-muted);">三网延迟 · 24h 丢包</span>
              <span v-if="!supportsProbe(n)" class="text-[10px] text-amber-500">需升级 Agent</span>
            </div>
            <div v-if="n.probe_targets?.length" class="space-y-1">
              <div
                v-for="(t, tidx) in n.probe_targets"
                :key="t.target_id"
                class="glass-sub flex items-center gap-2 rounded-lg px-2 py-1 font-mono text-[11px]"
              >
                <span class="h-1.5 w-1.5 shrink-0 rounded-full" :style="{ backgroundColor: probeColor(tidx) }"></span>
                <span class="w-10 shrink-0 truncate font-semibold" style="color: var(--text-main);">{{ t.name }}</span>
                <svg class="h-4 min-w-[3.5rem] flex-1 overflow-visible" viewBox="0 0 64 16" preserveAspectRatio="none">
                  <path
                    v-if="rttSparklinePath(t.sparkline)"
                    :d="rttSparklinePath(t.sparkline)"
                    fill="none"
                    :stroke="probeColor(tidx)"
                    stroke-width="1.5"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                  />
                </svg>
                <span
                  class="tabular w-12 shrink-0 text-right font-semibold"
                  :class="t.last_rtt_ms == null && t.last_ts ? 'text-rose-500' : ''"
                  :style="{ color: t.last_rtt_ms == null && t.last_ts ? '' : 'var(--text-main)' }"
                  :title="t.last_err || ''"
                >
                  {{ t.last_rtt_ms != null ? fmtRTT(t.last_rtt_ms) : (t.last_ts ? '超时' : '—') }}
                </span>
                <span
                  class="tabular w-11 shrink-0 text-right text-[10px]"
                  :class="lossTextClass(t.loss_24h_pct)"
                  title="近 24 小时累计丢包率"
                >
                  {{ fmtLoss(t.loss_24h_pct) }}
                </span>
              </div>
            </div>
            <div v-else-if="supportsProbe(n)" class="text-[10px] font-mono" style="color: var(--text-faint);">
              等待首轮探测上报...
            </div>
          </div>
        </div>

        <!-- 底部实时速率与在线时长 -->
        <div class="tabular mt-4 flex items-center justify-between border-t pt-3 text-xs font-mono" style="border-color: var(--header-border); color: var(--text-muted);">
          <div class="flex items-center gap-3">
            <span class="flex items-center gap-1 text-emerald-500 font-semibold">
              <span>↑</span> {{ formatBytesPerSec(n.metrics?.net_up_bps || 0) }}
            </span>
            <span class="flex items-center gap-1 text-sky-500 font-semibold">
              <span>↓</span> {{ formatBytesPerSec(n.metrics?.net_dn_bps || 0) }}
            </span>
          </div>
          <div class="flex items-center gap-2">
            <span
              class="shrink-0 whitespace-nowrap text-[10px]"
              :class="versionMeta[n.id]?.cls"
              :title="versionMeta[n.id]?.reason"
              v-text="versionMeta[n.id]?.label || '—'"
            ></span>
            <button
              v-if="canUpgrade(n)"
              @click.stop="upgradeNode(n)"
              title="节点会自行下载、校验 sha256、替换二进制并重启；失败保留旧版本"
              class="shrink-0 whitespace-nowrap rounded border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-amber-600 transition hover:bg-amber-500/20 dark:text-amber-400"
            >升级</button>
            <span v-else-if="isUpgrading(n.id)" class="shrink-0 animate-pulse whitespace-nowrap text-[10px] text-amber-500">升级中…</span>
            <span>{{ formatUptime(n.metrics?.uptime_sec || 0) }}</span>
          </div>
        </div>
      </div>
    </div>

    <!-- 表格视图 (Table Mode - 毛玻璃卡片包裹) -->
    <div v-else class="glass-card overflow-hidden rounded-2xl shadow-xl">
      <div class="overflow-x-auto">
        <table class="w-full text-left text-xs font-mono">
          <thead class="border-b" style="border-color: var(--header-border); background-color: var(--sub-glass-bg); color: var(--text-muted);">
            <tr>
              <th class="px-5 py-3.5 font-semibold">状态</th>
              <th class="px-5 py-3.5 font-semibold">节点名称与分组</th>
              <th class="px-5 py-3.5 font-semibold">规格</th>
              <th class="px-5 py-3.5 font-semibold">Agent</th>
              <th class="px-5 py-3.5 font-semibold">内网 / 公网 IP</th>
              <th class="px-5 py-3.5 font-semibold">CPU</th>
              <th class="px-5 py-3.5 font-semibold">内存</th>
              <th class="px-5 py-3.5 font-semibold">最高挂载盘</th>
              <th class="px-5 py-3.5 font-semibold">三网探测</th>
              <th class="px-5 py-3.5 font-semibold">实时网速</th>
              <th class="px-5 py-3.5 font-semibold">运行时长</th>
            </tr>
          </thead>
          <tbody class="divide-y" style="border-color: var(--header-border);">
            <tr
              v-for="n in filteredNodes"
              :key="n.id"
              :draggable="canDrag"
              @dragstart="onDragStart(n, $event)"
              @dragover="onDragOver(n, $event)"
              @drop="onDrop(n, $event)"
              @dragend="onDragEnd"
              @click="openDetail(n)"
              class="cursor-pointer hover:bg-cyan-500/5 transition"
              :class="[
                draggingId === n.id ? 'opacity-45' : '',
                dragOverId === n.id && draggingId !== null && draggingId !== n.id ? 'ring-1 ring-inset ring-cyan-500/70 bg-cyan-500/10' : ''
              ]"
            >
              <td class="px-5 py-4">
                <div class="flex items-center gap-2">
                  <span
                    v-if="canDrag"
                    class="shrink-0 cursor-grab select-none text-xs leading-none opacity-40 hover:opacity-100 active:cursor-grabbing"
                    style="color: var(--text-muted);"
                    title="按住拖拽调整顺序"
                  >⋮⋮</span>
                  <span :class="statusMeta(n.status).badgeClass" class="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11px] font-semibold">
                    <span :class="statusMeta(n.status).dotClass" class="h-1.5 w-1.5 rounded-full"></span>
                    {{ statusMeta(n.status).label }}
                  </span>
                </div>
              </td>
              <td class="px-5 py-4">
                <div class="flex items-center gap-1.5">
                  <span class="font-bold" style="color: var(--text-main);">{{ n.name }}</span>
                  <button v-if="isAdmin" @click.stop="openEditNode(n)" title="修改节点名称 / 分组" class="rounded p-1 opacity-60 transition hover:bg-cyan-500/15 hover:text-cyan-500 hover:opacity-100" style="color: var(--text-muted);">
                    <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15.232 5.232l3.536 3.536m-2.036-5.036a2.5 2.5 0 113.536 3.536L6.5 21.036H3v-3.572L16.732 3.732z"/></svg>
                  </button>
                  <button v-if="isAdmin && !isLocalNode(n)" @click.stop="openNodeCmd(n)" title="查看安装 / 升级命令" class="rounded p-1 opacity-60 transition hover:bg-cyan-500/15 hover:text-cyan-500 hover:opacity-100" style="color: var(--text-muted);">
                    <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"/></svg>
                  </button>
                </div>
                <div class="text-[11px]" style="color: var(--text-muted);">{{ n.group_name }}</div>
                <div
                  v-if="isLocalNode(n)"
                  title="指标由 Server 进程内置采集，无需安装 / 升级 falconpulse-agent"
                  class="mt-1 inline-block rounded border border-cyan-500/25 bg-cyan-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-cyan-600 dark:text-cyan-400"
                >内置自监控</div>
              </td>
              <td class="px-5 py-4" style="color: var(--text-secondary);">
                {{ n.host?.cpu_cores ? `${n.host.cpu_cores}C / ${Math.round(n.host.mem_total_gb || 0)}G` : '—' }}
              </td>
              <td class="px-5 py-4">
                <div class="flex items-center gap-2">
                  <span class="whitespace-nowrap" :class="versionMeta[n.id]?.cls" :title="versionMeta[n.id]?.reason">
                    {{ versionMeta[n.id]?.label || '—' }}
                  </span>
                  <button
                    v-if="canUpgrade(n)"
                    @click.stop="upgradeNode(n)"
                    title="节点会自行下载、校验 sha256、替换二进制并重启；失败保留旧版本"
                    class="shrink-0 whitespace-nowrap rounded border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-amber-600 transition hover:bg-amber-500/20 dark:text-amber-400"
                  >升级</button>
                  <span v-else-if="isUpgrading(n.id)" class="shrink-0 animate-pulse whitespace-nowrap text-[10px] text-amber-500">升级中…</span>
                </div>
              </td>
              <td class="px-5 py-4" style="color: var(--text-muted);">
                <span
                  v-if="n.private_ip"
                  @click.stop="copyText(n.private_ip, '内网 IP 已复制')"
                  class="cursor-copy hover:text-cyan-500 transition"
                  title="点击复制内网 IP"
                >{{ n.private_ip }}</span>
                <span v-else>—</span>
                <br>
                <span
                  v-if="n.public_ip"
                  @click.stop="copyText(n.public_ip, '公网 IP 已复制')"
                  class="cursor-copy text-cyan-500 font-semibold hover:underline transition"
                  title="点击复制公网 IP"
                >{{ n.public_ip }}</span>
                <span v-else style="color: var(--text-faint);">—</span>
              </td>
              <td class="px-5 py-4">
                <div class="flex items-center gap-2">
                  <span class="font-bold tabular w-12" style="color: var(--text-main);">{{ (n.metrics?.cpu_pct || 0).toFixed(1) }}%</span>
                  <div class="hidden sm:block h-1.5 w-14 overflow-hidden rounded-full" style="background-color: var(--track-bg);">
                    <div class="h-full rounded-full bg-gradient-to-r" :class="barGradient(n.metrics?.cpu_pct || 0)" :style="{ width: (n.metrics?.cpu_pct || 0) + '%' }"></div>
                  </div>
                </div>
              </td>
              <td class="px-5 py-4">
                <div class="flex items-center gap-2">
                  <span class="font-bold tabular w-12" style="color: var(--text-main);">{{ (n.metrics?.mem_pct || 0).toFixed(1) }}%</span>
                  <div class="hidden sm:block h-1.5 w-14 overflow-hidden rounded-full" style="background-color: var(--track-bg);">
                    <div class="h-full rounded-full bg-gradient-to-r from-purple-400 to-indigo-500" :style="{ width: (n.metrics?.mem_pct || 0) + '%' }"></div>
                  </div>
                </div>
              </td>
              <td class="px-5 py-4">
                <span style="color: var(--text-secondary);">{{ maxDisk(n).mount }}</span>
                <span class="ml-1.5 font-bold" :class="maxDisk(n).pct >= 85 ? 'text-rose-500' : 'text-cyan-500'">{{ maxDisk(n).pct.toFixed(0) }}%</span>
                <span v-if="maxDisk(n).count > 1" class="glass-sub ml-1.5 rounded px-1 text-[10px]" style="color: var(--text-muted);" :title="`共 ${maxDisk(n).count} 个挂载点，点击节点查看详情`">+{{ maxDisk(n).count - 1 }}</span>
              </td>
              <td class="px-5 py-4 text-[11px]">
                <template v-if="n.probe_enabled && n.probe_targets?.length">
                  <div v-for="(t, tidx) in n.probe_targets" :key="t.target_id" class="flex items-center gap-1.5 whitespace-nowrap">
                    <span class="h-1.5 w-1.5 shrink-0 rounded-full" :style="{ backgroundColor: probeColor(tidx) }"></span>
                    <span style="color: var(--text-muted);">{{ t.name }}</span>
                    <span class="tabular font-semibold" :style="{ color: 'var(--text-main)' }">{{ t.last_rtt_ms != null ? fmtRTT(t.last_rtt_ms) : (t.last_ts ? '超时' : '—') }}</span>
                    <span class="tabular text-[10px]" :class="lossTextClass(t.loss_24h_pct)">{{ fmtLoss(t.loss_24h_pct) }}</span>
                  </div>
                </template>
                <span v-else-if="n.probe_enabled && !supportsProbe(n)" class="text-[10px] text-amber-500 whitespace-nowrap">需升级 Agent</span>
                <span v-else style="color: var(--text-faint);">—</span>
              </td>
              <td class="px-5 py-4 text-[11px]">
                <span class="text-emerald-500 font-semibold">↑ {{ formatBytesPerSec(n.metrics?.net_up_bps || 0) }}</span><br>
                <span class="text-sky-500 font-semibold">↓ {{ formatBytesPerSec(n.metrics?.net_dn_bps || 0) }}</span>
              </td>
              <td class="px-5 py-4" style="color: var(--text-muted);">{{ formatUptime(n.metrics?.uptime_sec || 0) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>
