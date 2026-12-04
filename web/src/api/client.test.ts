// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { request, setUnauthorizedHandler, setUnauthorizedHold } from './client'

const unauthorized = () => new Response(JSON.stringify({ error: { code: 'unauthorized', message: 'no session' } }), { status: 401 })

let handler: ReturnType<typeof vi.fn<() => void>>

beforeEach(() => {
  handler = vi.fn<() => void>()
  setUnauthorizedHandler(handler)
  vi.stubGlobal('fetch', vi.fn(async () => unauthorized()))
})

afterEach(() => {
  setUnauthorizedHold(false)
  vi.unstubAllGlobals()
})

describe('401 handling', () => {
  it('calls the global handler and still rejects', async () => {
    await expect(request('GET', 'core')).rejects.toMatchObject({ code: 'unauthorized' })
    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('does not call the handler for a request that expects 401', async () => {
    await expect(request('GET', 'account', undefined, { expectUnauthorized: true })).rejects.toMatchObject({ code: 'unauthorized' })
    expect(handler).not.toHaveBeenCalled()
  })

  // 备份导入成功后面板重启、旧会话必然失效：读完"怎么重新登录"之前，后台轮询的 401 不能把页面跳走。
  it('holds the global handler while a hold is set, and resumes after it is released', async () => {
    setUnauthorizedHold(true)
    await expect(request('GET', 'core')).rejects.toMatchObject({ code: 'unauthorized' })
    expect(handler).not.toHaveBeenCalled()

    setUnauthorizedHold(false)
    await expect(request('GET', 'core')).rejects.toMatchObject({ code: 'unauthorized' })
    expect(handler).toHaveBeenCalledTimes(1)
  })
})
