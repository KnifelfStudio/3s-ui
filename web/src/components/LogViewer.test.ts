// @vitest-environment happy-dom
import { createApp, h, nextTick, ref, shallowRef, type App } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import type { LogEntry } from '../api/logs'
import { i18n, t } from '../i18n'
import { toneTextClass } from '../utils/tone'
import { LEVEL_LABELS, type LogLine } from '../utils/logs'
import LogViewer from './LogViewer.vue'

const apps: { app: App; el: HTMLElement }[] = []
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
})

const flush = async () => {
  for (let i = 0; i < 3; i++) await nextTick()
}

const entry = (n: number, level: LogEntry['level'] = 'info'): LogLine => ({ key: `e${n}`, entry: { id: `e${n}`, seq: n, time: '2026-11-28T01:02:03.456Z', level, text: `line ${n}` } })

function mount(initial: LogLine[], following = true) {
  const lines = shallowRef(initial)
  const follow = ref(following)
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({
    render: () => h(LogViewer, { lines: lines.value, follow: follow.value, 'onUpdate:follow': (v: boolean) => (follow.value = v) }),
  }).use(i18n)
  app.mount(el)
  apps.push({ app, el })
  const box = el.querySelector<HTMLElement>('[role=log]')!
  // happy-dom 不排版：自己给出滚动尺寸（内容 1000、视口 300），scrollTop 可读写
  let top = 0
  Object.defineProperties(box, {
    scrollHeight: { get: () => 1000 },
    clientHeight: { get: () => 300 },
    scrollTop: { get: () => top, set: (v: number) => (top = v) },
  })
  const scrollTo = (v: number) => {
    top = v
    box.dispatchEvent(new Event('scroll'))
  }
  const jump = () => [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === t('logs.toBottom'))
  return { el, box, lines, follow, scrollTo, jump, top: () => top }
}

describe('LogViewer follow-tail', () => {
  it('scrolls to the bottom when new lines arrive while following', async () => {
    const v = mount([entry(1)])
    v.lines.value = [entry(1), entry(2)]
    await flush()
    expect(v.top()).toBe(1000)
  })

  it('stops following when scrolled up, resumes when scrolled back to the bottom', async () => {
    const v = mount([entry(1)])
    v.scrollTo(100)
    expect(v.follow.value).toBe(false)
    v.scrollTo(700) // 1000 - 700 - 300 = 0
    expect(v.follow.value).toBe(true)
  })

  it('leaves the position alone while not following, and the jump button brings it back', async () => {
    const v = mount([entry(1)], false)
    v.scrollTo(100)
    v.lines.value = [entry(1), entry(2)]
    await flush()
    expect(v.top()).toBe(100)
    expect(v.jump()).toBeTruthy()

    v.jump()!.click()
    await flush()
    expect(v.follow.value).toBe(true)
    expect(v.top()).toBe(1000)
    expect(v.jump()).toBeUndefined()
  })

  it('has no jump button without lines', async () => {
    const v = mount([], false)
    await flush()
    expect(v.jump()).toBeUndefined()
  })

  it('colours the error text and the missed-lines notice with tone classes', async () => {
    const v = mount([entry(1, 'error'), entry(2), { key: 'm1', missed: 7 }])
    await flush()
    // toneTextClass 可能是多个词（亮暗两套色），逐词比对
    const has = (el: Element, tone: string) => toneTextClass(tone).split(' ').every((c) => el.classList.contains(c))
    const text = (s: string) => [...v.box.querySelectorAll('span')].find((e) => e.textContent === s)!
    expect(has(text('line 1'), 'error')).toBe(true)
    expect(has(text('line 2'), 'error')).toBe(false)
    expect(has([...v.box.children].find((c) => c.textContent === t('logs.missed', { n: 7 }))!, 'warning')).toBe(true)
  })

  // 级别标签的颜色走 LEVEL_COLORS → toneTextClass：映射或颜色名坏了（回到没有颜色的默认），WARN 与 ERROR 就不再醒目。
  it.each([
    ['trace', 'default'],
    ['debug', 'default'],
    ['info', 'info'],
    ['warn', 'warning'],
    ['error', 'error'],
  ] as const)('colours the %s level label with the %s tone and no other', async (level, tone) => {
    const v = mount([entry(1, level)])
    await flush()
    const label = [...v.box.querySelectorAll('span')].find((e) => e.textContent === LEVEL_LABELS[level])!
    const has = (name: string) => toneTextClass(name).split(' ').every((c) => label.classList.contains(c))
    expect(has(tone)).toBe(true)
    for (const other of ['default', 'info', 'warning', 'error'].filter((n) => n !== tone)) expect(has(other), `not ${other}`).toBe(false)
  })
})
