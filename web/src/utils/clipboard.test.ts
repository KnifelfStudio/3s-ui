// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { copyText } from './clipboard'

describe('copyText', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  it('有 navigator.clipboard 时直接用它', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    await copyText('abc', document.body)
    expect(writeText).toHaveBeenCalledWith('abc')
  })

  // 面板默认是 http：没有 navigator.clipboard，退回 execCommand，复制的是锚点旁临时文本框里选中的文字。
  it.each([
    ['execCommand 成功', true, false],
    ['execCommand 失败', false, true],
  ])('%s', async (_name, ok, rejects) => {
    vi.stubGlobal('navigator', {})
    const button = document.body.appendChild(document.createElement('button'))
    let copied: string | undefined
    document.execCommand = vi.fn(() => {
      const area = button.nextElementSibling as HTMLTextAreaElement
      copied = area.value.slice(area.selectionStart, area.selectionEnd)
      return ok
    })
    const p = copyText('abc', button)
    await (rejects ? expect(p).rejects.toThrow() : expect(p).resolves.toBeUndefined())
    expect(copied).toBe('abc')
    expect(document.querySelector('textarea')).toBeNull()
  })
})
