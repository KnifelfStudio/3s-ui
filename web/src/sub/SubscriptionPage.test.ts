// @vitest-environment happy-dom
import { createApp, h, nextTick } from 'vue'
import { afterEach, expect, it } from 'vitest'
import QrCode from '../components/QrCode.vue'
import { i18n } from '../i18n'
import type { SubPageData } from './data'
import SubscriptionPage from './SubscriptionPage.vue'

const GIB = 1024 ** 3
const base: SubPageData = { name: 'alice', state: 'active', up_bytes: GIB, down_bytes: 2 * GIB, used_bytes: 3 * GIB, quota_bytes: 0, expires_at: null, reset_day: 0 }

function mountComponent(render: () => ReturnType<typeof h>) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  createApp({ render }).use(i18n).mount(el)
  return el
}
const mount = (data: SubPageData | null) => mountComponent(() => h(SubscriptionPage, { data, url: 'http://h/sub/abc' }))
/** 页面上订阅地址二维码的图形（svg 的 path）与读屏名称。 */
const qrOf = (el: HTMLElement) => {
  const svg = el.querySelector('svg[role="img"]')!
  return { d: svg.querySelector('path')!.getAttribute('d'), label: svg.getAttribute('aria-label') }
}

afterEach(() => {
  document.body.innerHTML = ''
})

// 标题是用户名：静态的 sub.html 不写面板的名字。
it('shows the name and unlimited usage', () => {
  const text = mount(base).textContent ?? ''
  expect(text).toContain('alice')
  expect(document.title).toBe('alice')
  expect(text).toContain('已用 3 GB · 不限流量')
  expect(text).toContain('永不过期')
})

it('shows usage against the quota and the reset day', () => {
  const text = mount({ ...base, quota_bytes: 10 * GIB, reset_day: 5 }).textContent ?? ''
  expect(text).toContain('已用 3 GB / 10 GB')
  expect(text).toContain('每月 5 日重置')
})

// 切换格式后地址换成显式格式的那一条，给认不出自己格式的客户端用。
it('switches the subscription URL to the chosen format', async () => {
  const el = mount(base)
  expect(el.textContent).toContain('http://h/sub/abc')
  const clash = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Clash Meta')!
  clash.click()
  await nextTick()
  expect(el.textContent).toContain('http://h/sub/abc?format=clash')
  // 二维码也换成这一条：与单独画这条地址的二维码一模一样。
  const want = qrOf(mountComponent(() => h(QrCode, { value: 'http://h/sub/abc?format=clash' })))
  expect(qrOf(el).d).toBe(want.d)
  expect(qrOf(el).label).toContain('Clash Meta')
})

// 没有数据时页面仍有标题（读屏软件按标题导航），标签页上也是这句。
it('says the page is unavailable without data', () => {
  const heading = mount(null).querySelector('h1')
  expect(heading?.textContent).toBe('订阅信息不可用')
  expect(document.title).toBe('订阅信息不可用')
})
