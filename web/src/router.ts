import { createRouter, createWebHistory } from 'vue-router'
import { ref } from 'vue'
import { BASE } from './base'

/** 路由切换 / 懒加载分包时的顶部进度条开关 */
export const navLoading = ref(false)

const router = createRouter({
  // 统一 URL 前缀（默认 /pulse）；路由 path 仍写相对路径，由 vue-router 自动拼前缀
  history: createWebHistory(BASE || '/'),
  routes: [
    { path: '/', redirect: '/nodes' },
    {
      path: '/nodes',
      name: 'board',
      component: () => import('./views/NodeBoardView.vue'),
      meta: { title: '节点看板' }
    },
    {
      path: '/nodes/:id',
      name: 'detail',
      component: () => import('./views/NodeDetailView.vue'),
      meta: { title: '节点详情' }
    },
    {
      path: '/alerts',
      name: 'alerts',
      component: () => import('./views/AlertsView.vue'),
      meta: { title: '告警中心' }
    },
    {
      path: '/settings',
      name: 'settings',
      component: () => import('./views/SettingsView.vue'),
      meta: { title: '系统设置' }
    },
    { path: '/:pathMatch(.*)*', redirect: '/nodes' }
  ],
  scrollBehavior: (to, from) => {
    // 仅切换页面时回到顶部；改写 query（搜索 / 时间范围 / 挂载点显隐）保持当前滚动位置
    if (from.path && to.path === from.path) return false
    return { top: 0 }
  }
})

router.beforeEach(() => {
  navLoading.value = true
})

router.afterEach(to => {
  navLoading.value = false
  const t = (to.meta?.title as string) || ''
  document.title = t ? `${t} · falconPulse` : 'falconPulse · 服务器探针控制台'
})

router.onError(() => {
  navLoading.value = false
})

export default router
