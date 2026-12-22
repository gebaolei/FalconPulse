<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocationQueryRaw } from 'vue-router'
import { APP_VERSION, BASE, absoluteAppURL } from '../base'
import {
  addUser,
  copyText,
  deleteUser,
  diskEst,
  fetchNodes,
  fetchSettings,
  fetchUsers,
  groups,
  isAdmin,
  newUser,
  nodes,
  notifyChannelTotal,
  notifyConfiguredCount,
  openPwModal,
  saveSettings,
  settings,
  settingsDirty,
  setUserAllowAll,
  setUserRole,
  summary,
  theme,
  toggleTheme,
  toggleUserGroup,
  user,
  users
} from '../store'
import type { ProbeTarget, User } from '../types'

/* --------------------------- 左侧分组导航与 URL 同步 --------------------------- */

type SettingsSection = 'storage' | 'network' | 'users' | 'about'

const route = useRoute()
const router = useRouter()
const section = ref<SettingsSection>('storage')

let applyingQuery = false

function applyQuery() {
  applyingQuery = true
  const s = route.query.section
  const allowed: SettingsSection[] = ['storage', 'network', 'users', 'about']
  const picked = allowed.includes(s as SettingsSection) ? (s as SettingsSection) : 'storage'
  section.value = picked === 'users' && !isAdmin.value ? 'storage' : picked
  window.setTimeout(() => {
    applyingQuery = false
  })
}

function pushQuery() {
  if (applyingQuery) return
  const q: LocationQueryRaw = {}
  if (section.value !== 'storage') q.section = section.value
  router.replace({ query: q }).catch(() => {})
}

watch(section, pushQuery)

onMounted(() => {
  applyQuery()
  fetchSettings().catch(() => {})
  if (isAdmin.value) {
    if (!nodes.value.length) fetchNodes().catch(() => {})
    if (!users.value.length) fetchUsers().catch(() => {})
  }
})

const NAV_DB = 'M4 7v10c0 2.21 3.582 4 8 4s8-1.79 8-4V7M4 7c0 2.21 3.582 4 8 4s8-1.79 8-4M4 7c0-2.21 3.582-4 8-4s8 1.79 8 4'
const NAV_NET = 'M21 12a9 9 0 01-9 9m9-9a9 9 0 00-9-9m9 9H3m9 9a9 9 0 01-9-9m9 9c1.657 0 3-4.03 3-9s-1.343-9-3-9m0 18c-1.657 0-3-4.03-3-9s1.343-9 3-9'
const NAV_USERS = 'M17 20h5v-2a3 3 0 00-5.356-1.857M17 20H7m10 0v-2c0-.656-.126-1.283-.356-1.857M7 20H2v-2a3 3 0 015.356-1.857M7 20v-2c0-.656.126-1.283.356-1.857m0 0a5.002 5.002 0 019.288 0M15 7a3 3 0 11-6 0 3 3 0 016 0z'
const NAV_INFO = 'M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z'

const navDefs = computed<{ key: SettingsSection; label: string; icon: string }[]>(() => {
  const items = [
    { key: 'storage' as SettingsSection, label: '存储与保留', icon: NAV_DB },
    { key: 'network' as SettingsSection, label: '采集与网络', icon: NAV_NET }
  ]
  if (isAdmin.value) items.push({ key: 'users' as SettingsSection, label: '成员与权限', icon: NAV_USERS })
  items.push({ key: 'about' as SettingsSection, label: '系统信息', icon: NAV_INFO })
  return items
})

function goAlertRules() {
  router.push({ path: '/alerts', query: { tab: 'rules' } }).catch(() => {})
}

function goAlertChannels() {
  router.push({ path: '/alerts', query: { tab: 'channels' } }).catch(() => {})
}

/* --------------------------------- 采集与网络 --------------------------------- */

// Agent 回连基础地址（含统一 URL 前缀），与一键安装脚本同源
const agentServerURL = computed(() => absoluteAppURL(''))

/* ------------------------------- 三网探测目标管理 ------------------------------- */

function addProbeTarget() {
  if (!isAdmin.value) return
  const list: ProbeTarget[] = Array.isArray(settings.value.probe_targets)
    ? settings.value.probe_targets
    : []
  const id = `t_${Date.now().toString(36)}`
  settings.value.probe_targets = [
    ...list,
    { id, name: '新目标', type: 'tcp', target: '', enabled: true }
  ]
}

function removeProbeTarget(idx: number) {
  if (!isAdmin.value) return
  settings.value.probe_targets = settings.value.probe_targets.filter((_, i) => i !== idx)
}

function resetDefaultProbeTargets() {
  if (!isAdmin.value) return
  settings.value.probe_interval_sec = 300
  settings.value.probe_count = 4
  settings.value.probe_timeout_ms = 2000
  settings.value.probe_targets = [
    { id: 'ct', name: '电信', type: 'tcp', target: 'sh-ct-v4.ip.zstaticcdn.com:80', enabled: true },
    { id: 'cu', name: '联通', type: 'tcp', target: 'sh-cu-v4.ip.zstaticcdn.com:80', enabled: true },
    { id: 'cm', name: '移动', type: 'tcp', target: 'sh-cm-v4.ip.zstaticcdn.com:80', enabled: true }
  ]
}
const installURL = computed(() => absoluteAppURL('/install.sh'))
const installCmdSample = computed(() => `curl -fsSL ${installURL.value} | sudo bash -s -- <NODE_TOKEN>`)
const agentBin = (arch: 'amd64' | 'arm64') => absoluteAppURL(`/downloads/falconpulse-agent-linux-${arch}`)

const collectorFacts = [
  { label: 'Agent 上报间隔', value: '10 秒', hint: 'WS 长连接，指数退避重连' },
  { label: '离线判定', value: '读超时 35 秒', hint: '跨境弱网下再叠加下方宽限期' },
  { label: '虚拟网卡与临时挂载', value: '已自动过滤', hint: 'docker0 / veth* / tmpfs / snap 等不进看板' },
  { label: '磁盘明细', value: '按挂载点入库', hint: '详情页可逐个挂载点切换曲线' }
]

/* ---------------------------------- 系统信息 ---------------------------------- */

const localTime = computed(() => {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || '浏览器默认'
    return `${tz} · ${new Date().toLocaleString('zh-CN', { hour12: false })}`
  } catch {
    return new Date().toLocaleString('zh-CN', { hour12: false })
  }
})

const aboutCards = computed(() => [
  { label: '界面版本', value: `v${APP_VERSION}`, hint: '与后端同仓构建，单二进制内嵌', accent: '' },
  { label: '数据库引擎', value: 'SQLite 3（WAL）', hint: '零外部依赖，单文件备份即可', accent: 'text-emerald-500' },
  { label: '纳管节点', value: `${nodes.value.length} 台`, hint: `${summary.value.online} 在线 · ${summary.value.offline} 离线`, accent: '' },
  { label: '已接入通知通道', value: `${notifyConfiguredCount.value} / ${notifyChannelTotal}`, hint: '在「告警中心 → 通知通道」配置与测试', accent: notifyConfiguredCount.value ? 'text-emerald-500' : 'text-amber-500' },
  { label: 'URL 前缀', value: BASE || '/', hint: '启动参数 -base-path / FP_BASE_PATH，切换无需重构前端', accent: '' },
  { label: '数据保留', value: `${settings.value.raw_retain_days} / ${settings.value.agg_retain_days} 天`, hint: '30s 原始表 / 5m 聚合表', accent: '' },
  { label: '容量预估', value: `~${diskEst.value.totalMB} MB`, hint: `按 ${diskEst.value.count} 台节点估算`, accent: 'text-cyan-500' },
  { label: '当前登录', value: user.value?.username || '-', hint: user.value?.role === 'admin' ? '管理员：可改全部配置' : '只读成员：设置项不可修改', accent: '' }
])

/* --------------------------------- 成员与权限 --------------------------------- */

// 成员可勾选的分组：来自已知节点的全部分组 + 该成员已授权但暂无节点的分组
function memberGroups(u: User): string[] {
  const set = new Set<string>(groups.value)
  ;(u.allowed_groups || []).forEach(g => set.add(g))
  return Array.from(set).sort((a, b) => a.localeCompare(b, 'zh-Hans-CN'))
}

const chipBase = 'rounded-lg px-2 py-1 text-[10px] font-medium glass-sub transition hover:scale-105 disabled:opacity-50'
const groupOn = (u: User, g: string) => !u.allow_all_groups && (u.allowed_groups || []).includes(g)
</script>

<template>
  <section class="space-y-5">
    <!-- 页头 -->
    <div class="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
      <div>
        <h2 class="text-xl font-bold tracking-tight" style="color: var(--text-main);">系统设置</h2>
        <p class="mt-1 text-xs" style="color: var(--text-muted);">管理 SQLite 存储保留策略、采集网络与账号权限；告警规则与通知通道请前往「告警中心」。</p>
      </div>
      <div class="flex items-center gap-2 text-[11px]" style="color: var(--text-faint);">
        <span v-if="settingsDirty" class="font-semibold" style="color: #f59e0b;">● 有未保存的修改</span>
        <span class="glass-sub rounded-lg px-2 py-1 font-mono">{{ theme === 'dark' ? '暗黑模式' : '明亮模式' }}</span>
      </div>
    </div>

    <div class="grid grid-cols-1 gap-6 lg:grid-cols-12">
      <!-- 分组导航（移动端为横向 chips） -->
      <aside class="lg:col-span-3">
        <div class="flex gap-1.5 overflow-x-auto pb-1 lg:flex-col lg:gap-1 lg:overflow-visible lg:pb-0">
          <button
            v-for="n in navDefs"
            :key="n.key"
            @click="section = n.key"
            class="flex w-full shrink-0 items-center gap-2.5 rounded-xl px-3.5 py-2.5 text-left text-xs transition"
            :class="section === n.key ? 'bg-sky-500/15 font-semibold text-sky-600 dark:bg-slate-800 dark:text-white' : 'font-medium transition hover:bg-slate-500/10'"
            :style="{ color: section === n.key ? '' : 'var(--text-muted)' }"
          >
            <svg class="h-4 w-4 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" :d="n.icon" /></svg>
            <span class="whitespace-nowrap">{{ n.label }}</span>
          </button>

          <div class="hidden lg:mt-4 lg:block">
            <button @click="goAlertRules" class="glass-sub w-full rounded-xl px-3.5 py-2 text-left text-[11px] transition hover:border-cyan-500/40" style="color: var(--text-muted);">
              <span>配置告警规则与通知</span>
              <span class="ml-2 text-cyan-500">→</span>
            </button>
          </div>
        </div>
      </aside>

      <!-- 右侧表单区 -->
      <div class="lg:col-span-9">
        <!-- 分组 1：存储与保留 -->
        <div v-show="section === 'storage'" class="glass-card space-y-6 rounded-2xl p-6">
          <div class="border-b pb-4" style="border-color: var(--header-border);">
            <h3 class="font-bold text-base" style="color: var(--text-main);">数据保留期与容量预估</h3>
            <p class="text-xs mt-0.5" style="color: var(--text-muted);">保存后立即写入 SQLite WAL，并自动触发一次过期数据清理。</p>
          </div>

          <div class="space-y-5">
            <div class="space-y-2">
              <div class="flex justify-between text-xs font-mono">
                <span class="font-medium" style="color: var(--text-secondary);">30s 细粒度原始表保留天数 (metrics_raw)</span>
                <span class="text-sm font-bold text-cyan-500">{{ settings.raw_retain_days }} 天</span>
              </div>
              <input v-model.number="settings.raw_retain_days" :disabled="!isAdmin" type="range" min="1" max="30" step="1" class="h-1.5 w-full cursor-pointer appearance-none rounded-lg accent-cyan-500" style="background-color: var(--track-bg);" />
              <p class="text-[11px]" style="color: var(--text-muted);">查询 1h / 6h / 24h / 7d 自动路由至此表，保障秒级细腻曲线。</p>
            </div>

            <div class="space-y-2 border-t pt-5" style="border-color: var(--header-border);">
              <div class="flex justify-between text-xs font-mono">
                <span class="font-medium" style="color: var(--text-secondary);">5m 降采样聚合表保留天数 (metrics_5m)</span>
                <span class="text-sm font-bold text-cyan-500">{{ settings.agg_retain_days }} 天</span>
              </div>
              <input v-model.number="settings.agg_retain_days" :disabled="!isAdmin" type="range" min="7" max="365" step="7" class="h-1.5 w-full cursor-pointer appearance-none rounded-lg accent-cyan-500" style="background-color: var(--track-bg);" />
              <p class="text-[11px]" style="color: var(--text-muted);">查询 30d / 90d 自动路由至聚合表，查询飞速无卡顿。</p>
            </div>

            <div class="rounded-xl border border-cyan-500/20 bg-cyan-500/5 p-4 space-y-2.5">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex items-center gap-2">
                  <span class="text-xs font-semibold text-cyan-600 dark:text-cyan-400">SQLite 磁盘容量动态预估</span>
                  <span class="glass-sub rounded px-1.5 py-0.5 font-mono text-[11px]" style="color: var(--text-muted);">按 {{ diskEst.count }} 台节点</span>
                </div>
                <span class="font-mono text-base font-bold text-cyan-500">~{{ diskEst.totalMB }} MB</span>
              </div>
              <div class="flex h-2 overflow-hidden rounded-full" style="background-color: var(--track-bg);">
                <div class="bg-cyan-500 transition-all duration-300" :style="{ width: diskEst.rawPct + '%' }"></div>
                <div class="bg-blue-600 transition-all duration-300" :style="{ width: diskEst.aggPct + '%' }"></div>
              </div>
              <div class="flex justify-between text-[11px] font-mono" style="color: var(--text-muted);">
                <span>30s 原始表: ~{{ diskEst.rawMB }} MB</span>
                <span>5m 聚合表: ~{{ diskEst.aggMB }} MB</span>
              </div>
              <p class="text-[11px]" style="color: var(--text-faint);">告警事件流水暂不按天数清理，接口单次返回最近 100 条。</p>
            </div>
          </div>

          <div v-if="isAdmin" class="flex flex-wrap items-center justify-between gap-3 border-t pt-4" style="border-color: var(--header-border);">
            <span class="text-[11px]" style="color: var(--text-faint);">保留期越短越省磁盘，但会丢失长周期回溯精度。</span>
            <button @click="saveSettings" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110">保存存储设置</button>
          </div>
        </div>

        <!-- 分组 2：采集与网络 -->
        <div v-show="section === 'network'" class="glass-card space-y-6 rounded-2xl p-6">
          <div class="border-b pb-4" style="border-color: var(--header-border);">
            <h3 class="font-bold text-base" style="color: var(--text-main);">采集与网络</h3>
            <p class="text-xs mt-0.5" style="color: var(--text-muted);">探针 Agent 的回连地址与全局探测参数；地址已自动带上统一 URL 前缀。</p>
          </div>

          <div class="space-y-5 text-xs">
            <div class="space-y-1.5">
              <span class="block font-medium" style="color: var(--text-secondary);">探针上报基础地址（Agent 启动参数 -server）</span>
              <div class="flex gap-2">
                <input :value="agentServerURL" readonly class="glass-sub min-w-0 flex-1 rounded-xl px-3.5 py-2.5 font-mono text-[11px] outline-none" style="color: var(--text-main);" />
                <button @click="copyText(agentServerURL, '回连地址已复制')" class="glass-sub shrink-0 rounded-xl px-3.5 py-2.5 font-semibold transition hover:scale-105" style="color: var(--text-secondary);">复制</button>
              </div>
              <p class="text-[11px]" style="color: var(--text-muted);">Nginx 只写一条 <span class="font-mono">location /pulse/</span> 反代即可，无需 rewrite。</p>
            </div>

            <div class="space-y-1.5 border-t pt-5" style="border-color: var(--header-border);">
              <span class="block font-medium" style="color: var(--text-secondary);">一键安装 / 原地升级命令（把 &lt;NODE_TOKEN&gt; 换成节点 Token）</span>
              <div class="flex gap-2">
                <input :value="installCmdSample" readonly class="glass-sub min-w-0 flex-1 rounded-xl px-3.5 py-2.5 font-mono text-[11px] outline-none" style="color: var(--text-main);" />
                <button @click="copyText(installCmdSample, '安装命令已复制')" class="glass-sub shrink-0 rounded-xl px-3.5 py-2.5 font-semibold transition hover:scale-105" style="color: var(--text-secondary);">复制</button>
              </div>
              <div class="flex flex-wrap items-center gap-2 pt-1">
                <span class="text-[11px]" style="color: var(--text-faint);">Agent 二进制直链：</span>
                <a :href="agentBin('amd64')" class="glass-sub rounded-lg px-2.5 py-1 font-mono text-[11px] text-cyan-500 transition hover:scale-105">linux-amd64</a>
                <a :href="agentBin('arm64')" class="glass-sub rounded-lg px-2.5 py-1 font-mono text-[11px] text-cyan-500 transition hover:scale-105">linux-arm64</a>
                <button @click="copyText(installURL, '安装脚本地址已复制')" class="text-[11px] font-semibold text-cyan-500 transition hover:underline">复制 install.sh 地址</button>
              </div>
              <p class="text-[11px]" style="color: var(--text-muted);">脚本会先下载临时文件再 <span class="font-mono">mv -f</span> 原子替换，因此同一条命令也用于升级，不会出现 Text file busy。</p>
            </div>

            <div class="flex items-center justify-between border-t pt-5" style="border-color: var(--header-border);">
              <div class="pr-4">
                <div class="text-sm font-semibold" style="color: var(--text-main);">纯内网环境公网 IP 嗅探兜底</div>
                <div class="mt-0.5 text-[11px]" style="color: var(--text-muted);">无反向代理透传真实 IP 时，低频向外部服务探测公网出口地址作为兜底；关闭后完全不外呼。</div>
              </div>
              <label class="relative inline-flex shrink-0 cursor-pointer items-center">
                <input v-model="settings.public_ip_probe" :disabled="!isAdmin" type="checkbox" class="peer sr-only" />
                <div class="peer h-6 w-11 rounded-full bg-slate-300 after:absolute after:left-[2px] after:top-[2px] after:h-5 after:w-5 after:rounded-full after:bg-white after:transition-all peer-checked:bg-cyan-500 peer-checked:after:translate-x-full dark:bg-slate-800"></div>
              </label>
            </div>

            <div class="border-t pt-5" style="border-color: var(--header-border);">
              <label class="block text-sm font-semibold" style="color: var(--text-main);">公网 IP 探测地址（可选）</label>
              <input v-model="settings.public_ip_source" :disabled="!isAdmin" type="text" placeholder="留空即用内置候选：api.ipify.org → ipv4.icanhazip.com → ipinfo.io/ip → myip.ipip.net" class="glass-sub mt-2 w-full rounded-xl px-3.5 py-2.5 font-mono text-[11px] outline-none" style="color: var(--text-main);" />
              <p class="pt-1 text-[11px]" style="color: var(--text-muted);">候选源按顺序逐个试，谁先返回合法公网地址就用谁 —— 国内机器上常见的情况是 api.ipify.org 连不通，会自动落到后面的源。填了则优先试你填的地址（比如内网自建的 <span class="font-mono">/ip</span> 服务）。响应里混着中文说明也能识别，私网 / 回环 / 链路本地地址会被拒掉。成功后缓存 6 小时，全部失败则 10 分钟内不再重试（不会每 2 秒白打一轮）。<span class="font-semibold">这一项与上面的开关都要重启服务才生效。</span></p>
            </div>

            <div class="border-t pt-5" style="border-color: var(--header-border);">
              <label class="block text-sm font-semibold" style="color: var(--text-main);">Agent 升级的 GitHub 兜底仓库</label>
              <input v-model="settings.agent_github_repo" :disabled="!isAdmin" type="text" placeholder="gebaolei/FalconPulse（留空 = 只从自己服务器下载）" class="glass-sub mt-2 w-full rounded-xl px-3.5 py-2.5 font-mono text-[11px] outline-none" style="color: var(--text-main);" />
              <p class="pt-1 text-[11px]" style="color: var(--text-muted);">界面「一键升级」时 Agent 按 <span class="font-mono">自己服务器 → GitHub Release → 自己服务器（不设熔断）</span> 的顺序试：境内机器拉自己服务器是 MB/s 级，第一发就中；境外机器拉国内服务器只有几 KB/s，20 秒内平均低于 50KB/s 就换 GitHub CDN（那边是 MB/s 级）。下载地址按 <span class="font-mono">v版本号/文件名</span> 拼，sha256 始终按服务端清单校验 —— 对不上（比如 <span class="font-mono">data/bin</span> 是本地编译的）会自动换回服务端，不会装错包。填 <span class="font-mono">owner/repo</span>，直接粘仓库主页地址也会洗干净。</p>
            </div>

            <div class="border-t pt-5 space-y-4" style="border-color: var(--header-border);">
              <div class="flex flex-wrap items-start justify-between gap-2">
                <div>
                  <div class="text-sm font-semibold" style="color: var(--text-main);">三网延迟与丢包探测</div>
                  <p class="mt-0.5 text-[11px]" style="color: var(--text-muted);">全局统一维护目标列表，再在「编辑节点」中按需开启探测开关。保存后立即下发给本机与在线 Agent，无需重启。<span class="font-semibold">推荐使用 TCPing</span>（免特权、不怕禁 Ping）；ICMP 在 Linux 非 root 下可能需 <span class="font-mono">cap_net_raw</span>。</p>
                </div>
                <div v-if="isAdmin" class="flex shrink-0 items-center gap-2">
                  <button type="button" @click="resetDefaultProbeTargets" class="glass-sub rounded-lg px-2.5 py-1.5 text-[11px] font-medium transition hover:border-cyan-500/40 hover:text-cyan-500" style="color: var(--text-secondary);">恢复默认三网</button>
                  <button type="button" @click="addProbeTarget" class="rounded-lg bg-cyan-500/15 px-2.5 py-1.5 text-[11px] font-semibold text-cyan-600 transition hover:bg-cyan-500/25 dark:text-cyan-400">+ 添加目标</button>
                </div>
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <label class="block space-y-1">
                  <span class="text-[11px] font-medium" style="color: var(--text-secondary);">探测间隔（秒）</span>
                  <input v-model.number="settings.probe_interval_sec" :disabled="!isAdmin" type="number" min="15" max="3600" class="glass-sub w-full rounded-xl px-3 py-2 font-mono text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
                </label>
                <label class="block space-y-1">
                  <span class="text-[11px] font-medium" style="color: var(--text-secondary);">每轮发包数</span>
                  <input v-model.number="settings.probe_count" :disabled="!isAdmin" type="number" min="1" max="10" class="glass-sub w-full rounded-xl px-3 py-2 font-mono text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
                </label>
                <label class="block space-y-1">
                  <span class="text-[11px] font-medium" style="color: var(--text-secondary);">单包超时（ms）</span>
                  <input v-model.number="settings.probe_timeout_ms" :disabled="!isAdmin" type="number" min="200" max="10000" step="100" class="glass-sub w-full rounded-xl px-3 py-2 font-mono text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
                </label>
              </div>

              <div class="space-y-2">
                <div v-if="!settings.probe_targets?.length" class="glass-sub rounded-xl px-4 py-3 text-[11px]" style="color: var(--text-muted);">
                  当前没有配置探测目标；点击右上角「+ 添加目标」或「恢复默认三网」。
                </div>
                <div
                  v-for="(t, idx) in settings.probe_targets"
                  :key="t.id || idx"
                  class="glass-sub flex flex-wrap items-center gap-2 rounded-xl p-2.5"
                >
                  <label class="inline-flex shrink-0 cursor-pointer items-center" :title="t.enabled ? '已启用' : '已停用'">
                    <input v-model="t.enabled" :disabled="!isAdmin" type="checkbox" class="h-4 w-4 accent-cyan-500" />
                  </label>
                  <input v-model="t.name" :disabled="!isAdmin" type="text" placeholder="名称（如 电信）" class="glass-sub w-24 shrink-0 rounded-lg px-2.5 py-1.5 text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
                  <select v-model="t.type" :disabled="!isAdmin" class="glass-sub w-24 shrink-0 rounded-lg px-2 py-1.5 font-mono text-[11px] outline-none focus:border-cyan-500" style="color: var(--text-main);">
                    <option value="tcp">TCPing</option>
                    <option value="icmp">ICMP</option>
                  </select>
                  <input v-model="t.target" :disabled="!isAdmin" type="text" :placeholder="t.type === 'icmp' ? 'IP 或域名' : 'host:port（默认 :80）'" class="glass-sub min-w-[10rem] flex-1 rounded-lg px-2.5 py-1.5 font-mono text-[11px] outline-none focus:border-cyan-500" style="color: var(--text-main);" />
                  <button
                    v-if="isAdmin"
                    type="button"
                    @click="removeProbeTarget(idx)"
                    title="删除该目标"
                    class="shrink-0 rounded-lg px-2 py-1 text-xs text-slate-400 transition hover:bg-rose-500/10 hover:text-rose-500"
                  >✕</button>
                </div>
              </div>
              <p class="text-[11px]" style="color: var(--text-faint);">默认目标使用社区公益 TCPing 域名（<span class="font-mono">*.ip.zstaticcdn.com:80</span>），默认探测间隔 300s（5 分钟）；如失效可直接替换为其他省份或自有节点。</p>
            </div>

            <div class="grid grid-cols-1 gap-3 border-t pt-5 sm:grid-cols-2" style="border-color: var(--header-border);">
              <div v-for="f in collectorFacts" :key="f.label" class="glass-sub rounded-xl p-3.5 space-y-1">
                <span class="text-[11px]" style="color: var(--text-faint);">{{ f.label }}</span>
                <p class="font-mono text-sm font-bold" style="color: var(--text-main);">{{ f.value }}</p>
                <p class="text-[11px]" style="color: var(--text-muted);">{{ f.hint }}</p>
              </div>
            </div>
            <p class="text-[11px]" style="color: var(--text-faint);">以上采集参数随 Agent 内置固定，改动需重新编译 Agent；离线判定阈值 = 服务端读超时 35s + 告警中心的离线宽限期。</p>

            <div v-if="isAdmin" class="flex justify-end border-t pt-4" style="border-color: var(--header-border);">
              <button @click="saveSettings" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110">保存网络设置</button>
            </div>
          </div>
        </div>

        <!-- 分组 3：成员与权限 -->
        <div v-if="isAdmin" v-show="section === 'users'" class="glass-card space-y-5 rounded-2xl p-6">
          <div class="flex flex-wrap items-start justify-between gap-3 border-b pb-4" style="border-color: var(--header-border);">
            <div>
              <h3 class="font-bold text-base" style="color: var(--text-main);">团队成员与权限</h3>
              <p class="text-xs mt-0.5" style="color: var(--text-muted);">Admin 可增删改全部资源；Viewer 只读，可按分组粒度收窄可见节点（默认全部可见）。</p>
            </div>
            <span class="glass-sub shrink-0 rounded-lg px-2.5 py-1 font-mono text-[10px]" style="color: var(--text-muted);">{{ users.length }} 个账号</span>
          </div>

          <div class="glass-sub rounded-xl p-3.5 space-y-2.5">
            <span class="text-[10px] font-semibold uppercase tracking-wider" style="color: var(--text-faint);">添加新成员</span>
            <div class="flex flex-wrap gap-2">
              <input v-model="newUser.username" placeholder="用户名" class="glass-sub min-w-[8rem] flex-1 rounded-xl px-3.5 py-2 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
              <input v-model="newUser.password" type="password" placeholder="密码(≥ 6 位)" class="glass-sub min-w-[8rem] flex-1 rounded-xl px-3.5 py-2 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
              <select v-model="newUser.role" class="glass-sub rounded-xl px-3 py-2 outline-none" style="color: var(--text-main);">
                <option value="viewer">Viewer 只读</option>
                <option value="admin">Admin 管理员</option>
              </select>
              <button @click="addUser" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-4 py-2 font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110 active:scale-95">添加</button>
            </div>
            <p class="text-[10px]" style="color: var(--text-faint);">新成员默认可见全部分组，添加后在下方按分组收窄即可。</p>
          </div>

          <div class="space-y-3">
            <div v-for="u in users" :key="u.id" class="glass-sub rounded-xl p-3.5 space-y-3">
              <div class="flex flex-wrap items-center gap-2">
                <span class="max-w-[12rem] truncate text-sm font-bold" style="color: var(--text-main);">{{ u.username }}</span>
                <span v-if="u.id === user?.id" class="rounded-full bg-emerald-500/10 px-2 py-0.5 text-[10px] font-semibold text-emerald-500">当前登录</span>

                <div class="ml-auto flex items-center gap-0.5 rounded-lg p-0.5" style="background: rgba(148, 163, 184, 0.12);">
                  <button @click="setUserRole(u, 'admin')" class="rounded-md px-2 py-1 transition" :class="u.role === 'admin' ? 'bg-cyan-500/15 font-bold text-cyan-500' : ''" :style="{ color: u.role === 'admin' ? '' : 'var(--text-muted)' }">管理员</button>
                  <button @click="setUserRole(u, 'viewer')" class="rounded-md px-2 py-1 transition" :class="u.role === 'viewer' ? 'bg-slate-500/15 font-bold' : ''" :style="{ color: u.role === 'viewer' ? 'var(--text-secondary)' : 'var(--text-muted)' }">只读</button>
                </div>

                <button @click="openPwModal(u)" class="rounded-lg px-2 py-1 text-[11px] font-semibold transition hover:scale-105" style="color: var(--text-secondary);">重置密码</button>
                <button v-if="u.id !== user?.id" @click="deleteUser(u)" class="text-[11px] font-semibold text-rose-500 transition hover:scale-105">删除</button>
              </div>

              <div v-if="u.role === 'viewer'" class="space-y-2">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <span class="text-[10px] font-semibold uppercase tracking-wider" style="color: var(--text-faint);">可查看的分组</span>
                  <button @click="setUserAllowAll(u, !u.allow_all_groups)" class="text-[10px] font-semibold transition hover:underline">
                    <span v-if="u.allow_all_groups" style="color: var(--text-muted);">全部可见 · 改为按分组</span>
                    <span v-else class="text-cyan-500">按分组授权中 · 恢复全部</span>
                  </button>
                </div>
                <div class="flex flex-wrap gap-1.5">
                  <button @click="setUserAllowAll(u, true)" :disabled="u.allow_all_groups" :class="[chipBase, u.allow_all_groups ? 'ring-1 ring-cyan-400/60 font-bold' : '']" :style="{ color: u.allow_all_groups ? '#06b6d4' : 'var(--text-muted)' }">全部</button>
                  <button
                    v-for="g in memberGroups(u)"
                    :key="g"
                    @click="toggleUserGroup(u, g)"
                    :title="groupOn(u, g) ? '点击取消该分组' : '点击授权该分组（自动切换为按分组授权）'"
                    :class="[chipBase, groupOn(u, g) ? 'ring-1 ring-cyan-400/60 font-bold' : '']"
                    :style="{ color: groupOn(u, g) ? '#06b6d4' : 'var(--text-muted)' }"
                  >{{ g }}<span v-if="groupOn(u, g)" class="ml-1">✓</span></button>
                </div>
                <p class="text-[10px]" style="color: var(--text-faint);">
                  {{ u.allow_all_groups ? '不过滤分组，看板 / 详情 / 告警与 WS 推送均为全量。' : (u.allowed_groups || []).length ? '未勾选的分组对看板、详情、历史、告警与实时推送均不可见。' : '未勾选任何分组：该账号登录后看不到任何节点。' }}
                </p>
              </div>
              <p v-else class="text-[10px]" style="color: var(--text-faint);">管理员可见全部分组与系统设置，无需分组授权。</p>
            </div>
          </div>
        </div>

        <!-- 分组 4：系统信息 -->
        <div v-show="section === 'about'" class="glass-card space-y-5 rounded-2xl p-6">
          <div class="border-b pb-4" style="border-color: var(--header-border);">
            <h3 class="font-bold text-base" style="color: var(--text-main);">系统信息</h3>
            <p class="text-xs mt-0.5" style="color: var(--text-muted);">当前 falconPulse 实例的运行状态与环境概览。</p>
          </div>

          <div class="grid grid-cols-1 gap-3 text-xs sm:grid-cols-2 lg:grid-cols-4">
            <div v-for="c in aboutCards" :key="c.label" class="glass-sub space-y-1 rounded-xl p-3.5">
              <span style="color: var(--text-faint);">{{ c.label }}</span>
              <p class="font-mono text-sm font-bold" :class="c.accent" :style="{ color: c.accent ? '' : 'var(--text-main)' }">{{ c.value }}</p>
              <p class="text-[11px] leading-relaxed" style="color: var(--text-muted);">{{ c.hint }}</p>
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3 border-t pt-4" style="border-color: var(--header-border);">
            <div class="space-y-1 text-[11px]" style="color: var(--text-muted);">
              <p>界面主题：<span class="font-mono">{{ theme === 'dark' ? '暗黑' : '明亮' }}</span> · 本地时间：{{ localTime }}</p>
              <p>单二进制交付：前端已内嵌进 Go 程序，备份 <span class="font-mono">falconpulse.db</span> 即等于备份全部历史数据。</p>
            </div>
            <div class="flex gap-2">
              <button @click="toggleTheme" class="glass-sub rounded-xl px-3.5 py-2 text-xs font-semibold transition hover:scale-105" style="color: var(--text-secondary);">切换明亮 / 暗黑</button>
              <button @click="goAlertChannels" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-3.5 py-2 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110">前往通知通道</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
