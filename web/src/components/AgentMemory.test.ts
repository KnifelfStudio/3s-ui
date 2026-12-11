// @vitest-environment happy-dom
import { createApp, h, nextTick, type App, type Component } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useAgentSettings } from '../composables/useAgentSettings'
import { ApiError } from '../api/client'
import { i18n, t } from '../i18n'
import AgentMemoryCard from './AgentMemoryCard.vue'
import AgentSteps from './AgentSteps.vue'

const api = vi.hoisted(() => ({
  getAgentSettings: vi.fn(async () => ({ base_url: '', model: '', key_set: false, enabled: false, memory: false })),
  setAgentMemory: vi.fn(async (on: boolean) => ({ base_url: '', model: '', key_set: false, enabled: false, memory: on })),
  getMemory: vi.fn(async () => ({ text: '整理后', can_restore: true, tidied_at: '2026-12-11T08:00:00Z' })),
  saveMemory: vi.fn(),
  restoreMemory: vi.fn(),
  forgetMemory: vi.fn(async () => {}),
}))
vi.mock('../api/agent', () => api)

let app: App | undefined
afterEach(() => {
  app?.unmount()
  document.body.innerHTML = ''
})

const flush = async () => {
  for (let i = 0; i < 3; i++) await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

async function mount(component: Component, props?: Record<string, unknown>) {
  const el = document.body.appendChild(document.createElement('div'))
  app = createApp({ render: () => h(component, props) }).use(i18n)
  app.mount(el)
  await flush()
  return el
}

const button = (root: ParentNode, label: string) => [...root.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!

describe('AgentMemoryCard', () => {
  it('switches memory on', async () => {
    await useAgentSettings().load()
    const el = await mount(AgentMemoryCard)
    el.querySelector<HTMLButtonElement>('[role="switch"]')!.click()
    await flush()
    expect(api.setAgentMemory).toHaveBeenCalledWith(true)
    expect(useAgentSettings().status.value?.memory).toBe(true)
  })

  it('shows the restored text after confirming', async () => {
    const el = await mount(AgentMemoryCard)
    expect(el.querySelector('textarea')!.value).toBe('整理后')
    api.restoreMemory.mockImplementation(async () => {
      api.getMemory.mockImplementation(async () => ({ text: '整理前', can_restore: false, tidied_at: '' }))
    })
    button(el, t('agent.memory.restore')).click()
    await flush()
    button(document.querySelector('[role="alertdialog"]')!, t('agent.memory.restore')).click()
    await flush()
    expect(el.querySelector('textarea')!.value).toBe('整理前')
    expect(button(el, t('agent.memory.restore')).disabled).toBe(true)
  })
})

describe('AgentMemoryCard conflict', () => {
  it('sends what the edit started from, and offers the latest text when it changed meanwhile', async () => {
    api.getMemory.mockImplementation(async () => ({ text: '旧', can_restore: false, tidied_at: '' }))
    api.saveMemory.mockImplementation(async () => {
      throw new ApiError(409, 'memory_changed', '')
    })
    const el = await mount(AgentMemoryCard)
    expect(button(el, t('agent.memory.reload'))).toBeUndefined()
    const area = el.querySelector('textarea')!
    area.value = '我改的'
    area.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    button(el, t('common.save')).click()
    await flush()
    expect(api.saveMemory).toHaveBeenCalledWith('旧', '我改的')
    expect(el.textContent).toContain(t('errors.memory_changed'))
    expect(el.querySelector('textarea')!.value).toBe('我改的') // 没经同意不丢掉正在改的
    api.getMemory.mockImplementation(async () => ({ text: '新', can_restore: false, tidied_at: '' }))
    button(el, t('agent.memory.reload')).click()
    await flush()
    expect(el.querySelector('textarea')!.value).toBe('新')
    expect(button(el, t('agent.memory.reload'))).toBeUndefined()
  })
})

describe('AgentSteps', () => {
  it('shows what was remembered and undoes it', async () => {
    const el = await mount(AgentSteps, { running: false, steps: [{ id: '1', tool: 'remember', args: '{}', data: '节点套了 CF' }] })
    expect(el.textContent).toContain(t('agent.remembered', { entry: '节点套了 CF' }))
    button(el, t('agent.undo')).click()
    await flush()
    expect(api.forgetMemory).toHaveBeenCalledWith('节点套了 CF')
    expect(el.textContent).toContain(t('agent.undone'))
    expect(button(el, t('agent.undo'))).toBeUndefined()
  })

  it('says why something was not remembered', async () => {
    const el = await mount(AgentSteps, { running: false, steps: [{ id: '2', tool: 'remember', args: '{}', data: 'memory is full', failed: true }] })
    expect(el.textContent).toContain(t('agent.notRemembered', { reason: 'memory is full' }))
  })
})
