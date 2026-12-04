// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'
import { i18n } from '../i18n'
import ApiTokensCard from './ApiTokensCard.vue'

const api = vi.hoisted(() => ({ listTokens: vi.fn(), createToken: vi.fn(), revokeToken: vi.fn() }))
vi.mock('../api/tokens', () => api)

const PLAINTEXT = '3sui_PLAINTEXT-ab12'
const meta = { id: 7, hint: 'ab12', note: 'ci', created_at: '2026-01-01T00:00:00Z', last_used_at: null }

// 对话框内容传送到 body，所以都从 document.body 里找；setupState 只用来确认明文没有留在响应式状态里（组件不暴露它）。
const mounted: { app: App; el: HTMLElement }[] = []
async function mount() {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp(ApiTokensCard).use(i18n)
  const vm = app.mount(el) as unknown as { $: { setupState: { created: unknown } } }
  mounted.push({ app, el })
  await flush()
  return { el, created: () => vm.$.setupState.created }
}
beforeEach(() => {
  api.listTokens.mockReset().mockResolvedValue([])
  api.createToken.mockReset().mockResolvedValue({ ...meta, token: PLAINTEXT })
  api.revokeToken.mockReset().mockResolvedValue(undefined)
})
afterEach(() => {
  mounted.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
  document.body.innerHTML = ''
})

const flush = async () => {
  for (let i = 0; i < 6; i++) await nextTick()
}
const dialog = () => document.body.querySelector('[role="dialog"]')
const button = (text: string) => [...document.body.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!
const fill = async (input: HTMLInputElement, value: string) => {
  input.value = value
  input.dispatchEvent(new Event('input'))
  await flush()
}
const pressEscape = async () => {
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await flush()
}
/** 打开创建对话框、填备注、提交，停在「明文只显示一次」那一步。 */
async function createOne(note = ' ci ') {
  button('创建 Token').click()
  await flush()
  await fill(dialog()!.querySelector('input')!, note)
  dialog()!.querySelector('form')!.requestSubmit()
  await flush()
}

describe('ApiTokensCard create flow', () => {
  it('submits the trimmed note, then shows the plaintext once with the warning', async () => {
    await mount()
    await createOne()

    expect(api.createToken).toHaveBeenCalledExactlyOnceWith('ci')
    expect(dialog()!.textContent).toContain(PLAINTEXT)
    expect(dialog()!.textContent).toContain('只显示这一次')
    expect(dialog()!.querySelector('form')).toBeNull()
  })

  // 明文只在对话框里：列表（对话框外）只有末 4 位，页面其余部分任何时候都不含明文。
  it('lists the token by its hint only, never the plaintext', async () => {
    const { el } = await mount()
    await createOne()
    expect(el.textContent).toContain('3sui_…ab12')
    expect(el.textContent).not.toContain(PLAINTEXT)
  })

  it.each([
    ['the "I saved it" button', async () => button('我已保存').click()],
    ['Escape', pressEscape],
    ['the close button', async () => document.body.querySelector<HTMLElement>('[data-slot="dialog-close"]')!.click()],
  ])('forgets the plaintext when closed with %s, and reopens as an empty form', async (_name, close) => {
    const { created } = await mount()
    await createOne()
    expect(created()).not.toBeNull()

    await close()
    await flush()
    expect(dialog()).toBeNull()
    expect(created()).toBeNull() // 明文不留在响应式状态里
    expect(document.body.innerHTML).not.toContain(PLAINTEXT)

    button('创建 Token').click()
    await flush()
    expect(dialog()!.textContent).not.toContain(PLAINTEXT)
    expect(dialog()!.querySelector('input')!.value).toBe('')
  })

  // 填了一半的备注或还没复制的明文都不该因误点遮罩丢失。
  it('does not close on an outside click while the plaintext is showing', async () => {
    await mount()
    await createOne()
    await new Promise((r) => setTimeout(r, 20)) // reka 的外部点击监听是挂载后延一拍才注册的
    const overlay = document.body.querySelector('[data-slot="dialog-overlay"]')!
    overlay.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, pointerType: 'mouse', button: 0 }))
    overlay.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flush()
    expect(dialog()!.textContent).toContain(PLAINTEXT)
  })

  it('keeps the form open with the error when creating fails, and can retry', async () => {
    const { created } = await mount()
    api.createToken.mockRejectedValueOnce(new ApiError(500, 'boom', 'x'))
    await createOne('')
    expect(dialog()!.textContent).toContain('请求失败（500 boom）')
    expect(dialog()!.querySelector('form')).not.toBeNull()
    expect(created()).toBeNull()

    dialog()!.querySelector('form')!.requestSubmit()
    await flush()
    expect(api.createToken).toHaveBeenCalledTimes(2)
    expect(dialog()!.textContent).toContain(PLAINTEXT)
  })
})

describe('ApiTokensCard revoke', () => {
  it('asks for confirmation, then revokes and drops the row', async () => {
    api.listTokens.mockResolvedValue([meta])
    const { el } = await mount()
    expect(el.textContent).toContain('ci')

    document.body.querySelector<HTMLElement>('button[aria-label="撤销 ci 的 Token"]')!.click()
    await flush()
    expect(document.body.querySelector('[role="alertdialog"]')!.textContent).toContain('撤销「ci」后')
    expect(api.revokeToken).not.toHaveBeenCalled()

    button('撤销').click()
    await flush()
    expect(api.revokeToken).toHaveBeenCalledExactlyOnceWith(7)
    expect(el.textContent).toContain('还没有 API Token')
  })
})
