// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useAgentSettings } from '../composables/useAgentSettings'
import { i18n, t } from '../i18n'
import AgentCard from './AgentCard.vue'

const api = vi.hoisted(() => ({
  status: { base_url: 'https://api.example.com/v1', model: 'm', key_set: true, enabled: true },
  getAgentSettings: vi.fn(),
  saveAgentSettings: vi.fn(),
  clearAgentSettings: vi.fn(),
}))
vi.mock('../api/agent', () => api)
// 后端每次读回来的都是一个新对象。
api.getAgentSettings.mockImplementation(async () => ({ ...api.status }))
api.saveAgentSettings.mockImplementation(async () => ({ ...api.status }))

let app: App | undefined
afterEach(() => app?.unmount())

const flush = async () => {
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

async function mount() {
  const el = document.createElement('div')
  app = createApp(AgentCard).use(i18n)
  app.mount(el)
  await flush()
  const inputs = () => [...el.querySelectorAll('input')]
  const type = (i: number, value: string) => {
    inputs()[i]!.value = value
    inputs()[i]!.dispatchEvent(new Event('input', { bubbles: true }))
  }
  return { el, inputs, type }
}

describe('AgentCard', () => {
  // 打开诊断助手会重新读一次设置：正在填的内容不能被冲掉。
  it('keeps unsaved input when the settings are read again', async () => {
    const { inputs, type } = await mount()
    type(0, 'https://other.example.net/v1')
    type(2, 'sk-typed')
    await useAgentSettings().load()
    await flush()
    expect(inputs().map((i) => i.value)).toEqual(['https://other.example.net/v1', 'm', 'sk-typed'])
  })

  it('empties the key field after saving, even when nothing else changed', async () => {
    const { el, inputs, type } = await mount()
    type(2, 'sk-new')
    await flush()
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await flush()
    expect(api.saveAgentSettings).toHaveBeenCalledWith('https://api.example.com/v1', 'm', 'sk-new')
    expect(el.textContent).toContain(t('agent.saved'))
    expect(inputs()[2]!.value).toBe('')
  })
})
