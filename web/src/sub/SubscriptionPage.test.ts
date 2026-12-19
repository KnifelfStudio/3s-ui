// @vitest-environment happy-dom
import { createApp, h, nextTick } from 'vue'
import { afterEach, expect, it } from 'vitest'
import { i18n } from '../i18n'
import type { SubPageData } from './data'
import SubscriptionPage from './SubscriptionPage.vue'

const GIB = 1024 ** 3
const base: SubPageData = { name: 'alice', state: 'active', up_bytes: GIB, down_bytes: 2 * GIB, used_bytes: 3 * GIB, quota_bytes: 0, expires_at: null, reset_day: 0 }

function mount(data: SubPageData | null) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  createApp({ render: () => h(SubscriptionPage, { data, url: 'http://h/sub/abc' }) })
    .use(i18n)
    .mount(el)
  return el
}

afterEach(() => {
  document.body.innerHTML = ''
})

it('shows the name and unlimited usage', () => {
  const text = mount(base).textContent ?? ''
  expect(text).toContain('alice')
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
})

it('says the page is unavailable without data', () => {
  expect(mount(null).textContent).toContain('订阅信息不可用')
})
