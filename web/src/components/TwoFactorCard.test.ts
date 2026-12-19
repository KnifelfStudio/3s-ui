// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { i18n } from '../i18n'
import TwoFactorCard from './TwoFactorCard.vue'

const api = vi.hoisted(() => ({ getTwoFactorStatus: vi.fn(), setupTwoFactor: vi.fn(), enableTwoFactor: vi.fn(), disableTwoFactor: vi.fn() }))
vi.mock('../api/twofactor', () => api)

const SECRET = 'JBSWY3DPEHPK3PXP'

// 对话框内容传送到 body；setupState 只用来确认待确认的密钥没有留在响应式状态里（组件不暴露它）。
const mounted: { app: App; el: HTMLElement }[] = []
async function mount() {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp(TwoFactorCard).use(i18n)
  const vm = app.mount(el) as unknown as { $: { setupState: { pending: unknown } } }
  mounted.push({ app, el })
  await flush()
  return { pending: () => vm.$.setupState.pending }
}
beforeEach(() => {
  api.getTwoFactorStatus.mockReset().mockResolvedValue({ enabled: false })
  api.setupTwoFactor.mockReset().mockResolvedValue({ secret: SECRET, uri: `otpauth://totp/CantaBox?secret=${SECRET}` })
  api.enableTwoFactor.mockReset().mockResolvedValue(undefined)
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
const pressEscape = async () => {
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await flush()
}
async function openEnable() {
  button('启用').click()
  await flush()
}

describe('TwoFactorCard enable flow', () => {
  it('fetches a pending secret when opened and shows it for manual entry', async () => {
    const { pending } = await mount()
    await openEnable()
    expect(api.setupTwoFactor).toHaveBeenCalledTimes(1)
    expect(dialog()!.textContent).toContain(SECRET)
    expect(pending()).not.toBeNull()
  })

  // 待确认的密钥只该存在于对话框开着的时候：取消、Esc、开启成功后都不留在响应式状态里。
  it.each([
    ['the cancel button', async () => button('取消').click()],
    ['Escape', pressEscape],
    [
      'a successful enable',
      async () => {
        const code = dialog()!.querySelector('input')!
        code.value = '123456'
        code.dispatchEvent(new Event('input'))
        await flush()
        dialog()!.querySelector('form')!.requestSubmit()
      },
    ],
  ])('forgets the pending secret after %s', async (_name, close) => {
    const { pending } = await mount()
    await openEnable()
    expect(pending()).not.toBeNull()

    await close()
    await flush()
    expect(dialog()).toBeNull()
    expect(pending()).toBeNull()
    expect(document.body.innerHTML).not.toContain(SECRET)
  })
})
