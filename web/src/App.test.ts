// @vitest-environment happy-dom
import { createApp, h, nextTick } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { toast } from 'vue-sonner'
import { afterEach, expect, it, vi } from 'vitest'
import App from './App.vue'
import { applyThemeMode } from './composables/useThemeMode'
import { i18n, setLocale, t } from './i18n'

// vue-sonner 缺省是亮色、不看 <html> 的 dark 类：确认 Toaster 跟着主题走（切换后也跟）。
it('keeps the toaster in step with the theme', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { render: () => h('div') } }] })
  const el = document.createElement('div')
  document.body.appendChild(el)
  applyThemeMode('dark')
  createApp(App).use(i18n).use(router).mount(el)
  await router.isReady()
  toast('hello') // Toaster 有消息时才渲染列表
  await nextTick()
  await new Promise((r) => setTimeout(r))
  const theme = () => document.querySelector('[data-sonner-toaster]')?.getAttribute('data-sonner-theme')
  expect(theme()).toBe('dark')
  applyThemeMode('light')
  await nextTick()
  expect(theme()).toBe('light')
  applyThemeMode('dark')
})

// vue-sonner 的关闭钮与通知区域读屏名称缺省是写死的英文："Close toast"、"Notifications alt+T"：确认它们来自 t()，换语言后也跟。
it('names the toast close button and region through t()', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { render: () => h('div') } }] })
  const el = document.createElement('div')
  document.body.appendChild(el)
  setLocale('zh-CN')
  const app = createApp(App).use(i18n).use(router)
  app.mount(el)
  await router.isReady()
  toast('hello') // 不传选项：关闭钮是 Toaster 的缺省
  await nextTick()
  await new Promise((r) => setTimeout(r))
  const region = () => document.querySelector('section[aria-live]')?.getAttribute('aria-label')
  const closeLabel = () => document.querySelector('[data-sonner-toast] [data-close-button]')?.getAttribute('aria-label')
  expect(closeLabel()).toBe(t('ui.close'))
  expect(closeLabel()).not.toBe('Close toast')
  expect(region()?.startsWith(`${t('ui.notifications')} `)).toBe(true)
  expect(region()).not.toContain('Notifications')
  setLocale('en')
  await nextTick()
  expect(closeLabel()).toBe('Close')
  expect(region()?.startsWith('Notifications ')).toBe(true)
  setLocale('zh-CN')
  app.unmount()
  el.remove()
})

// 所有 toast 的缺省在 App.vue 的 Toaster 上：带关闭钮、8 秒才消失（vue-sonner 缺省 4 秒）。调用处不再各传一份，这里守住缺省。
afterEach(() => vi.useRealTimers())
it('keeps toasts for 8 seconds by default', async () => {
  vi.useFakeTimers()
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { render: () => h('div') } }] })
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp(App).use(i18n).use(router)
  app.mount(el)
  await router.isReady()
  toast('lasting')
  await vi.advanceTimersByTimeAsync(100)
  const shown = () => [...document.querySelectorAll('[data-sonner-toast]')].some((n) => n.textContent?.includes('lasting'))
  expect(shown()).toBe(true)
  await vi.advanceTimersByTimeAsync(5000) // 缺省 4 秒时此刻已经消失
  expect(shown()).toBe(true)
  await vi.advanceTimersByTimeAsync(4000)
  expect(shown()).toBe(false)
  app.unmount()
  el.remove()
})
