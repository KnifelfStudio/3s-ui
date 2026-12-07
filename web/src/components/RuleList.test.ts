// @vitest-environment happy-dom
import { createApp, h, nextTick, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n, t } from '../i18n'
import RuleList from './RuleList.vue'

const RULES = [
  { id: 1, name: 'alpha', enabled: true },
  { id: 2, name: '', enabled: false },
  { id: 3, name: 'gamma', enabled: true },
]

const apps: { app: App; el: HTMLElement }[] = []
const realMatchMedia = window.matchMedia
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
  window.matchMedia = realMatchMedia
})

const flush = async () => {
  for (let i = 0; i < 3; i++) await nextTick()
}

function mountList({ busy = false, mobile = false } = {}) {
  window.matchMedia = ((query: string) => ({ matches: mobile, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  const on = { move: vi.fn(), toggle: vi.fn(), edit: vi.fn(), delete: vi.fn() }
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({
    render: () => h(RuleList, { rules: RULES, subtitle: (r: (typeof RULES)[number]) => `sub-${r.id}`, busy, fallback: 'rest -> direct', onMove: on.move, onToggle: on.toggle, onEdit: on.edit, onDelete: on.delete }),
  }).use(i18n)
  app.mount(el)
  apps.push({ app, el })
  return { el, on }
}

const rows = (el: HTMLElement) => [...el.querySelectorAll<HTMLElement>('ul > li')]
const byLabel = (el: HTMLElement, label: string) => el.querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)
// happy-dom 的 DragEvent 不带 dataTransfer 时组件照样能工作（startDrag 对它做了判空），所以只发事件本身
const fire = (target: Element, type: string) => target.dispatchEvent(new Event(type, { bubbles: true, cancelable: true }))

describe('RuleList', () => {
  it('move buttons ask for the neighbouring position, and the first up / last down buttons are disabled', async () => {
    const { el, on } = mountList()
    byLabel(el, t('routing.list.moveUp', { n: 2 }))!.click()
    byLabel(el, t('routing.list.moveDown', { n: 2 }))!.click()
    expect(on.move.mock.calls).toEqual([
      [1, 0],
      [1, 2],
    ])
    expect(byLabel(el, t('routing.list.moveUp', { n: 1 }))!.disabled).toBe(true)
    expect(byLabel(el, t('routing.list.moveDown', { n: 3 }))!.disabled).toBe(true)
  })

  it('dragging a row onto another asks to move it there; dropping on itself does nothing; no dragging while busy', async () => {
    const { el, on } = mountList()
    const [first, , third] = rows(el)
    fire(first!, 'dragstart')
    fire(third!, 'dragover')
    await flush()
    // 往下拖落在目标之后：提示线在目标的下边（往上拖在上边）
    expect(third!.className).toContain('after:')
    fire(third!, 'drop')
    expect(on.move.mock.calls).toEqual([[0, 2]])

    // 往上拖：落在目标之前，提示线在上边，放下后是 move(2, 0)
    fire(third!, 'dragstart')
    fire(first!, 'dragover')
    await flush()
    expect(first!.className).toContain('before:')
    fire(first!, 'drop')
    expect(on.move.mock.calls).toEqual([
      [0, 2],
      [2, 0],
    ])

    fire(third!, 'dragstart')
    fire(third!, 'dragover')
    fire(third!, 'drop') // 落回自己
    expect(on.move).toHaveBeenCalledTimes(2)

    const busy = mountList({ busy: true })
    expect(rows(busy.el)[0]!.getAttribute('draggable')).toBe('false')
  })

  // 拖到半路松手（在列表之外、或按 Esc）不会触发 drop，只有 dragend：提示线要收掉，下一次拖动从干净的状态开始。
  it('dragend without a drop clears the drop indicator', async () => {
    const { el, on } = mountList()
    const [first, , third] = rows(el)
    fire(first!, 'dragstart')
    fire(third!, 'dragover')
    await flush()
    expect(third!.className).toContain('after:')
    fire(first!, 'dragend')
    await flush()
    expect(third!.className).not.toContain('after:')
    expect(on.move).not.toHaveBeenCalled()
    // 起点也被清掉了：此后在别处 dragover/drop 不会带着旧的起点
    fire(third!, 'drop')
    expect(on.move).not.toHaveBeenCalled()
  })

  it('ends with a fallback row that cannot be dragged or edited, and states a disabled rule in its title', async () => {
    const { el, on } = mountList()
    const all = rows(el)
    expect(all).toHaveLength(RULES.length + 1)
    const fallback = all.at(-1)!
    expect(fallback.getAttribute('draggable')).toBeNull()
    expect(fallback.textContent).toContain(t('routing.list.noMatch'))
    expect(fallback.textContent).toContain('rest -> direct')
    expect(fallback.querySelector('button')).toBeNull()
    // 没有备注的用"规则"代替；停用的在标题里写明
    expect(all[1]!.textContent).toContain(t('routing.list.label', { n: 2, name: t('routing.list.rule') }) + t('routing.disabledSuffix'))

    // 行内的编辑、删除、开关走 RowActions，带的是规则本身
    byLabel(el, t('inbounds.editName', { name: '1. alpha' }))!.click()
    byLabel(el, t('inbounds.deleteName', { name: '3. gamma' }))!.click()
    expect(on.edit.mock.calls).toEqual([[RULES[0]]])
    expect(on.delete.mock.calls).toEqual([[RULES[2]]])
    el.querySelectorAll<HTMLElement>('[role="switch"]')[1]!.click()
    expect(on.toggle.mock.calls).toEqual([[RULES[1], true]])
  })

  it('shows the drag handle on desktop but not on a phone, where drag and drop does not work', async () => {
    expect(mountList().el.querySelectorAll('svg.cursor-grab')).toHaveLength(RULES.length)
    expect(mountList({ mobile: true }).el.querySelector('svg.cursor-grab')).toBeNull()
  })

  it('on a phone only the switch stays in the row; the rest is behind the actions menu', async () => {
    const { el } = mountList({ mobile: true })
    expect(el.querySelectorAll('[role="switch"]')).toHaveLength(RULES.length)
    expect(byLabel(el, t('routing.list.actions', { n: 1 }))).not.toBeNull()
    expect(byLabel(el, t('routing.list.moveUp', { n: 2 }))).toBeNull()
    expect(byLabel(el, t('inbounds.editName', { name: '1. alpha' }))).toBeNull()
  })

  it('without an edit form (editable=false) hides the edit buttons, and renders the extra and fallback slots', async () => {
    const el = document.createElement('div')
    document.body.appendChild(el)
    const app = createApp({
      render: () =>
        h(
          RuleList,
          { rules: RULES, subtitle: () => '', busy: false, fallback: 'rest', editable: false },
          {
            extra: ({ rule }: { rule: (typeof RULES)[number] }) => h('span', { 'data-extra': rule.id }),
            fallback: () => h('span', { 'data-fallback': '' }),
          },
        ),
    }).use(i18n)
    app.mount(el)
    apps.push({ app, el })
    await flush()
    expect(el.querySelectorAll('[aria-label^="' + t('inbounds.editName', { name: '' }).trim() + '"]').length).toBe(0)
    expect([...el.querySelectorAll('[data-extra]')].map((x) => x.getAttribute('data-extra'))).toEqual(['1', '2', '3'])
    expect(el.querySelectorAll('[data-fallback]').length).toBe(1)
  })

  it('on a phone the extra slot goes under the description, not into the right-hand controls', async () => {
    window.matchMedia = ((query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
    const el = document.createElement('div')
    document.body.appendChild(el)
    const app = createApp({
      render: () => h(RuleList, { rules: RULES, subtitle: () => 'sub', busy: false, fallback: 'rest' }, { extra: () => h('span', { 'data-extra': '' }) }),
    }).use(i18n)
    app.mount(el)
    apps.push({ app, el })
    await flush()
    const extras = [...el.querySelectorAll('[data-extra]')]
    expect(extras.length).toBe(3)
    expect(extras.every((x) => x.parentElement?.previousElementSibling?.textContent === 'sub')).toBe(true)
  })
})
