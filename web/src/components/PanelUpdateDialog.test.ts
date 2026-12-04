// @vitest-environment happy-dom
import { createApp, h, nextTick, reactive } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'
import { i18n } from '../i18n'
import PanelUpdateDialog from './PanelUpdateDialog.vue'

// 对话框内容传送到 body，所以都从 document.body 里找。
const roots: HTMLElement[] = []
function mount(submit: () => Promise<void>) {
  const state = reactive({ open: true })
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp({
    render: () => h(PanelUpdateDialog, { modelValue: state.open, 'onUpdate:modelValue': (v: boolean) => (state.open = v), from: 'v1.2.3', to: 'v1.3.0', submit }),
  })
    .use(i18n)
    .mount(el)
  return state
}
afterEach(() => {
  roots.splice(0).forEach((el) => el.remove())
  document.body.innerHTML = ''
})

const button = (text: string) => [...document.body.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!
const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}

describe('PanelUpdateDialog', () => {
  it('describes the from → to versions and closes after a successful update', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    const state = mount(submit)
    await flush()
    expect(document.body.querySelector('[data-slot="dialog-description"]')!.textContent).toBe('从 v1.2.3 更新到 v1.3.0。')

    button('更新并重启').click()
    await flush()
    expect(submit).toHaveBeenCalledOnce()
    expect(state.open).toBe(false)
  })

  // 更新要让面板重启，失败的原因（如开发构建不能自更新）要留在对话框里让用户看到，而不是静默关掉。
  it('stays open with the error when the update is rejected, and allows retrying', async () => {
    const submit = vi.fn().mockRejectedValueOnce(new ApiError(409, 'panel_update_unsupported', 'dev_build')).mockResolvedValueOnce(undefined)
    const state = mount(submit)
    await flush()

    button('更新并重启').click()
    await flush()
    expect(state.open).toBe(true)
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')!.textContent).toContain('开发构建')
    expect(button('更新并重启').disabled).toBe(false)

    button('更新并重启').click()
    await flush()
    expect(submit).toHaveBeenCalledTimes(2)
    expect(state.open).toBe(false)
  })

  // 错误存在组件自己的状态里（对话框内容卸载不会清它）：关掉再打开，上一次的错误不能还在。
  it('clears the previous error when the dialog is reopened', async () => {
    const state = mount(vi.fn().mockRejectedValue(new ApiError(409, 'panel_update_unsupported', 'dev_build')))
    await flush()
    button('更新并重启').click()
    await flush()
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).not.toBeNull()

    state.open = false
    await flush()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    state.open = true
    await flush()
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull()
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
  })

  it('locks the buttons while the update request is in flight', async () => {
    let finish!: () => void
    const state = mount(() => new Promise<void>((r) => (finish = r)))
    await flush()

    button('更新并重启').click()
    await flush()
    expect(button('取消').disabled).toBe(true)
    expect(button('更新并重启').disabled).toBe(true)
    expect(document.body.querySelector('[data-slot="dialog-close"]')).toBeNull()

    finish()
    await flush()
    expect(state.open).toBe(false)
  })
})
