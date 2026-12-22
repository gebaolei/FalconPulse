<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import { navLoading } from './router'
import {
  accountModal,
  addNodeForm,
  checkingAuth,
  checkAuth,
  closeAccountModal,
  cmdModalNode,
  confirmState,
  copyText,
  createdCmd,
  createNode,
  copyCmd,
  doLogin,
  doLogout,
  editErr,
  editNodeForm,
  initTheme,
  isAdmin,
  loginErr,
  loginForm,
  navItems,
  openAccountModal,
  openAddModal,
  profileErr,
  profileForm,
  pwErr,
  pwForm,
  pwModalUser,
  activeIssueCount,
  resolveConfirm,
  restrictedViewer,
  saveProfile,
  savingPw,
  saveUserPassword,
  savingProfile,
  savingNode,
  saveEditNode,
  selectedNode,
  showAddModal,
  showEditModal,
  theme,
  toastState,
  toggleTheme,
  user,
  wsConnected,
  closeWS
} from './store'
import { nodeDeployCmd } from './display'

const route = useRoute()
const router = useRouter()

const showLoginPw = ref(false)

/** 当前高亮的导航项（由路由推导，不再依赖本地 tab 状态） */
const activeKey = computed(() => {
  const name = String(route.name || 'board')
  return name === 'detail' ? 'detail' : name === 'alerts' ? 'alerts' : name === 'settings' ? 'settings' : 'board'
})

const detailPath = computed(() =>
  selectedNode.value ? `/nodes/${selectedNode.value.id}` : '/nodes'
)

function navTo(key: string) {
  if (key === 'detail') {
    if (!selectedNode.value) return
    router.push(detailPath.value)
    return
  }
  const item = navItems.find(n => n.key === key)
  if (item) router.push(item.path)
}

const closeAddModal = () => { showAddModal.value = false }
const closeEditModal = () => { showEditModal.value = false }
const closeCmdModal = () => { cmdModalNode.value = null }
const closePwModal = () => { pwModalUser.value = null }

/** 全局 Esc 键监听：快速关闭最上层的弹窗 */
function onGlobalKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (confirmState.value?.open) {
    resolveConfirm(false)
    return
  }
  if (cmdModalNode.value) { closeCmdModal(); return }
  if (showAddModal.value) { closeAddModal(); return }
  if (showEditModal.value) { closeEditModal(); return }
  if (accountModal.value) { closeAccountModal(); return }
  if (pwModalUser.value) { closePwModal(); return }
  if (accountMenu.value) { accountMenu.value = false }
}

/** 右上角账号下拉菜单开关（选中项时先收起再执行） */
const accountMenu = ref(false)
const avatarLetter = computed(() => (user.value?.username || 'F').trim().slice(0, 1).toUpperCase())

function pickAccountMenu(action: 'password' | 'logout') {
  accountMenu.value = false
  if (action === 'password') openAccountModal()
  else doLogout()
}

onMounted(() => {
  initTheme()
  checkAuth()
  window.addEventListener('keydown', onGlobalKeydown)
})

// 卸载时关闭 WebSocket，避免路由热更新重复连接
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKeydown)
  closeWS()
})
</script>

<template>
  <!-- 背景点缀层（网格 + 极光光斑 + 顶部光晕 + 角落点阵） -->
  <div class="fp-bg" aria-hidden="true">
    <div class="fp-bg-grid"></div>
    <div class="fp-bg-spot"></div>
    <div class="fp-aurora fp-aurora-1"></div>
    <div class="fp-aurora fp-aurora-2"></div>
    <div class="fp-aurora fp-aurora-3"></div>
    <div class="fp-aurora fp-aurora-4"></div>
    <div class="fp-bg-dots"></div>
    <div class="fp-bg-hatch"></div>
  </div>

  <!-- 路由 / 分包懒加载顶部进度条 -->
  <div v-if="navLoading" class="fp-nav-progress" aria-hidden="true"></div>

  <div v-if="checkingAuth" class="flex min-h-screen items-center justify-center text-xs font-mono" style="color: var(--text-muted);">
    <div class="flex items-center gap-2">
      <span class="h-2 w-2 animate-ping rounded-full bg-cyan-500"></span>
      正在载入控制台...
    </div>
  </div>

  <!-- 登录界面 (毛玻璃卡片风格) -->
  <div v-else-if="!user" class="flex min-h-screen items-center justify-center p-4">
    <form @submit.prevent="doLogin" class="glass-card w-full max-w-sm space-y-5 rounded-3xl p-8 shadow-2xl">
      <div class="flex items-center gap-3">
        <div class="flex h-10 w-10 items-center justify-center rounded-2xl bg-gradient-to-br from-cyan-500 to-blue-600 text-sm font-bold text-white shadow-lg shadow-cyan-500/30">
          FP
        </div>
        <div>
          <h1 class="text-base font-bold tracking-tight" style="color: var(--text-main);">falconPulse</h1>
          <p class="text-xs" style="color: var(--text-muted);">轻量级团队服务器探针控制台</p>
        </div>
      </div>

      <div class="space-y-3.5 text-xs">
        <label class="block space-y-1">
          <span class="font-medium" style="color: var(--text-secondary);">用户名</span>
          <input v-model="loginForm.username" type="text" required placeholder="管理员或团队成员账号" class="glass-sub w-full rounded-xl px-3.5 py-2.5 text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
        </label>
        <label class="block space-y-1">
          <span class="font-medium" style="color: var(--text-secondary);">密码</span>
          <div class="relative">
            <input v-model="loginForm.password" :type="showLoginPw ? 'text' : 'password'" required placeholder="默认 admin123" class="glass-sub w-full rounded-xl pl-3.5 pr-9 py-2.5 text-xs outline-none focus:border-cyan-500" style="color: var(--text-main);" />
            <button type="button" @click="showLoginPw = !showLoginPw" class="absolute right-2.5 top-2.5 p-0.5 text-slate-400 hover:text-cyan-500 transition" :title="showLoginPw ? '隐藏密码' : '显示密码'">
              <svg v-if="showLoginPw" class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13.875 18.825A10.05 10.05 0 0112 19c-4.478 0-8.268-2.943-9.543-7a9.97 9.97 0 011.563-3.029m5.858.908a3 3 0 114.243 4.243M9.878 9.878l4.242 4.242M9.88 9.88l-3.29-3.29m7.532 7.532l3.29 3.29M3 3l18 18"/></svg>
              <svg v-else class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 12a3 3 0 11-6 0 3 3 0 016 0z"/><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M2.458 12C3.732 7.943 7.523 5 12 5c4.478 0 8.268 2.943 9.542 7-1.274 4.057-5.064 7-9.542 7-4.477 0-8.268-2.943-9.542-7z"/></svg>
            </button>
          </div>
        </label>
      </div>

      <p v-if="loginErr" class="text-xs font-semibold text-rose-500">{{ loginErr }}</p>

      <button type="submit" class="w-full rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 py-2.5 text-xs font-semibold text-white shadow-lg shadow-cyan-500/25 hover:brightness-110 active:scale-95 transition">
        进入监控控制台
      </button>
    </form>
  </div>

  <!-- 主控制面板 -->
  <div v-else class="min-h-screen">

    <!-- 全局毛玻璃悬浮导航条 -->
    <header class="sticky top-0 z-30 border-b backdrop-blur-2xl transition-colors duration-300" style="background-color: var(--header-bg); border-color: var(--header-border);">
      <div class="mx-auto flex h-16 max-w-7xl items-center justify-between px-4 sm:px-6">

        <!-- Logo 与 导航 Tab -->
        <div class="flex items-center gap-6">
          <button @click="navTo('board')" class="group flex items-center gap-3">
            <div class="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-cyan-500 to-blue-600 text-xs font-bold text-white shadow-lg shadow-cyan-500/25 group-hover:scale-105 transition">
              FP
            </div>
            <div class="text-left">
              <div class="flex items-center gap-1.5">
                <span class="text-sm font-bold tracking-tight" style="color: var(--text-main);">falconPulse</span>
                <span class="rounded-full bg-cyan-500/10 px-2 py-0.5 text-[10px] font-semibold text-cyan-500 dark:text-cyan-400 border border-cyan-500/20">PROBE</span>
              </div>
              <p class="text-[10px] hidden sm:block" style="color: var(--text-muted);">团队轻量探针监控</p>
            </div>
          </button>

          <!-- 桌面端导航（路由驱动，结构固定） -->
          <nav class="hidden md:flex items-center gap-1 rounded-xl p-1 glass-sub text-xs">
            <button
              v-for="item in navItems"
              :key="item.key"
              @click="navTo(item.key)"
              :disabled="item.key === 'detail' && !selectedNode"
              :title="item.key === 'detail' && !selectedNode ? '请先在节点看板中选择一个节点' : item.label"
              :class="[
                'relative rounded-lg px-3 py-1.5 transition',
                activeKey === item.key
                  ? 'bg-sky-500/15 text-sky-600 dark:bg-slate-800 dark:text-white font-semibold shadow-sm'
                  : 'hover:bg-black/5 dark:hover:bg-white/5',
                item.key === 'detail' && !selectedNode ? 'opacity-40 cursor-not-allowed' : ''
              ]"
              :style="{ color: activeKey === item.key ? '' : 'var(--text-muted)' }"
            >
              <span>{{ item.label }}</span>
              <span
                v-if="item.key === 'alerts' && activeIssueCount > 0"
                class="ml-1.5 inline-flex h-4 min-w-[1rem] items-center justify-center rounded-full bg-rose-500 px-1 font-mono text-[9px] font-bold text-white shadow-sm"
                title="当前正在触发的异常数量"
              >
                {{ activeIssueCount > 99 ? '99+' : activeIssueCount }}
              </span>
            </button>
          </nav>
        </div>

        <!-- 右侧工具栏 -->
        <div class="flex items-center gap-3">

          <!-- 明亮 / 暗黑 主题切换 -->
          <button @click="toggleTheme" class="glass-sub flex h-9 items-center gap-2 rounded-xl px-3 text-xs font-semibold transition hover:scale-105 active:scale-95" title="切换明亮 / 暗黑主题">
            <svg v-if="theme === 'dark'" class="h-4 w-4 text-amber-400" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 3v1m0 16v1m9-9h-1M4 12H3m15.364 6.364l-.707-.707M6.343 6.343l-.707-.707m12.728 0l-.707.707M6.343 17.657l-.707.707M16 12a4 4 0 11-8 0 4 4 0 018 0z" />
            </svg>
            <svg v-else class="h-4 w-4 text-indigo-500" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M20.354 15.354A9 9 0 018.646 3.646 9.003 9.003 0 0012 21a9.003 9.003 0 008.354-5.646z" />
            </svg>
            <span class="hidden sm:inline text-xs" style="color: var(--text-secondary);">{{ theme === 'dark' ? '暗黑' : '明亮' }}</span>
          </button>

          <!-- WebSocket 状态徽标 -->
          <span class="hidden sm:inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs font-mono font-medium border" :class="wsConnected ? 'border-emerald-500/20 bg-emerald-500/10 text-emerald-500 dark:text-emerald-400' : 'border-amber-500/20 bg-amber-500/10 text-amber-500'">
            <span :class="wsConnected ? 'bg-emerald-500 animate-ping-slow' : 'bg-amber-400'" class="h-1.5 w-1.5 rounded-full"></span>
            {{ wsConnected ? 'WS 实时连接' : '重连中...' }}
          </span>

          <!-- 添加节点 -->
          <button v-if="isAdmin" @click="openAddModal" class="flex items-center gap-1.5 rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-3.5 py-1.5 text-xs font-semibold text-white shadow-lg shadow-cyan-500/20 hover:brightness-110 active:scale-95 transition">
            <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4"/></svg>
            <span class="hidden sm:inline">添加节点</span>
          </button>

          <!-- 账号下拉菜单：修改密码 / 退出登录 -->
          <div class="relative">
            <button
              @click="accountMenu = !accountMenu"
              class="glass-sub flex h-9 items-center gap-1.5 rounded-xl px-2 sm:px-3 text-xs font-medium transition hover:scale-105 active:scale-95"
              style="color: var(--text-secondary);"
              title="账号菜单"
            >
              <span class="flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-gradient-to-br from-cyan-500 to-blue-600 text-[10px] font-bold text-white">{{ avatarLetter }}</span>
              <span class="hidden sm:inline max-w-[7rem] truncate">{{ user.username }}</span>
              <svg class="h-3.5 w-3.5 shrink-0 transition-transform duration-200" :class="accountMenu ? 'rotate-180' : ''" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7" />
              </svg>
            </button>

            <!-- 遮罩：点击外部收起菜单 -->
            <div v-if="accountMenu" class="fixed inset-0 z-40" @click="accountMenu = false"></div>

            <div v-if="accountMenu" class="glass-card absolute right-0 top-[calc(100%+8px)] z-50 w-44 rounded-xl p-1.5 text-xs shadow-2xl">
              <button @click="pickAccountMenu('password')" class="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium transition hover:bg-black/5 dark:hover:bg-white/10" style="color: var(--text-main);">
                <svg class="h-3.5 w-3.5 shrink-0" style="color: var(--text-muted);" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                  <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15 7a4 4 0 10-8 0 4 4 0 008 0zM9 11v9l2-1.5L13 20v-9" />
                </svg>
                修改密码
              </button>
              <button @click="pickAccountMenu('logout')" class="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-rose-500 transition hover:bg-rose-500/10">
                <svg class="h-3.5 w-3.5 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                  <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M17 16l4-4m0 0l-4-4m4 4H7m6 4v1a3 3 0 01-3 3H6a3 3 0 01-3-3V7a3 3 0 013-3h4a3 3 0 013 3v1" />
                </svg>
                退出登录
              </button>
            </div>
          </div>
        </div>
      </div>
    </header>

    <!-- 主容器（路由出口，底部留出移动端 Tab 栏空间） -->
    <main class="mx-auto max-w-7xl px-4 py-6 pb-24 sm:px-6 md:pb-8">
      <RouterView />
    </main>

    <!-- 移动端底部固定 Tab 导航 -->
    <nav
      class="md:hidden fixed inset-x-0 bottom-0 z-30 border-t backdrop-blur-2xl"
      style="background-color: var(--header-bg); border-color: var(--header-border); padding-bottom: env(safe-area-inset-bottom);"
    >
      <div class="mx-auto flex max-w-7xl items-stretch justify-around px-2 py-1.5">
        <button
          v-for="item in navItems"
          :key="item.key"
          @click="navTo(item.key)"
          :disabled="item.key === 'detail' && !selectedNode"
          :class="[
            'relative flex flex-1 flex-col items-center gap-0.5 rounded-xl px-1 py-1.5 text-[10px] font-medium transition',
            activeKey === item.key ? 'bg-cyan-500/10 text-cyan-500 dark:text-cyan-400' : '',
            item.key === 'detail' && !selectedNode ? 'opacity-40' : ''
          ]"
          :style="{ color: activeKey === item.key ? '' : 'var(--text-muted)' }"
        >
          <div class="relative">
            <svg class="h-5 w-5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
              <path stroke-linecap="round" stroke-linejoin="round" :d="item.icon" />
              <path v-if="item.icon2" stroke-linecap="round" stroke-linejoin="round" :d="item.icon2" />
            </svg>
            <span
              v-if="item.key === 'alerts' && activeIssueCount > 0"
              class="absolute -right-1.5 -top-1 flex h-3.5 min-w-[0.875rem] items-center justify-center rounded-full bg-rose-500 px-0.5 font-mono text-[8px] font-bold text-white shadow"
            >
              {{ activeIssueCount > 9 ? '9+' : activeIssueCount }}
            </span>
          </div>
          <span>{{ item.label }}</span>
        </button>
      </div>
    </nav>

    <!-- 添加节点一键安装弹窗 -->
    <div v-if="showAddModal" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="closeAddModal">
      <div class="glass-card w-full max-w-lg rounded-2xl p-6 shadow-2xl space-y-5">
        <div class="flex items-center justify-between border-b pb-3" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2">
            <div class="h-2.5 w-2.5 rounded-full bg-cyan-500"></div>
            <h3 class="font-bold text-base" style="color: var(--text-main);">添加节点 · 一键命令安装</h3>
          </div>
          <button @click="closeAddModal" class="text-slate-400 hover:text-cyan-500 text-lg">✕</button>
        </div>

        <div v-if="!createdCmd" class="space-y-4 text-xs">
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label class="space-y-1">
              <span class="font-medium" style="color: var(--text-secondary);">节点显示名称</span>
              <input v-model="addNodeForm.name" type="text" placeholder="例如 sg-relay-01" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono outline-none focus:border-cyan-500" style="color: var(--text-main);" />
            </label>
            <label class="space-y-1">
              <span class="font-medium" style="color: var(--text-secondary);">分组标签</span>
              <input v-model="addNodeForm.group_name" type="text" placeholder="例如 海外 / 国内" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono outline-none focus:border-cyan-500" style="color: var(--text-main);" />
            </label>
          </div>
          <div class="flex justify-end gap-3 pt-2">
            <button @click="closeAddModal" class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105" style="color: var(--text-muted);">取消</button>
            <button @click="createNode" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 font-semibold text-white shadow-lg shadow-cyan-500/20 hover:brightness-110 transition">生成一键安装脚本</button>
          </div>
        </div>

        <div v-else class="space-y-4 text-xs">
          <p class="leading-relaxed" style="color: var(--text-secondary);">在目标 Linux 服务器终端中以 root 权限执行以下命令，探针会自动安装并注册守护进程服务：</p>
          <div class="glass-sub relative rounded-xl p-4 font-mono text-[11px] text-cyan-600 dark:text-cyan-300 break-all leading-normal select-all">
            {{ createdCmd }}
          </div>
          <div class="flex items-center justify-between pt-2">
            <span class="text-emerald-500 font-semibold flex items-center gap-1.5">
              <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"/></svg>
              已生成并绑定 Token
            </span>
            <div class="flex gap-2">
              <button @click="closeAddModal" class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105" style="color: var(--text-muted);">完成</button>
              <button @click="copyCmd" class="rounded-xl bg-cyan-500 px-5 py-2 font-semibold text-white hover:bg-cyan-400 transition">复制命令</button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 修改节点名称 / 分组弹窗 -->
    <div v-if="showEditModal" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="closeEditModal">
      <form @submit.prevent="saveEditNode" class="glass-card w-full max-w-md rounded-2xl p-6 shadow-2xl space-y-5">
        <div class="flex items-center justify-between border-b pb-3" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2">
            <div class="h-2.5 w-2.5 rounded-full bg-cyan-500"></div>
            <h3 class="font-bold text-base" style="color: var(--text-main);">修改节点信息</h3>
          </div>
          <button type="button" @click="closeEditModal" class="text-slate-400 hover:text-cyan-500 text-lg">✕</button>
        </div>

        <div class="space-y-4 text-xs">
          <label class="block space-y-1">
            <span class="font-medium" style="color: var(--text-secondary);">节点显示名称</span>
            <input v-model="editNodeForm.name" type="text" required placeholder="例如 sg-relay-01" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono outline-none focus:border-cyan-500" style="color: var(--text-main);" />
          </label>
          <label class="block space-y-1">
            <span class="font-medium" style="color: var(--text-secondary);">分组标签</span>
            <input v-model="editNodeForm.group_name" type="text" placeholder="例如 海外 / 国内" class="glass-sub w-full rounded-xl px-3.5 py-2.5 font-mono outline-none focus:border-cyan-500" style="color: var(--text-main);" />
          </label>
          <div class="glass-sub flex items-center justify-between gap-3 rounded-xl px-3.5 py-3">
            <div>
              <div class="font-semibold" style="color: var(--text-main);">开启三网延迟与丢包探测</div>
              <div class="mt-0.5 text-[11px]" style="color: var(--text-muted);">启用后按「系统设置 → 采集与网络」中的目标定时探测（需新版 Agent，本机自监控直接生效）。</div>
            </div>
            <label class="relative inline-flex shrink-0 cursor-pointer items-center">
              <input v-model="editNodeForm.probe_enabled" type="checkbox" class="peer sr-only" />
              <div class="peer h-6 w-11 rounded-full bg-slate-300 after:absolute after:left-[2px] after:top-[2px] after:h-5 after:w-5 after:rounded-full after:bg-white after:transition-all peer-checked:bg-cyan-500 peer-checked:after:translate-x-full dark:bg-slate-800"></div>
            </label>
          </div>
          <p v-if="editErr" class="text-xs font-semibold text-rose-500">{{ editErr }}</p>
        </div>

        <div class="flex justify-end gap-3 pt-1 text-xs">
          <button type="button" @click="closeEditModal" class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105" style="color: var(--text-muted);">取消</button>
          <button type="submit" :disabled="savingNode" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 font-semibold text-white shadow-lg shadow-cyan-500/20 hover:brightness-110 transition disabled:opacity-50">
            {{ savingNode ? '保存中...' : '保存修改' }}
          </button>
        </div>
      </form>
    </div>

    <!-- 节点安装 / 升级命令弹窗 -->
    <div v-if="cmdModalNode" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="closeCmdModal">
      <div class="glass-card w-full max-w-lg rounded-2xl p-6 shadow-2xl space-y-4">
        <div class="flex items-center justify-between border-b pb-3" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2">
            <div class="h-2.5 w-2.5 rounded-full bg-cyan-500"></div>
            <h3 class="font-bold text-base" style="color: var(--text-main);">节点「{{ cmdModalNode.name }}」安装 / 升级命令</h3>
          </div>
          <button @click="closeCmdModal" class="text-slate-400 hover:text-cyan-500 text-lg">✕</button>
        </div>

        <p class="text-xs leading-relaxed" style="color: var(--text-secondary);">
          在目标 Linux 服务器上以 root 权限执行以下命令，可完成首次安装或原地平滑升级到最新 Agent 并自动重启服务：
        </p>

        <div class="glass-sub rounded-xl p-4 font-mono text-[11px] text-cyan-600 dark:text-cyan-300 break-all select-all leading-normal">
          {{ nodeDeployCmd(cmdModalNode) }}
        </div>

        <div class="flex items-center justify-between pt-1 text-xs">
          <span class="font-mono" style="color: var(--text-muted);">Token: {{ cmdModalNode.token || '加载中...' }}</span>
          <div class="flex gap-2">
            <button @click="closeCmdModal" class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105" style="color: var(--text-muted);">关闭</button>
            <button @click="copyText(nodeDeployCmd(cmdModalNode), '安装 / 升级命令已复制')" class="rounded-xl bg-cyan-500 px-5 py-2 font-semibold text-white hover:bg-cyan-400 transition">复制命令</button>
          </div>
        </div>
      </div>
    </div>

    <!-- 账号设置（改用户名 / 修改密码）弹窗 -->
    <div v-if="accountModal" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="closeAccountModal">
      <form @submit.prevent="saveProfile" class="glass-card w-full max-w-md rounded-2xl p-6 shadow-2xl space-y-5">
        <div class="flex items-center justify-between border-b pb-3" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2">
            <div class="h-2.5 w-2.5 rounded-full bg-cyan-500"></div>
            <h3 class="font-bold text-base" style="color: var(--text-main);">账号设置</h3>
          </div>
          <button type="button" @click="closeAccountModal" class="text-slate-400 hover:text-cyan-500 text-lg">✕</button>
        </div>

        <div class="space-y-4 text-xs">
          <label class="block space-y-1">
            <span class="font-medium" style="color: var(--text-secondary);">登录用户名</span>
            <input v-model="profileForm.username" maxlength="32" placeholder="全局唯一，不含空格" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
          </label>

          <div class="space-y-3 border-t pt-4" style="border-color: var(--header-border);">
            <label class="block space-y-1">
              <span class="font-medium" style="color: var(--text-secondary);">原密码</span>
              <input v-model="profileForm.old_password" type="password" autocomplete="current-password" placeholder="修改密码时必填" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
            </label>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label class="space-y-1">
                <span class="font-medium" style="color: var(--text-secondary);">新密码</span>
                <input v-model="profileForm.new_password" type="password" autocomplete="new-password" placeholder="至少 6 位" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
              </label>
              <label class="space-y-1">
                <span class="font-medium" style="color: var(--text-secondary);">确认新密码</span>
                <input v-model="profileForm.confirm_password" type="password" autocomplete="new-password" placeholder="再输入一次" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
              </label>
            </div>
          </div>

          <div v-if="restrictedViewer" class="glass-sub rounded-xl px-3 py-2.5 leading-relaxed" style="color: var(--text-secondary);">
            当前账号按分组授权，仅可见：
            <span v-for="g in user?.allowed_groups || []" :key="g" class="mx-0.5 inline-block rounded-md px-1.5 py-0.5 font-mono text-[10px] text-cyan-500" style="background: rgba(6, 182, 212, 0.12);">{{ g }}</span>
            <span v-if="!(user?.allowed_groups || []).length" style="color: var(--text-faint);">（无）</span>
          </div>

          <p class="text-[10px] leading-relaxed" style="color: var(--text-faint);">只改用户名时不必填密码；改密码需验证原密码，保存后当前登录不会掉线。</p>
          <p v-if="profileErr" class="text-xs font-semibold text-rose-500">{{ profileErr }}</p>
        </div>

        <div class="flex justify-end gap-3 pt-1 text-xs">
          <button type="button" @click="closeAccountModal" class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105" style="color: var(--text-muted);">取消</button>
          <button type="submit" :disabled="savingProfile" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 font-semibold text-white shadow-lg shadow-cyan-500/20 hover:brightness-110 transition disabled:opacity-50">
            {{ savingProfile ? '保存中...' : '保存修改' }}
          </button>
        </div>
      </form>
    </div>

    <!-- 管理员重置成员密码弹窗 -->
    <div v-if="pwModalUser" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="closePwModal">
      <form @submit.prevent="saveUserPassword" class="glass-card w-full max-w-md rounded-2xl p-6 shadow-2xl space-y-5">
        <div class="flex items-center justify-between border-b pb-3" style="border-color: var(--header-border);">
          <div class="flex items-center gap-2">
            <div class="h-2.5 w-2.5 rounded-full bg-cyan-500"></div>
            <h3 class="font-bold text-base" style="color: var(--text-main);">重置「{{ pwModalUser.username }}」的密码</h3>
          </div>
          <button type="button" @click="closePwModal" class="text-slate-400 hover:text-cyan-500 text-lg">✕</button>
        </div>

        <div class="space-y-4 text-xs">
          <label class="block space-y-1">
            <span class="font-medium" style="color: var(--text-secondary);">新密码</span>
            <input v-model="pwForm.password" type="password" autocomplete="new-password" placeholder="至少 6 位" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
          </label>
          <label class="block space-y-1">
            <span class="font-medium" style="color: var(--text-secondary);">确认新密码</span>
            <input v-model="pwForm.confirm" type="password" autocomplete="new-password" placeholder="再输入一次" class="glass-sub w-full rounded-xl px-3.5 py-2.5 outline-none focus:border-cyan-500" style="color: var(--text-main);" />
          </label>
          <p class="text-[11px] leading-relaxed" style="color: var(--text-faint);">
            {{ pwModalUser.id === user?.id ? '重置自己的密码不会退出当前登录。' : '重置后该成员的已登录会话会失效，需用新密码重新登录。' }}
          </p>
          <p v-if="pwErr" class="text-xs font-semibold text-rose-500">{{ pwErr }}</p>
        </div>

        <div class="flex justify-end gap-3 pt-1 text-xs">
          <button type="button" @click="closePwModal" class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105" style="color: var(--text-muted);">取消</button>
          <button type="submit" :disabled="savingPw" class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 font-semibold text-white shadow-lg shadow-cyan-500/20 hover:brightness-110 transition disabled:opacity-50">
            {{ savingPw ? '保存中...' : '确认重置' }}
          </button>
        </div>
      </form>
    </div>

    <!-- 全局毛玻璃确认弹窗（替代原生 confirm） -->
    <div v-if="confirmState?.open" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-md" @click.self="resolveConfirm(false)">
      <div class="glass-card w-full max-w-md space-y-4 rounded-2xl p-6 shadow-2xl">
        <div class="flex items-center gap-3">
          <div
            class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border"
            :class="confirmState.danger ? 'border-rose-500/30 bg-rose-500/10 text-rose-500' : 'border-cyan-500/30 bg-cyan-500/10 text-cyan-500'"
          >
            <svg v-if="confirmState.danger" class="h-5 w-5" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z"/>
            </svg>
            <svg v-else class="h-5 w-5" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"/>
            </svg>
          </div>
          <div>
            <h3 class="text-base font-bold" style="color: var(--text-main);">{{ confirmState.title }}</h3>
            <p class="text-xs" style="color: var(--text-muted);">操作确认</p>
          </div>
        </div>

        <div class="whitespace-pre-line text-xs leading-relaxed" style="color: var(--text-secondary);">
          {{ confirmState.message }}
        </div>

        <div class="flex justify-end gap-3 pt-2 text-xs">
          <button
            type="button"
            @click="resolveConfirm(false)"
            class="glass-sub rounded-xl px-4 py-2 font-medium transition hover:scale-105"
            style="color: var(--text-muted);"
          >
            {{ confirmState.cancelText || '取消' }}
          </button>
          <button
            type="button"
            @click="resolveConfirm(true)"
            class="rounded-xl px-5 py-2 font-semibold text-white shadow-lg transition active:scale-95"
            :class="confirmState.danger ? 'bg-rose-500 hover:bg-rose-600 shadow-rose-500/20' : 'bg-gradient-to-r from-cyan-500 to-blue-600 hover:brightness-110 shadow-cyan-500/20'"
          >
            {{ confirmState.confirmText || '确认' }}
          </button>
        </div>
      </div>
    </div>

    <!-- 全局 Toast 提示（支持 success / error / info） -->
    <div
      v-if="toastState.msg"
      class="fixed bottom-20 right-4 z-50 glass-card rounded-xl px-4 py-3 text-xs font-semibold shadow-2xl md:bottom-6 md:right-6 border"
      :class="[
        toastState.type === 'error' ? 'border-rose-500/30' : toastState.type === 'info' ? 'border-sky-500/30' : 'border-emerald-500/30'
      ]"
    >
      <div class="flex items-center gap-2.5">
        <span
          v-if="toastState.type === 'error'"
          class="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-rose-500/15 text-rose-500"
        >
          <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12"/></svg>
        </span>
        <span
          v-else-if="toastState.type === 'info'"
          class="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-sky-500/15 text-sky-500"
        >
          <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"/></svg>
        </span>
        <span
          v-else
          class="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-500"
        >
          <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7"/></svg>
        </span>
        <span style="color: var(--text-main);">{{ toastState.msg }}</span>
      </div>
    </div>
  </div>
</template>
