// @vitest-environment happy-dom
import { createApp, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Connection, ConnectionsReport } from '../api/connections'
import { i18n } from '../i18n'
import ConnectionsView from './ConnectionsView.vue'

// 连接数据换成固定的一份：要验证的是页面上的筛选交互，不是轮询。
const data = vi.hoisted(() => ({ report: null as ConnectionsReport | null }))
vi.mock('../composables/useConnections', () => ({
  useConnections: () => ({
    report: ref(data.report),
    loadError: ref(''),
    userNames: ref(new Map([[1, 'alice'], [2, 'bob']])),
    inboundNames: ref(new Map([[1, 'vless'], [2, 'hy2']])),
    close: vi.fn(),
    closeUser: vi.fn(),
  }),
}))
// 宽屏表格
vi.mock('../composables/useMediaQuery', () => ({ useIsMobile: () => ref(false) }))

function conn(over: Partial<Connection>): Connection {
  return {
    id: 'x',
    network: 'tcp',
    inbound_id: 1,
    user_id: 1,
    source_ip: '203.0.113.5',
    source_port: 5000,
    destination: 'example.com:443',
    outbound: 'direct',
    start: '2026-12-17T00:00:00Z',
    up_bytes: 0,
    down_bytes: 0,
    ...over,
  }
}

const apps: { app: App; el: HTMLElement }[] = []
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
})

async function mount(connections: Connection[]) {
  data.report = { available: true, reason: '', now: '2026-12-17T00:01:00Z', connections }
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp(ConnectionsView).use(i18n)
  app.mount(el)
  apps.push({ app, el })
  await nextTick()
  return el
}

// 两张表：第一张是按用户，第二张是连接。
const rows = (el: HTMLElement, table: number) => [...el.querySelectorAll('table')[table].querySelectorAll('tbody tr')].map((tr) => tr.querySelector('td')?.textContent?.trim())

async function search(el: HTMLElement, text: string) {
  const input = el.querySelector<HTMLInputElement>('input[aria-label="搜索用户、来源、目标、入站、出站"]')!
  input.value = text
  input.dispatchEvent(new Event('input'))
  await nextTick()
}

describe('ConnectionsView 筛选', () => {
  const conns = [
    conn({ id: 'a', user_id: 1, destination: 'www.google.com:443' }),
    conn({ id: 'b', user_id: 2, destination: 'youtube.com:443', outbound: 'warp' }),
    conn({ id: 'c', user_id: 2, destination: 'api.google.com:443', outbound: 'warp' }),
  ]

  it('边输边筛，按用户与连接两块一起变', async () => {
    const el = await mount(conns)
    expect(rows(el, 1)).toHaveLength(3)
    await search(el, 'google -user:alice')
    expect(rows(el, 0)).toEqual(['bob'])
    expect(rows(el, 1)).toEqual(['bob → api.google.com:443'])
    expect(el.textContent).toContain('1 / 3 条')
  })

  it('没有符合的给出提示，清除筛选后恢复', async () => {
    const el = await mount(conns)
    await search(el, 'netflix')
    expect(el.querySelectorAll('table')).toHaveLength(0)
    expect(el.textContent).toContain('没有符合条件的连接。')
    const clear = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === '清除筛选')!
    clear.click()
    await nextTick()
    expect(rows(el, 1)).toHaveLength(3)
    expect(el.textContent).not.toContain('清除筛选')
  })
})
