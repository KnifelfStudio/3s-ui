// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { i18n } from '../i18n'
import TgBotCard from './TgBotCard.vue'

const api = vi.hoisted(() => ({ getTgBot: vi.fn(), updateTgBot: vi.fn() }))
vi.mock('../api/tgbot', () => api)

const mounted: { app: App; el: HTMLElement }[] = []
async function mount() {
  const el = document.createElement('div')
  document.body.appendChild(el) // 聚焦要求元素在文档里
  const app = createApp(TgBotCard).use(i18n)
  app.mount(el)
  mounted.push({ app, el })
  await flush()
  return el
}
beforeEach(() => {
  api.getTgBot.mockReset().mockResolvedValue({
    enabled: false,
    allowed_chat_ids: [111, 222, 333],
    max_allowed: 5,
    token_ready: true,
    status: { state: 'off', last_error: '', last_error_at: null, last_poll_at: null, last_command_at: null },
  })
})
afterEach(() => {
  mounted.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
})

const flush = async () => {
  for (let i = 0; i < 6; i++) await nextTick()
}
const removeButton = (el: HTMLElement, id: number) => el.querySelector<HTMLButtonElement>(`button[aria-label="移除 ${id}"]`)!
const addInput = (el: HTMLElement) => el.querySelector<HTMLInputElement>('input[inputmode="numeric"]')!

describe('TgBotCard allowlist', () => {
  it('removes the id from the list', async () => {
    const el = await mount()
    removeButton(el, 222).click()
    await flush()
    expect(removeButton(el, 222)).toBeNull()
    expect(removeButton(el, 111)).not.toBeNull()
  })

  // 被按的按钮随标签一起消失，焦点会掉到 body：键盘用户要能接着操作。
  it('moves focus to the add input after a keyboard removal, but not after a pointer click', async () => {
    const el = await mount()
    removeButton(el, 111).click() // 键盘激活的 click 事件 detail 为 0
    await flush()
    expect(document.activeElement).toBe(addInput(el))

    addInput(el).blur()
    removeButton(el, 222).dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 })) // 鼠标、触屏：不抢焦点，触屏上会弹出软键盘
    await flush()
    expect(removeButton(el, 222)).toBeNull()
    expect(document.activeElement).not.toBe(addInput(el))
  })
})
