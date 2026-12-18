// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'

const openChat = vi.hoisted(() => vi.fn())
vi.mock('../api/agent', () => ({ openChat, forgetMemory: vi.fn() }))

import { useAgentChat } from './useAgentChat'

// 退出登录时清掉对话并中止在途的回答；被中止的请求收尾时不能把内容写回来。
describe('useAgentChat.reset', () => {
  it('clears the conversation and ignores the aborted request finishing afterwards', async () => {
    openChat.mockImplementation(
      (_h: unknown, signal: AbortSignal) =>
        new Promise((_resolve, reject) => signal.addEventListener('abort', () => reject(new Error('aborted')))),
    )
    const chat = useAgentChat()
    expect(chat.send('hello')).toBe(true)
    expect(chat.turns.value).toHaveLength(2)

    chat.reset()
    await new Promise((r) => setTimeout(r, 0)) // 让被中止的请求走完 catch/finally
    expect(chat.turns.value).toEqual([])
    expect(chat.sending.value).toBe(false)
  })
})
