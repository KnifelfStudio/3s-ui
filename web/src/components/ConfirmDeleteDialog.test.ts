// @vitest-environment happy-dom
import { createApp, h, nextTick, reactive } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n } from '../i18n'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'

// 对话框内容传送到 body，所以都从 document.body 里找。
const roots: HTMLElement[] = []
function mount(props: { confirm: () => Promise<void>; warning?: string; action?: string }) {
  // 缺省的 errorText 只认 ApiError；测试里直接把 Error 的 message 当作显示的原因。
  const describe = (e: unknown) => (e as Error).message
  const state = reactive({ open: true })
  const onClose = vi.fn(() => (state.open = false))
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp({
    render: () => h(ConfirmDeleteDialog, { open: state.open, title: '删除入站', describe, onClose, ...props }, () => '确定删除吗？'),
  })
    .use(i18n)
    .mount(el)
  return { state, onClose }
}
afterEach(() => {
  roots.splice(0).forEach((el) => el.remove())
  document.body.innerHTML = ''
})

const dialog = () => document.body.querySelector('[role="alertdialog"]')
const button = (text: string) => [...document.body.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!
const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}

describe('ConfirmDeleteDialog', () => {
  it('shows title and slot text, and closes after a successful confirm', async () => {
    const confirm = vi.fn().mockResolvedValue(undefined)
    const { onClose } = mount({ confirm })
    await flush()
    expect(dialog()!.textContent).toContain('删除入站')
    expect(dialog()!.textContent).toContain('确定删除吗？')

    button('删除').click()
    await flush()
    expect(confirm).toHaveBeenCalledOnce()
    expect(onClose).toHaveBeenCalledOnce()
    expect(dialog()).toBeNull()
  })

  it('keeps the dialog open with the error when the confirm is rejected, and allows retrying', async () => {
    const confirm = vi.fn().mockRejectedValueOnce(new Error('还被引用')).mockResolvedValueOnce(undefined)
    const { onClose } = mount({ confirm })
    await flush()

    button('删除').click()
    await flush()
    expect(onClose).not.toHaveBeenCalled()
    expect(dialog()).not.toBeNull()
    expect(dialog()!.textContent).toContain('还被引用')
    expect(button('删除').disabled).toBe(false)

    button('删除').click()
    await flush()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('shows the warning until an error replaces it, uses a custom action label, and cancel closes', async () => {
    const confirm = vi.fn().mockRejectedValue(new Error('失败了'))
    const { onClose } = mount({ confirm, warning: '仍被路由引用', action: '断开' })
    await flush()
    expect(dialog()!.textContent).toContain('仍被路由引用')

    button('断开').click()
    await flush()
    expect(dialog()!.textContent).toContain('失败了')
    expect(dialog()!.textContent).not.toContain('仍被路由引用')

    button('取消').click()
    await flush()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('does not close on cancel or Escape while the confirm is in flight', async () => {
    let finish!: () => void
    const confirm = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)))
    const { onClose } = mount({ confirm })
    await flush()

    button('删除').click()
    await flush()
    expect(button('取消').disabled).toBe(true)
    dialog()!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flush()
    expect(onClose).not.toHaveBeenCalled()

    finish()
    await flush()
    expect(onClose).toHaveBeenCalledOnce()
  })
})
