import { createRouter, createWebHistory } from 'vue-router'
import { basePath } from '../base'
import { useAuth } from '../composables/useAuth'
import AppLayout from '../layouts/AppLayout.vue'
import { tOr } from '../i18n'
import { settingsTabRoute } from '../utils/settingsTabs'

declare module 'vue-router' {
  interface RouteMeta {
    /** 无需登录即可访问（登录页）。 */
    public?: boolean
  }
}

export const router = createRouter({
  history: createWebHistory(basePath),
  routes: [
    { path: '/login', name: 'login', component: () => import('../views/LoginView.vue'), meta: { public: true } },
    {
      path: '/',
      component: AppLayout,
      children: [
        { path: '', name: 'home', component: () => import('../views/HomeView.vue') },
        { path: 'inbounds', name: 'inbounds', component: () => import('../views/InboundsView.vue') },
        { path: 'users', name: 'users', component: () => import('../views/UsersView.vue') },
        { path: 'connections', name: 'connections', component: () => import('../views/ConnectionsView.vue') },
        // 出站与路由是两个菜单项（8.6），路径仍是 5.1–5.3 时的 /routing/{rules,outbounds,dns}，书签照常可用。
        // 出站自己一页；路由规则与 DNS 共用一个壳（标题与页内标签），/routing 本身进路由规则。
        { path: 'routing/outbounds', name: 'outbounds', component: () => import('../views/OutboundsView.vue') },
        {
          path: 'routing',
          name: 'routing',
          component: () => import('../layouts/RoutingLayout.vue'),
          redirect: { name: 'routeRules' },
          children: [
            { path: 'rules', name: 'routeRules', component: () => import('../views/RouteRulesView.vue') },
            { path: 'dns', name: 'dns', component: () => import('../views/DnsView.vue') },
          ],
        },
        { path: 'certs', name: 'certs', component: () => import('../views/CertsView.vue') },
        { path: 'settings', name: 'settings', component: () => import('../views/SettingsView.vue') },
        // 通知、安全与账号并进了设置页的标签（8.5）：旧路径与书签落到对应标签（重定向的目标自带 query，不留旧的）。
        { path: 'notify', redirect: settingsTabRoute('notify') },
        { path: 'security', redirect: settingsTabRoute('security') },
        { path: 'account', redirect: settingsTabRoute('security') },
        // 日志与备份搬进了总览的弹窗（8.2）：旧路径与书签带 ?open= 回到总览。
        { path: 'backup', redirect: { name: 'home', query: { open: 'backup' } } },
        { path: 'logs', redirect: { name: 'home', query: { open: 'logs' } } },
      ],
    },
    { path: '/:pathMatch(.*)*', redirect: { name: 'home' } },
  ],
})

router.beforeEach(async (to) => {
  const auth = useAuth()
  await auth.ensureLoaded()

  if (!to.meta.public && !auth.isAuthenticated.value) {
    // 记下想去的页面，登录后回到这里。
    return { name: 'login', query: to.fullPath === '/' ? {} : { redirect: to.fullPath } }
  }
  if (to.name === 'login' && auth.isAuthenticated.value) return { name: 'home' }
})

// 标签页标题：多开几个面板标签时靠它分辨。路由名与菜单文案同名（路由规则页的菜单项叫「路由」）。
router.afterEach((to) => {
  const key = to.name === 'routeRules' ? 'routing' : String(to.name ?? '')
  const page = tOr(`nav.${key}`, '')
  document.title = page ? `${page} · cantabox` : 'cantabox'
})
