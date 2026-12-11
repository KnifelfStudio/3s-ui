// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { t } from '../i18n'
import { applyEvent, eventError, historyFor, type AgentEvent, type Turn } from './agent'

const empty: Turn = { role: 'assistant', content: '', steps: [] }
const apply = (...events: AgentEvent[]) => events.reduce(applyEvent, empty)

describe('applyEvent', () => {
  it('collects steps and the answer', () => {
    expect(
      apply(
        { type: 'start' },
        { type: 'step', id: 'c1', tool: 'logs', args: '{"source":"core"}' },
        { type: 'result', id: 'c1', tool: 'logs', text: 'lines' },
        { type: 'answer', text: '好' },
      ),
    ).toEqual({ role: 'assistant', content: '好', steps: [{ id: 'c1', tool: 'logs', args: '{"source":"core"}', data: 'lines', failed: false }] })
  })

  it('keeps the error', () => {
    expect(apply({ type: 'error', code: 'model_error', text: 'boom' }).error).toBe('boom')
  })

  // 有的接口每一轮都从 call_0 编号。
  it('puts a result on the pending step when ids repeat', () => {
    const turn = apply(
      { type: 'step', id: 'call_0', tool: 'status' },
      { type: 'result', id: 'call_0', text: 'a' },
      { type: 'step', id: 'call_0', tool: 'inbounds' },
      { type: 'result', id: 'call_0', text: 'b', failed: true },
    )
    expect(turn.steps.map((s) => [s.tool, s.data, s.failed])).toEqual([['status', 'a', false], ['inbounds', 'b', true]])
  })
})

describe('eventError', () => {
  it('words each error code, keeping what the model service said', () => {
    expect(eventError({ type: 'error', code: 'model_error', text: 'boom' })).toBe(t('agent.modelError', { message: 'boom' }))
    expect(eventError({ type: 'error', code: 'unavailable', text: 'x' })).toBe(t('errors.unavailable'))
    expect(eventError({ type: 'error', code: 'internal', text: 'x' })).toBe(t('errors.internal'))
  })
})

describe('historyFor', () => {
  const user = (content: string): Turn => ({ role: 'user', content, steps: [] })
  const assistant = (content: string): Turn => ({ role: 'assistant', content, steps: [{ id: 'c', tool: 'logs', args: '', data: 'secret-ish' }] })

  it('sends only the words, skipping turns that never got an answer', () => {
    expect(historyFor([user('a'), { ...empty, error: 'boom' }, user('b'), assistant('c'), user('d')])).toEqual([
      { role: 'user', content: 'a' },
      { role: 'user', content: 'b' },
      { role: 'assistant', content: 'c' },
      { role: 'user', content: 'd' },
    ])
  })

  it('keeps the latest messages that fit in 48 KiB, starting with a question', () => {
    const long = '长'.repeat(5000) // 每个 3 字节，约 15 KiB
    const got = historyFor([user('1'), assistant(long), user('2'), assistant(long), user('3'), assistant(long), user('4'), assistant(long), user('last')])
    expect(got[0]).toEqual({ role: 'user', content: '2' })
    expect(got.at(-1)).toEqual({ role: 'user', content: 'last' })
    expect(new TextEncoder().encode(JSON.stringify({ messages: got })).length).toBeLessThan(64 * 1024)
  })

  it('always sends the question itself', () => {
    expect(historyFor([user('长'.repeat(30000))])).toHaveLength(1)
  })
})
