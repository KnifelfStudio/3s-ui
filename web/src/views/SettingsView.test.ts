// @vitest-environment happy-dom
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n, t } from '../i18n'
import { settingsTabRoute } from '../utils/settingsTabs'
import SettingsView from './SettingsView.vue'

// 各标签里的卡片换成只有一个输入框的替身：它自己记着输入，挂载次数记在 mounts 里。
// 要验证的是外壳（SettingsView）保不保留状态，不是卡片里的东西。
const mounts = vi.hoisted(() => ({ count: {} as Record<string, number> }))
const stub = vi.hoisted(() => async (name: string) => {
  const { defineComponent, h, onMounted, ref } = await import('vue')
  return {
    default: defineComponent({
      setup() {
        const text = ref('')
        onMounted(() => (mounts.count[name] = (mounts.count[name] ?? 0) + 1))
        return () => h('input', { 'data-card': name, value: text.value, onInput: (e: Event) => (text.value = (e.target as HTMLInputElement).value) })
      },
    }),
  }
})
vi.mock('../components/GeneralPanel.vue', () => stub('general'))
vi.mock('../components/AgentCard.vue', () => stub('agent'))
vi.mock('../components/SubscriptionCustomPanel.vue', () => stub('template'))
vi.mock('../components/SubscriptionRulesPanel.vue', () => stub('rules'))
vi.mock('../components/AccountCard.vue', () => stub('account'))
vi.mock('../components/TwoFactorCard.vue', () => stub('twoFactor'))
vi.mock('../components/ApiTokensCard.vue', () => stub('tokens'))
vi.mock('../components/NotifyCard.vue', () => stub('notify'))
vi.mock('../components/TgBotCard.vue', () => stub('tgbot'))

const apps: { app: App; el: HTMLElement }[] = []
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
  mounts.count = {}
})

// 路由跳转是异步的（守卫、历史记录），比几次 nextTick 慢，所以让出一次事件循环。
const flush = async () => {
  await new Promise((resolve) => setTimeout(resolve, 0))
  for (let i = 0; i < 4; i++) await nextTick()
}
async function mountAt(path: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/settings', name: 'settings', component: SettingsView }] })
  await router.push(path)
  await router.isReady()
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({ render: () => h(RouterView) })
    .use(i18n)
    .use(router)
  app.mount(el)
  apps.push({ app, el })
  await flush()
  return { router, el }
}

const trigger = (el: HTMLElement, label: string) => [...el.querySelectorAll<HTMLElement>('[role="tab"]')].find((x) => x.textContent?.trim() === label)!
// reka 的标签在 mousedown 上切换
async function openTab(el: HTMLElement, label: string) {
  trigger(el, label).dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
  await flush()
}
const selected = (el: HTMLElement) => [...el.querySelectorAll('[role="tab"]')].filter((x) => x.getAttribute('aria-selected') === 'true').map((x) => x.textContent?.trim())
const cards = (el: HTMLElement) => [...el.querySelectorAll('[data-card]')].map((x) => x.getAttribute('data-card'))
const card = (el: HTMLElement, name: string) => el.querySelector<HTMLInputElement>(`[data-card="${name}"]`)!
const typeInto = async (input: HTMLInputElement, value: string) => {
  input.value = value
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await flush()
}
const pane = (el: HTMLElement, key: string) => el.querySelector<HTMLElement>(`[role="tabpanel"][id$="content-${key}"]`)!

describe('SettingsView tabs', () => {
  it('takes the current tab from ?tab= only: missing, unknown and repeated values fall back as before', async () => {
    for (const [path, tab] of [
      ['/settings', 'general'],
      ['/settings?tab=bogus', 'general'],
      ['/settings?tab=template', 'template'],
      ['/settings?tab=rules', 'rules'],
      ['/settings?tab=notify&tab=template', 'notify'],
    ] as const) {
      const { el } = await mountAt(path)
      expect(selected(el), path).toEqual([t(`nav.${tab}`)])
      const mountedApp = apps.pop()!
      mountedApp.app.unmount()
      mountedApp.el.remove()
    }
  })

  it('does not mount a tab nobody has opened yet', async () => {
    const { el } = await mountAt('/settings?tab=general')
    expect(cards(el)).toEqual(['general', 'agent'])
    expect(mounts.count).toEqual({ general: 1, agent: 1 })

    await openTab(el, t('nav.template'))
    expect(cards(el).sort()).toEqual(['agent', 'general', 'template'])
    expect(mounts.count).toEqual({ general: 1, agent: 1, template: 1 })
  })

  it('keeps a visited tab mounted but hidden, so unsaved edits survive a round trip', async () => {
    const { el } = await mountAt('/settings?tab=general')
    await typeInto(card(el, 'general'), 'edit.example.com')

    await openTab(el, t('nav.template'))
    expect(selected(el)).toEqual([t('nav.template')])
    expect(pane(el, 'general').getAttribute('data-state')).toBe('inactive')
    expect(pane(el, 'general').className).toContain('data-[state=inactive]:hidden')
    expect(pane(el, 'template').getAttribute('data-state')).toBe('active')

    await openTab(el, t('nav.general'))
    expect(card(el, 'general').value).toBe('edit.example.com')
    // 没有卸载重装：挂载次数不变
    expect(mounts.count.general).toBe(1)
    expect(pane(el, 'general').getAttribute('data-state')).toBe('active')
  })

  it('switches tabs with router.replace so back leaves the settings page', async () => {
    const { el, router } = await mountAt('/settings?tab=general')
    const replace = vi.spyOn(router, 'replace')
    await openTab(el, t('nav.template'))
    expect(replace).toHaveBeenCalledWith(settingsTabRoute('template'))
    expect(router.currentRoute.value.query.tab).toBe('template')
  })

  it('follows the address when it changes (menu items, back and forward)', async () => {
    const { el, router } = await mountAt('/settings?tab=general')
    await router.push('/settings?tab=notify')
    await flush()
    expect(selected(el)).toEqual([t('nav.notify')])
    expect(cards(el)).toContain('notify')
    router.back()
    await flush()
    expect(selected(el)).toEqual([t('nav.general')])
    // 回到通用时它还是原来那个实例
    expect(mounts.count.general).toBe(1)
  })

  it('shows the subscription rules tab and keeps it mounted after the first visit', async () => {
    const { el } = await mountAt('/settings?tab=rules')
    expect(cards(el)).toEqual(['rules'])
    await typeInto(card(el, 'rules'), 'draft')

    await openTab(el, t('nav.template'))
    await openTab(el, t('nav.rules'))
    expect(card(el, 'rules').value).toBe('draft')
    expect(mounts.count.rules).toBe(1)
  })
})
