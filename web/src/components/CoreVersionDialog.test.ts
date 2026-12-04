// @vitest-environment happy-dom
import { createApp, h, nextTick, reactive } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'
import { i18n } from '../i18n'
import CoreVersionDialog from './CoreVersionDialog.vue'

// 对话框内容传送到 body，所以都从 document.body 里找。
const roots: HTMLElement[] = []
function mount(stats: boolean | null, submit: (accept: boolean) => Promise<void>, official = false) {
  const state = reactive({ open: true })
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp({
    render: () =>
      h(CoreVersionDialog, {
        modelValue: state.open,
        'onUpdate:modelValue': (v: boolean) => (state.open = v),
        title: '切换核心',
        summary: '切换到 1.14.3。',
        stats,
        official,
        submit,
      }),
  })
    .use(i18n)
    .mount(el)
  return state
}
afterEach(() => {
  roots.splice(0).forEach((el) => el.remove())
  document.body.innerHTML = ''
})

const dialog = () => document.body.querySelector('[role="dialog"]')
const checkbox = () => document.body.querySelector<HTMLElement>('[role="checkbox"]')
const confirmButton = () => [...document.body.querySelectorAll('button')].find((b) => b.textContent?.trim() === '确认')!
const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}

describe('CoreVersionDialog', () => {
  it('shows title and summary as the dialog heading and description', async () => {
    mount(true, vi.fn())
    await flush()
    expect(document.body.querySelector('[data-slot="dialog-title"]')!.textContent).toBe('切换核心')
    expect(document.body.querySelector('[data-slot="dialog-description"]')!.textContent).toBe('切换到 1.14.3。')
  })

  // 带统计：没有勾选项、不需要接受，提交的是 false。
  it('has no checkbox when the core has stats and submits accept=false', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    const state = mount(true, submit)
    await flush()
    expect(checkbox()).toBeNull()
    expect(confirmButton().disabled).toBe(false)

    confirmButton().click()
    await flush()
    expect(submit).toHaveBeenCalledExactlyOnceWith(false)
    expect(state.open).toBe(false)
  })

  // 不带统计：必须勾选接受才能确认，提交的是 true。
  it('requires the accept checkbox when the core has no stats, then submits accept=true', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    mount(false, submit)
    await flush()
    expect(confirmButton().disabled).toBe(true)

    checkbox()!.click()
    await flush()
    expect(confirmButton().disabled).toBe(false)

    confirmButton().click()
    await flush()
    expect(submit).toHaveBeenCalledExactlyOnceWith(true)
  })

  // 装上才知道带不带统计：勾选可选，不勾提交 false（只安装、不切换）。
  it('treats the checkbox as optional when stats are unknown', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    mount(null, submit, true)
    await flush()
    expect(checkbox()).not.toBeNull()
    expect(confirmButton().disabled).toBe(false)

    confirmButton().click()
    await flush()
    expect(submit).toHaveBeenCalledExactlyOnceWith(false)
  })

  it('stays open with the error when the submit is rejected, and the accept flag survives the retry', async () => {
    const submit = vi.fn().mockRejectedValueOnce(new ApiError(409, 'conflict', 'another operation is running')).mockResolvedValueOnce(undefined)
    const state = mount(false, submit)
    await flush()
    checkbox()!.click()
    await flush()

    confirmButton().click()
    await flush()
    expect(state.open).toBe(true)
    expect(dialog()!.textContent).toContain('another operation is running')
    expect(confirmButton().disabled).toBe(false)

    confirmButton().click()
    await flush()
    expect(submit).toHaveBeenNthCalledWith(2, true)
    expect(state.open).toBe(false)
  })

  // 勾选与错误都存在组件自己的状态里（对话框内容卸载不会清它们）：关掉再打开，上一次的勾选和错误不能还在。
  it('resets the accept box and the error when the dialog is reopened', async () => {
    const submit = vi.fn().mockRejectedValue(new ApiError(409, 'conflict', 'another operation is running'))
    const state = mount(false, submit)
    await flush()
    checkbox()!.click()
    await flush()
    confirmButton().click()
    await flush()
    expect(dialog()!.textContent).toContain('another operation is running')
    expect(checkbox()!.getAttribute('aria-checked')).toBe('true')

    state.open = false
    await flush()
    expect(dialog()).toBeNull()
    state.open = true
    await flush()
    expect(dialog()!.textContent).not.toContain('another operation is running')
    expect(checkbox()!.getAttribute('aria-checked')).toBe('false')
    expect(confirmButton().disabled).toBe(true)
  })

  // 提交中：关闭钮、取消与确认都不可用，免得用户以为已取消、请求其实仍在继续（busy 要接到 FormDialog 上）。
  it('locks the close button, cancel and confirm while the submit is in flight', async () => {
    let finish!: () => void
    const submit = vi.fn(() => new Promise<void>((r) => (finish = r)))
    const state = mount(true, submit)
    await flush()
    expect(document.body.querySelector('[data-slot="dialog-close"]')).not.toBeNull()

    confirmButton().click()
    await flush()
    const cancel = [...document.body.querySelectorAll('button')].find((b) => b.textContent?.trim() === '取消')!
    expect(document.body.querySelector('[data-slot="dialog-close"]')).toBeNull()
    expect(cancel.disabled).toBe(true)
    expect(confirmButton().disabled).toBe(true)

    finish()
    await flush()
    expect(state.open).toBe(false)
  })
})
