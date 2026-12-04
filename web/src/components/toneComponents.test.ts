// @vitest-environment happy-dom
import { createApp, h, type Component } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n } from '../i18n'
import Notice from './Notice.vue'
import StatusTag from './StatusTag.vue'
import { toneSurfaceClass } from '../utils/tone'

// 只确认语义色真的落到了官方 Alert/Badge 上、插槽与关闭按钮可用；具体色值是 utils/tone 的事，那边已有表驱动用例。
const roots: HTMLElement[] = []
function mount(component: Component, props: Record<string, unknown> = {}, slots: Record<string, () => string> = {}) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp({ render: () => h(component, props, slots) }).use(i18n).mount(el)
  return el
}
afterEach(() => roots.splice(0).forEach((el) => el.remove()))

describe('StatusTag', () => {
  // 官方 Badge 自带的基础类里已经出现过 destructive、muted 等词，只查子串证明不了语义色生效：
  // 要求 toneSurfaceClass 返回的每一个类都落在徽标根节点上。
  it.each(['success', 'error', 'warning', 'info', undefined, 'unknown'])('tone %s puts every toneSurfaceClass class on the badge', (tone) => {
    const el = mount(StatusTag, { tone }, { default: () => '正常' })
    const badge = el.querySelector('[data-slot="badge"]')!
    expect(badge.textContent).toBe('正常')
    const missing = toneSurfaceClass(tone).split(' ').filter((c) => !badge.classList.contains(c))
    expect(missing).toEqual([])
  })
})

describe('Notice', () => {
  it.each([
    [undefined, 'primary'],
    ['info', 'primary'],
    ['warning', 'amber'],
    ['error', 'destructive'],
    ['success', 'emerald'],
  ])('tone %s paints the alert with %s, shows an icon and the slot text', (tone, palette) => {
    const el = mount(Notice, { tone }, { default: () => '内容' })
    const alert = el.querySelector('[role="alert"]')!
    expect(alert.className).toContain(palette)
    expect(alert.getAttribute('data-tone')).toBe(tone ?? 'info') // FormDialog 靠它认出错误色的提示条
    expect(alert.querySelector('svg')).not.toBeNull()
    expect(alert.textContent).toContain('内容')
  })

  it('renders the title and the action slot', () => {
    const el = mount(Notice, { title: '标题' }, { default: () => '内容', action: () => '查看' })
    expect(el.querySelector('[data-slot="alert-title"]')!.textContent).toBe('标题')
    expect(el.querySelector('[data-slot="alert-action"]')!.textContent).toBe('查看')
  })

  // 不少 closable 提示条在 <form> 里：关闭按钮若是默认的 submit，点 × 会连表单一起提交。
  it('close button inside a form emits close without submitting the form', () => {
    const onClose = vi.fn()
    const onSubmit = vi.fn((e: Event) => e.preventDefault())
    const el = mount({ render: () => h('form', { onSubmit }, [h(Notice, { closable: true, onClose })]) })
    el.querySelector('button')!.click()
    expect(onClose).toHaveBeenCalledOnce()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('closable adds a labelled close button that emits close; otherwise there is none', () => {
    expect(mount(Notice).querySelector('button')).toBeNull()

    const onClose = vi.fn()
    const el = mount(Notice, { closable: true, onClose })
    const button = el.querySelector('button')!
    expect(button.getAttribute('aria-label')).toBe('关闭')
    button.click()
    expect(onClose).toHaveBeenCalledOnce()
  })
})
