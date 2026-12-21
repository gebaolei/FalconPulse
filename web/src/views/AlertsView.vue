<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocationQueryRaw } from 'vue-router'
import { eventKindLabel, eventLevel, relTime, type EventLevelKey } from '../display'
import {
  activeIssueCount,
  closeRuleModal,
  events,
  fetchAlerts,
  isAdmin,
  nodes,
  notifyChannelReady,
  notifyChannelTotal,
  notifyConfiguredCount,
  notifyResults,
  notifyTesting,
  openRuleModal,
  removeRule,
  ruleErr,
  ruleForm,
  ruleMetrics,
  ruleModal,
  rules,
  savingRule,
  saveRule,
  saveSettings,
  settings,
  settingsDirty,
  testNotify,
  toast,
  toggleRule
} from '../store'
import type { NotifyChannel } from '../store'
import type { AlertRule, NodeSnapshot, SystemSettings } from '../types'

/* --------------------------------- 子标签与 URL 同步 --------------------------------- */

type AlertTab = 'events' | 'rules' | 'channels'
type FilterKey = 'all' | EventLevelKey

const route = useRoute()
const router = useRouter()

const tab = ref<AlertTab>('events')
const eventFilter = ref<FilterKey>('all')
const eventSearch = ref('')

let applyingQuery = false

function applyQuery() {
  applyingQuery = true
  const t = route.query.tab
  tab.value = t === 'rules' || t === 'channels' ? t : 'events'
  const lv = route.query.level
  eventFilter.value = typeof lv === 'string' && FILTERS.some(f => f.key === lv) ? (lv as FilterKey) : 'all'
  const q = route.query.q
  eventSearch.value = typeof q === 'string' ? q : ''
  window.setTimeout(() => {
    applyingQuery = false
  })
}

function pushQuery() {
  if (applyingQuery) return
  const q: LocationQueryRaw = {}
  if (tab.value !== 'events') q.tab = tab.value
  if (eventFilter.value !== 'all') q.level = eventFilter.value
  const kw = eventSearch.value.trim()
  if (kw) q.q = kw
  router.replace({ query: q }).catch(() => {})
}

watch([tab, eventFilter, eventSearch], pushQuery)

onMounted(() => {
  applyQuery()
  if (!rules.value.length && !events.value.length) fetchAlerts().catch(() => {})
})

const tabDefs: { key: AlertTab; label: string; badge?: string; dot?: boolean }[] = [
  { key: 'events', label: '事件流水', badge: 'events' },
  { key: 'rules', label: '告警规则', badge: 'rules' },
  { key: 'channels', label: '通知通道', dot: true }
]

const refreshing = ref(false)

async function refresh() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await fetchAlerts()
    toast('告警数据已刷新')
  } catch (e: any) {
    toast(e?.message || '刷新失败')
  } finally {
    refreshing.value = false
  }
}

/* ------------------------------------ 顶部 KPI ------------------------------------ */

const DAY_SEC = 86400

const kpi = computed(() => {
  const cut = Math.floor(Date.now() / 1000) - DAY_SEC
  let critical = 0
  let warning = 0
  events.value.forEach(e => {
    if (e.created_at < cut || e.kind === 'recover' || e.kind === 'notify') return
    if (e.severity === 'error') critical++
    else if (e.severity === 'warning') warning++
  })
  return {
    critical,
    warning,
    enabledRules: rules.value.filter(r => r.enabled).length,
    totalRules: rules.value.length,
    channels: notifyConfiguredCount.value
  }
})

const kpiCards = computed(() => [
  {
    label: '近 24 小时严重告警',
    value: String(kpi.value.critical),
    suffix: events.value.length ? `共 ${events.value.length} 条流水` : '暂无流水',
    color: 'text-rose-500',
    wrap: 'bg-rose-500/10 text-rose-500 border-rose-500/20',
    icon: 'M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z'
  },
  {
    label: '近 24 小时预警',
    value: String(kpi.value.warning),
    suffix: '容量 / 通知类',
    color: 'text-amber-500',
    wrap: 'bg-amber-500/10 text-amber-500 border-amber-500/20',
    icon: 'M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z'
  },
  {
    label: '启用规则数',
    value: `${kpi.value.enabledRules}`,
    suffix: `/ ${kpi.value.totalRules} 条`,
    color: 'text-cyan-500',
    wrap: 'bg-cyan-500/10 text-cyan-500 border-cyan-500/20',
    icon: 'M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z'
  },
  {
    label: '已接入通知通道',
    value: `${kpi.value.channels}`,
    suffix: `/ ${notifyChannelTotal} 个可配`,
    color: 'text-emerald-500',
    wrap: 'bg-emerald-500/10 text-emerald-500 border-emerald-500/20',
    icon: 'M8 10h.01M12 10h.01M16 10h.01M9 16H5a2 2 0 01-2-2V6a2 2 0 012-2h14a2 2 0 012 2v8a2 2 0 01-2 2h-5l-5 5v-5z'
  }
])

function goSettingsStorage() {
  router.push({ path: '/settings', query: { section: 'storage' } }).catch(() => {})
}

/* ------------------------------------ 事件流水 ------------------------------------ */

const FILTERS: { key: FilterKey; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'critical', label: '严重告警' },
  { key: 'warning', label: '预警' },
  { key: 'resolved', label: '已恢复 / 信息' },
  { key: 'notify', label: '推送失败' }
]

const levelCounts = computed(() => {
  const counts: Record<string, number> = { all: events.value.length }
  events.value.forEach(e => {
    const k = eventLevel(e).key
    counts[k] = (counts[k] || 0) + 1
  })
  return counts
})

interface EventRow {
  id: number
  node_id: number
  node_name: string
  title: string
  message: string
  created_at: number
  meta: ReturnType<typeof eventLevel>
  node: NodeSnapshot | null
}

const eventRows = computed<EventRow[]>(() => {
  const kw = eventSearch.value.trim().toLowerCase()
  return events.value
    .filter(e => {
      if (eventFilter.value !== 'all' && eventLevel(e).key !== eventFilter.value) return false
      if (!kw) return true
      const hay = `${e.node_name} ${eventKindLabel(e.kind)} ${e.message}`.toLowerCase()
      return hay.includes(kw)
    })
    .map(e => ({
      id: e.id,
      node_id: e.node_id,
      node_name: e.node_name,
      title: eventKindLabel(e.kind),
      message: e.message,
      created_at: e.created_at,
      meta: eventLevel(e),
      node: e.node_id ? nodes.value.find(n => n.id === e.node_id) || null : null
    }))
})

function openNode(node: EventRow) {
  if (!node.node) return
  router.push(`/nodes/${node.node_id}`).catch(() => {})
}

/* ------------------------------------ 告警规则 ------------------------------------ */

const metricLabel = (m: string) => ruleMetrics.find(x => x.value === m)?.label || m.toUpperCase()

function ruleChip(r: AlertRule) {
  if (r.metric === 'disk') return `任一挂载点 ≥ ${r.threshold}%`
  return `${metricLabel(r.metric)} ≥ ${r.threshold}%`
}

function ruleDesc(r: AlertRule) {
  const samples = r.consecutive === 1 ? '单次采样超标即触发' : `连续 ${r.consecutive} 次采样超标后触发`
  const reset = r.metric === 'disk' ? '，遍历所有物理挂载点取最高值' : '，回落到阈值以下自动发送恢复'
  return `${samples}${reset}。`
}

function editRule(r: AlertRule) {
  openRuleModal(r)
}

/* ------------------------------------ 通知通道 ------------------------------------ */

interface ChannelField {
  key: keyof SystemSettings
  label: string
  type?: string
  ph?: string
}

interface ChannelCard {
  key: NotifyChannel
  title: string
  sub: string
  wrap: string
  icon: string
  fields: ChannelField[]
  tip: string
}

const CHAT_ICON = 'M8 10h.01M12 10h.01M16 10h.01M9 16H5a2 2 0 01-2-2V6a2 2 0 012-2h14a2 2 0 012 2v8a2 2 0 01-2 2h-5l-5 5v-5z'
const LINK_ICON = 'M13.828 10.172a4 4 0 00-5.656 0l-4 4a4 4 0 105.656 5.656l1.102-1.101m-.758-4.899a4 4 0 005.656 0l4-4a4 4 0 00-5.656-5.656l-1.1 1.1'
const GRID_ICON = 'M4 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2V6zM14 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2V6zM4 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2v-2zM14 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2v-2z'
const PLANE_ICON = 'M12 19l9 2-9-18-9 18 9-2zm0 0v-8'

const channelCards: ChannelCard[] = [
  {
    key: 'feishu',
    title: '飞书机器人',
    sub: '群设置 → 群机器人 → 自定义机器人',
    wrap: 'bg-cyan-500/10 text-cyan-500 border-cyan-500/20',
    icon: CHAT_ICON,
    fields: [
      { key: 'feishu_webhook', label: 'Webhook 地址', ph: 'https://open.feishu.cn/open-apis/bot/v2/hook/xxxxxxxx' },
      { key: 'feishu_secret', label: '签名密钥（安全设置为「签名校验」时必填）', ph: '未开启加签请留空' }
    ],
    tip: '安全设置三选一：选「自定义关键词」时关键词请填 <span class="font-mono text-cyan-500">falconPulse</span>（否则报 19024）；选「签名校验」时把密钥填到上面这栏，会带 timestamp + sign，否则报 19002 / 19021。频率上限 100 次/分钟、5 次/秒。'
  },
  {
    key: 'wecom',
    title: '企业微信群机器人',
    sub: '群聊 → 右上角 → 群机器人（消息推送）',
    wrap: 'bg-emerald-500/10 text-emerald-500 border-emerald-500/20',
    icon: CHAT_ICON,
    fields: [
      { key: 'wecom_webhook', label: 'Webhook 地址（key 就在地址里，无需额外密钥）', ph: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxxx' }
    ],
    tip: '每个群机器人限 20 条/分钟（超出 errcode <span class="font-mono">45009</span>），单条文本 ≤ 2048 字节，超长自动截断。'
  },
  {
    key: 'wecom_app',
    title: '企业微信应用消息',
    sub: '管理后台 → 应用与小程序 → 自建应用',
    wrap: 'bg-blue-500/10 text-blue-500 border-blue-500/20',
    icon: GRID_ICON,
    fields: [
      { key: 'wecom_app_corp_id', label: '企业 ID（corpid，在「我的企业」页面）', ph: 'wx1234567890abcdef' },
      { key: 'wecom_app_corp_secret', label: '应用 Secret', type: 'password', ph: '自建应用的 Secret' },
      { key: 'wecom_app_agent_id', label: 'AgentId（数字）', ph: '1000007' },
      { key: 'wecom_app_to_user', label: '接收成员 userid（多人用 | 分隔）', ph: '@all' }
    ],
    tip: '两个最常见的坑：一、必须把服务器公网 IP 加入应用详情页的<span class="font-mono text-cyan-500">企业可信 IP</span>，否则报 <span class="font-mono">60020</span>（配完约 1 分钟生效）；二、接收人 userid 必须在应用可见范围内，否则报 <span class="font-mono">81013</span> 或送达但带 <span class="font-mono">invaliduser</span>，先用 <span class="font-mono">@all</span> 验证最稳。access_token 按有效期自动缓存，失效会自动重取。'
  },
  {
    key: 'webhook',
    title: '通用 Webhook',
    sub: '自建接收端 / 钉钉等未单独支持的机器人',
    wrap: 'bg-sky-500/10 text-sky-500 border-sky-500/20',
    icon: LINK_ICON,
    fields: [{ key: 'webhook_url', label: '接收地址', ph: 'https://your-relay.example.com/hook' }],
    tip: '报文含 title / message / node_name / kind / severity / created_at，并兼容 IM 机器人常用的 <span class="font-mono">msgtype + text.content</span>；响应体里带 code / errcode 也会用来判失败。'
  },
  {
    key: 'telegram',
    title: 'Telegram Bot',
    sub: '跨境弱网下可选，需服务器能访问 api.telegram.org',
    wrap: 'bg-indigo-500/10 text-indigo-500 border-indigo-500/20',
    icon: PLANE_ICON,
    fields: [
      { key: 'tg_bot_token', label: 'Bot Token', ph: '123456:AA...' },
      { key: 'tg_chat_id', label: 'Chat ID', ph: '-1001234567890' }
    ],
    tip: '国内服务器直连常被墙，失败时先看告警中心的 <span class="font-mono">NOTIFY</span> 事件；401/403/404 分别是 Token 错、机器人被拉黑/不在群里、chat_id 不存在。'
  }
]

function fieldGet(key: keyof SystemSettings): string {
  const v = settings.value[key]
  return typeof v === 'string' ? v : ''
}

function fieldSet(e: Event, key: keyof SystemSettings) {
  ;(settings.value as Record<string, unknown>)[key] = (e.target as HTMLInputElement).value
}
</script>

<template>
  <section class="space-y-5">
    <!-- 页头：标题与主操作 -->
    <div class="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
      <div>
        <div class="flex flex-wrap items-center gap-2.5">
          <h2 class="text-xl font-bold tracking-tight" style="color: var(--text-main);">告警中心</h2>
          <span
            class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-mono font-semibold"
            :class="activeIssueCount > 0 ? 'bg-rose-500/10 text-rose-500 border border-rose-500/20' : 'bg-emerald-500/10 text-emerald-500 border border-emerald-500/20'"
            title="统计当前离线/重连节点数 + 当前超出已启用规则阈值的指标数（实时变化）"
          >
            {{ activeIssueCount > 0 ? `当前 ${activeIssueCount} 项异常` : '当前运行正常' }}
          </span>
        </div>
        <p class="mt-1 text-xs" style="color: var(--text-muted);">统一管理告警事件流水、触发规则与防抖阈值、以及消息通知通道。</p>
      </div>
      <div class="flex items-center gap-2.5">
        <button @click="refresh" class="glass-sub flex items-center gap-1.5 rounded-xl px-3.5 py-2 text-xs font-medium transition hover:scale-105" style="color: var(--text-secondary);">
          <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15" /></svg>
          {{ refreshing ? '刷新中...' : '刷新数据' }}
        </button>
        <button v-if="isAdmin" @click="openRuleModal()" class="flex items-center gap-1.5 rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-3.5 py-2 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110 active:scale-95">
          <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4" /></svg>
          新增规则
        </button>
      </div>
    </div>

    <!-- 4 项轻量摘要指标 -->
    <div class="grid grid-cols-2 gap-3.5 lg:grid-cols-4">
      <div v-for="c in kpiCards" :key="c.label" class="glass-card flex items-center justify-between rounded-2xl p-4">
        <div>
          <p class="text-[11px] font-medium" style="color: var(--text-muted);">{{ c.label }}</p>
          <p class="mt-1 font-mono text-2xl font-bold" :class="c.color">
            {{ c.value }}<span class="ml-1 text-xs font-normal" style="color: var(--text-faint);">{{ c.suffix }}</span>
          </p>
        </div>
        <div class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border" :class="c.wrap">
          <svg class="h-5 w-5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" :d="c.icon" /></svg>
        </div>
      </div>
    </div>

    <!-- 子导航 Tabs -->
    <div class="flex items-center justify-between border-b pb-px" style="border-color: var(--header-border);">
      <div class="flex items-center gap-1 sm:gap-2">
        <button
          v-for="t in tabDefs"
          :key="t.key"
          @click="tab = t.key"
          class="relative flex items-center gap-2 border-b-2 px-3 py-2.5 text-xs transition sm:px-4"
          :class="tab === t.key ? 'border-cyan-500 font-semibold text-cyan-500' : 'border-transparent font-medium hover:text-cyan-500'"
          :style="{ color: tab === t.key ? '' : 'var(--text-muted)' }"
        >
          {{ t.label }}
          <span v-if="t.badge === 'events'" class="glass-sub rounded-full px-1.5 py-0.5 font-mono text-[10px]" style="color: var(--text-muted);" title="最近事件流水条数">{{ events.length }}</span>
          <span v-else-if="t.badge === 'rules'" class="glass-sub rounded-full px-1.5 py-0.5 font-mono text-[10px]" style="color: var(--text-muted);">{{ rules.length }}</span>
          <span v-else-if="t.dot" class="h-1.5 w-1.5 rounded-full" :class="kpi.channels ? 'bg-emerald-500' : 'bg-slate-400'"></span>
        </button>
      </div>
      <button @click="goSettingsStorage" class="hidden shrink-0 pb-2 text-[11px] font-mono transition hover:text-cyan-500 sm:inline" style="color: var(--text-faint);">
        日志保留策略在「系统设置」调整 →
      </button>
    </div>

    <!-- 子面板 A：事件流水 -->
    <div v-show="tab === 'events'" class="space-y-4">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div class="flex flex-wrap items-center gap-1.5">
          <button
            v-for="f in FILTERS"
            :key="f.key"
            @click="eventFilter = f.key"
            class="rounded-lg px-3 py-1.5 text-xs transition"
            :class="eventFilter === f.key ? 'border border-cyan-500/30 bg-cyan-500/10 font-semibold text-cyan-500' : 'glass-sub font-medium'"
            :style="{ color: eventFilter === f.key ? '' : 'var(--text-muted)' }"
          >{{ f.label }} ({{ levelCounts[f.key] || 0 }})</button>
        </div>
        <div class="relative w-full sm:w-64">
          <svg class="absolute left-3 top-2.5 h-3.5 w-3.5" style="color: var(--text-faint);" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z" /></svg>
          <input v-model="eventSearch" type="text" placeholder="搜索节点名称或规则..." class="glass-sub w-full rounded-xl py-2 pl-9 pr-3 text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
        </div>
      </div>

      <div class="glass-card divide-y overflow-hidden rounded-2xl" style="border-color: var(--header-border);">
        <div v-if="!events.length" class="py-12 text-center text-xs" style="color: var(--text-faint);">
          还没有任何告警记录，触发规则或节点离线后会出现在这里
        </div>
        <div v-else-if="!eventRows.length" class="py-12 text-center text-xs" style="color: var(--text-faint);">
          没有找到匹配的告警事件
        </div>

        <div
          v-for="row in eventRows"
          :key="row.id"
          class="flex flex-col gap-3 p-4 transition hover:bg-slate-500/5 sm:flex-row sm:items-center sm:justify-between sm:p-5"
          :class="row.meta.key === 'resolved' ? 'opacity-80' : ''"
        >
          <div class="flex items-start gap-3.5">
            <div class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border" :class="row.meta.iconWrap">
              <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" :d="row.meta.icon" /></svg>
            </div>
            <div class="space-y-1">
              <div class="flex flex-wrap items-center gap-2">
                <span class="rounded px-1.5 py-0.5 text-[10px] font-semibold" :class="row.meta.chip">{{ row.meta.label }}</span>
                <span class="text-sm font-bold" style="color: var(--text-main);">{{ row.title }}</span>
                <span v-if="row.node_name" class="glass-sub rounded px-1.5 py-0.5 font-mono text-xs" style="color: var(--text-secondary);">{{ row.node_name }}</span>
              </div>
              <p class="text-xs leading-relaxed" style="color: var(--text-muted);">{{ row.message }}</p>
              <div class="flex items-center gap-3 font-mono text-[11px]" style="color: var(--text-faint);">
                <span>{{ relTime(row.created_at) }}</span>
                <span>·</span>
                <span>{{ new Date(row.created_at * 1000).toLocaleString('zh-CN', { hour12: false }) }}</span>
              </div>
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-2 pl-12 sm:pl-0">
            <button v-if="row.node" @click="openNode(row)" class="glass-sub rounded-lg px-3 py-1.5 text-xs font-medium transition hover:text-cyan-500" style="color: var(--text-secondary);">查看节点</button>
          </div>
        </div>
      </div>

      <p class="text-[11px] font-mono" style="color: var(--text-faint);">接口单次最多返回最近 100 条流水；更早的记录按保留策略清理（系统设置 → 存储与保留）。</p>
    </div>

    <!-- 子面板 B：告警规则 -->
    <div v-show="tab === 'rules'" class="space-y-4">
      <!-- 内置离线规则 + 宽限期 -->
      <div class="glass-card space-y-4 rounded-2xl p-5 sm:p-6">
        <div class="flex flex-col gap-3 border-b pb-4 sm:flex-row sm:items-start sm:justify-between" style="border-color: var(--header-border);">
          <div class="space-y-1">
            <div class="flex items-center gap-2">
              <h3 class="text-sm font-bold" style="color: var(--text-main);">节点心跳断开（离线告警）</h3>
              <span class="rounded border border-rose-500/20 bg-rose-500/10 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-rose-500">系统内置</span>
              <span class="rounded bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-500">始终启用</span>
            </div>
            <p class="text-xs" style="color: var(--text-muted);">超过宽限期未收到节点心跳即触发离线通知，恢复后自动推送上线恢复。</p>
          </div>
          <div class="shrink-0 text-right font-mono">
            <span class="block text-[11px]" style="color: var(--text-faint);">当前宽限期</span>
            <span class="text-base font-bold text-cyan-500">{{ settings.offline_grace_sec }} 秒</span>
          </div>
        </div>
        <div class="space-y-2">
          <input v-model.number="settings.offline_grace_sec" :disabled="!isAdmin" type="range" min="15" max="300" step="15" class="h-1.5 w-full cursor-pointer appearance-none rounded-lg accent-cyan-500" style="background-color: var(--track-bg);" />
          <div class="flex justify-between text-[10px] font-mono" style="color: var(--text-faint);">
            <span>15s（极速响应）</span>
            <span>60s（推荐 · 防止跨境短时抖动误报）</span>
            <span>300s（极度宽容）</span>
          </div>
        </div>
      </div>

      <!-- 阈值规则列表 -->
      <div class="glass-card overflow-hidden rounded-2xl">
        <div class="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-3.5" style="border-color: var(--header-border);">
          <span class="text-xs font-semibold" style="color: var(--text-secondary);">资源指标与连续防抖规则</span>
          <span class="text-[11px] font-mono" style="color: var(--text-faint);">连续 N 次采样超标后触发，避免偶发尖峰误报</span>
        </div>

        <div class="divide-y" style="border-color: var(--header-border);">
          <div v-if="!rules.length" class="px-5 py-10 text-center text-xs" style="color: var(--text-faint);">
            还没有阈值规则，点右上角「新增规则」创建一条
          </div>
          <div v-for="r in rules" :key="r.id" class="flex items-center justify-between gap-4 px-5 py-4 transition hover:bg-slate-500/5">
            <div class="min-w-0 space-y-1">
              <div class="flex flex-wrap items-center gap-2">
                <span class="text-sm font-bold" style="color: var(--text-main);">{{ r.name }}</span>
                <span class="glass-sub rounded px-2 py-0.5 font-mono text-[11px] text-cyan-500">{{ ruleChip(r) }}</span>
                <span v-if="!r.enabled" class="rounded bg-slate-500/15 px-1.5 py-0.5 text-[10px] font-semibold" style="color: var(--text-muted);">已停用</span>
              </div>
              <p class="text-xs" style="color: var(--text-muted);">{{ ruleDesc(r) }}</p>
            </div>
            <div class="flex shrink-0 items-center gap-3">
              <button v-if="isAdmin" @click="editRule(r)" class="glass-sub rounded-lg px-2.5 py-1 text-[11px] font-medium transition hover:text-cyan-500" style="color: var(--text-secondary);">编辑</button>
              <button v-if="isAdmin" @click="removeRule(r)" class="text-[11px] font-semibold text-rose-500 transition hover:scale-105">删除</button>
              <label v-if="isAdmin" class="relative inline-flex cursor-pointer items-center">
                <input type="checkbox" :checked="r.enabled" @change="toggleRule(r)" class="peer sr-only" />
                <div class="peer h-6 w-11 rounded-full bg-slate-300 after:absolute after:left-[2px] after:top-[2px] after:h-5 after:w-5 after:rounded-full after:bg-white after:transition-all peer-checked:bg-cyan-500 peer-checked:after:translate-x-full dark:bg-slate-800"></div>
              </label>
              <span v-else class="text-xs" :class="r.enabled ? 'font-semibold text-emerald-500' : ''" :style="{ color: r.enabled ? '' : 'var(--text-muted)' }">{{ r.enabled ? '已启用' : '已停用' }}</span>
            </div>
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3 border-t px-5 py-3.5" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2 text-[11px]" style="color: var(--text-faint);">
            <span v-if="settingsDirty" class="font-semibold" style="color: #f59e0b;">● 宽限期有未保存的修改</span>
            <span v-else>规则改动即时生效；离线宽限期需点保存。</span>
          </div>
          <button v-if="isAdmin" @click="saveSettings" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110">保存宽限期</button>
        </div>
      </div>
    </div>

    <!-- 子面板 C：通知通道 -->
    <div v-show="tab === 'channels'" class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <p class="text-[11px]" style="color: var(--text-faint);">「发送测试」用的是输入框里的即时值（不必先保存）；改完点「保存」才会用于真实告警。已接入 {{ kpi.channels }} / {{ notifyChannelTotal }} 个通道。</p>
        <div class="flex items-center gap-2">
          <span v-if="settingsDirty" class="text-[10px] font-semibold" style="color: #f59e0b;">● 有未保存的修改</span>
          <button v-if="isAdmin" @click="saveSettings" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-4 py-1.5 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110">保存全部通道</button>
        </div>
      </div>

      <!-- 富文本排版：企微 markdown / 飞书富文本 / Telegram HTML -->
      <div class="glass-card space-y-4 rounded-2xl p-5">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="space-y-1">
            <h4 class="text-sm font-bold" style="color: var(--text-main);">富文本排版</h4>
            <p class="text-[11px] leading-relaxed" style="color: var(--text-muted);">飞书用富文本 post，Telegram 用 HTML，企业微信应用消息可选图文卡片 / markdown / 纯文本（下面选）。<span class="font-medium" style="color: var(--text-secondary);">靠微信收到告警就选逐行文本或图文卡片</span>，微信里只渲染这两种。<span class="font-medium" style="color: var(--text-secondary);">企业微信群机器人始终是纯文本</span> —— markdown 里 @ 人不生效。</p>
          </div>
          <button @click="settings.notify_rich_text = !settings.notify_rich_text" :disabled="!isAdmin" class="relative h-6 w-11 shrink-0 rounded-full transition-colors disabled:opacity-40" :style="{ background: settings.notify_rich_text ? '#06b6d4' : '#94a3b8' }">
            <span class="absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition-all" :style="{ left: settings.notify_rich_text ? '1.4rem' : '0.15rem' }"></span>
          </button>
        </div>
        <label class="block space-y-1.5">
          <span class="block font-medium text-xs" style="color: var(--text-secondary);">企业微信应用消息类型</span>
          <select v-model="settings.wecom_app_format" :disabled="!isAdmin" class="glass-sub w-full rounded-xl px-3 py-2.5 text-xs outline-none focus:border-cyan-500 disabled:opacity-60" style="color: var(--text-main);">
            <option value="text">逐行文本 + emoji —— 一行一个字段，微信和企业微信里都能看（默认）</option>
            <option value="news">图文卡片 news —— 整卡可点直达节点详情，微信里也能看</option>
            <option value="markdown">markdown 引用块 —— 排版最强（字段上色），但微信里显示「暂不支持此消息类型」</option>
          </select>
        </label>
        <label class="block space-y-1.5">
          <span class="block font-medium text-xs" style="color: var(--text-secondary);">面板外链（可选）</span>
          <input v-model="settings.notify_panel_url" :disabled="!isAdmin" maxlength="120" placeholder="https://dev.yilanshuzi.com/pulse" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono text-[11px] outline-none focus:border-cyan-500 disabled:opacity-60" style="color: var(--text-main);" />
        </label>
        <p class="text-[10px] leading-relaxed" style="color: var(--text-faint);">填了面板外链，消息末尾就会带「打开监控面板」，节点相关的告警直达该节点详情。三点注意：① <span class="font-medium" style="color: var(--text-secondary);">微信客户端（微信插件 / 微工作台）只渲染纯文本与图文卡片</span>，markdown 在微信里就是「暂不支持此消息类型，请在企业微信中查看」；② 企业微信 markdown 上限 2048 字节（超长自动截断）而且<span class="font-medium" style="color: var(--text-secondary);">不能 @ 成员</span>；③ 图文卡片的跳转地址是必填项，<span class="font-medium" style="color: var(--text-secondary);">没填面板外链时会自动退回 markdown</span>。富文本被平台拒掉时会自动用纯文本重发一次，不会丢通知；改动要点「保存全部通道」才作用于真实告警。</p>
      </div>

      <div class="grid grid-cols-1 gap-5 lg:grid-cols-2">
        <div v-for="c in channelCards" :key="c.key" class="glass-card flex flex-col justify-between gap-5 rounded-2xl p-6">
          <div class="space-y-4">
            <div class="flex items-start justify-between gap-3">
              <div class="flex items-center gap-3">
                <div class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border" :class="c.wrap">
                  <svg class="h-5 w-5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" :d="c.icon" /></svg>
                </div>
                <div>
                  <h4 class="text-sm font-bold" style="color: var(--text-main);">{{ c.title }}</h4>
                  <p class="text-[11px]" style="color: var(--text-muted);">{{ c.sub }}</p>
                </div>
              </div>
              <span class="flex shrink-0 items-center gap-1.5 text-[11px] font-medium" :class="notifyChannelReady(c.key) ? 'text-emerald-500' : ''" :style="{ color: notifyChannelReady(c.key) ? '' : 'var(--text-faint)' }">
                <span class="h-1.5 w-1.5 rounded-full" :class="notifyChannelReady(c.key) ? 'bg-emerald-500' : 'bg-slate-400'"></span>
                {{ notifyChannelReady(c.key) ? '已配置' : '未配置' }}
              </span>
            </div>

            <div class="space-y-3 text-xs">
              <label v-for="f in c.fields" :key="f.key" class="block space-y-1.5">
                <span class="block font-medium" style="color: var(--text-secondary);">{{ f.label }}</span>
                <input
                  :type="f.type || 'text'"
                  :value="fieldGet(f.key)"
                  @input="fieldSet($event, f.key)"
                  :placeholder="f.ph"
                  :disabled="!isAdmin"
                  class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono text-[11px] outline-none focus:border-cyan-500 disabled:opacity-60"
                  style="color: var(--text-main);"
                />
              </label>
              <p class="text-[10px] leading-relaxed" style="color: var(--text-faint);" v-html="c.tip"></p>
              <div v-if="notifyResults[c.key]" class="break-all text-[10px] leading-relaxed" :style="{ color: notifyResults[c.key].ok ? '#10b981' : '#f43f5e' }">
                {{ notifyResults[c.key].ok ? '✓ ' : '✗ ' }}{{ notifyResults[c.key].detail }}
              </div>
            </div>
          </div>

          <div class="flex items-center justify-between border-t pt-4" style="border-color: var(--header-border);">
            <span class="font-mono text-[10px]" style="color: var(--text-faint);">{{ notifyTesting === c.key ? '正在发送...' : notifyResults[c.key] ? '上次测试已返回' : '支持未保存直接测试' }}</span>
            <div class="flex gap-2">
              <button @click="testNotify(c.key)" :disabled="!notifyChannelReady(c.key) || notifyTesting === c.key || !isAdmin" class="glass-sub rounded-xl px-3.5 py-1.5 text-xs font-semibold transition hover:scale-105 disabled:opacity-40 disabled:hover:scale-100" style="color: var(--text-secondary);">
                {{ notifyTesting === c.key ? '发送中...' : '发送测试' }}
              </button>
              <button @click="saveSettings" :disabled="!isAdmin" class="rounded-xl bg-cyan-500 px-4 py-1.5 text-xs font-semibold text-white transition hover:bg-cyan-400 disabled:opacity-40">保存</button>
            </div>
          </div>
        </div>
      </div>

      <p class="text-[11px]" style="color: var(--text-faint);">推送失败（地址失效、加签不对、超频等）会作为一条 <span class="font-mono">NOTIFY</span> 事件写进「事件流水」，不再只落在服务日志里；同一渠道同一错误 10 分钟内只记一次。</p>
    </div>

    <!-- 规则新增 / 编辑弹窗 -->
    <div v-if="ruleModal" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="closeRuleModal">
      <form @submit.prevent="saveRule" class="glass-card w-full max-w-lg space-y-5 rounded-2xl p-6 shadow-2xl">
        <div class="flex items-center justify-between border-b pb-3" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2">
            <div class="h-2.5 w-2.5 rounded-full bg-cyan-500"></div>
            <h3 class="font-bold text-base" style="color: var(--text-main);">{{ ruleForm.id ? '编辑告警规则' : '新增告警规则' }}</h3>
          </div>
          <button type="button" @click="closeRuleModal" class="text-lg text-slate-400 hover:text-cyan-500">✕</button>
        </div>

        <div class="space-y-4 text-xs">
          <label class="block space-y-1.5">
            <span class="block font-medium" style="color: var(--text-secondary);">规则名称</span>
            <input v-model="ruleForm.name" maxlength="40" placeholder="例如：CPU 持续过高" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
          </label>

          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <label class="space-y-1.5">
              <span class="block font-medium" style="color: var(--text-secondary);">监控指标</span>
              <select v-model="ruleForm.metric" class="glass-sub w-full rounded-xl px-3 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);">
                <option v-for="m in ruleMetrics" :key="m.value" :value="m.value">{{ m.label }}</option>
              </select>
              <span class="block text-[10px]" style="color: var(--text-faint);">{{ ruleMetrics.find(m => m.value === ruleForm.metric)?.hint }}</span>
            </label>

            <label class="space-y-1.5">
              <span class="block font-medium" style="color: var(--text-secondary);">触发阈值（%）</span>
              <input v-model.number="ruleForm.threshold" type="number" min="1" max="100" step="1" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono outline-none focus:border-cyan-500" style="color: var(--text-main);" />
              <span class="block text-[10px]" style="color: var(--text-faint);">达到或超过该值算超标</span>
            </label>

            <label class="space-y-1.5">
              <span class="block font-medium" style="color: var(--text-secondary);">连续触发次数（防抖）</span>
              <input v-model.number="ruleForm.consecutive" type="number" min="1" max="20" step="1" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono outline-none focus:border-cyan-500" style="color: var(--text-main);" />
              <span class="block text-[10px]" style="color: var(--text-faint);">越大越不容易被偶发尖峰误报</span>
            </label>

            <label class="flex items-center justify-between pt-6">
              <span style="color: var(--text-secondary);">创建后立即启用</span>
              <input v-model="ruleForm.enabled" type="checkbox" class="h-4 w-4 accent-cyan-500" />
            </label>
          </div>

          <p v-if="ruleErr" class="rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[11px] text-rose-500">{{ ruleErr }}</p>
        </div>

        <div class="flex justify-end gap-2 border-t pt-4" style="border-color: var(--header-border);">
          <button type="button" @click="closeRuleModal" class="glass-sub rounded-xl px-4 py-2 text-xs font-semibold transition hover:scale-105" style="color: var(--text-secondary);">取消</button>
          <button type="submit" :disabled="savingRule" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110 disabled:opacity-50">
            {{ savingRule ? '保存中...' : (ruleForm.id ? '保存规则' : '创建规则') }}
          </button>
        </div>
      </form>
    </div>
  </section>
</template>
