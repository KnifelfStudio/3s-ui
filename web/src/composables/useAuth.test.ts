// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

// 探测函数用手写的桩而不是 vi.fn：按顺序给出每次探测的结果，并数调用次数。
const probe = vi.hoisted(() => ({ results: [] as Array<'ok' | 401 | 502>, calls: 0 }))
vi.mock('../api/auth', () => ({
  getAccount: async () => {
    // 每次现取：resetModules 之后 useAuth 认的是新载入的 ApiError 类，抛旧类的实例它认不出来。
    const { ApiError } = await import('../api/client')
    probe.calls++
    const r = probe.results.shift() ?? 'ok'
    if (r === 'ok') return { username: 'admin', must_change: false }
    throw new ApiError(r, r === 401 ? 'unauthenticated' : 'bad_gateway', 'no')
  },
}))

// 登录状态是模块级单例：每个用例重新载入模块。
async function freshAuth() {
  vi.resetModules()
  const { useAuth } = await import('./useAuth')
  return useAuth()
}

describe('useAuth.ensureLoaded', () => {
  beforeEach(() => {
    probe.results = []
    probe.calls = 0
  })

  it('probes once when the session is valid', async () => {
    const auth = await freshAuth()
    await auth.ensureLoaded()
    await auth.ensureLoaded()
    expect(probe.calls).toBe(1)
    expect(auth.isAuthenticated.value).toBe(true)
  })

  it('remembers a 401 as "not logged in"', async () => {
    probe.results = [401]
    const auth = await freshAuth()
    await auth.ensureLoaded()
    await auth.ensureLoaded()
    expect(probe.calls).toBe(1)
    expect(auth.isAuthenticated.value).toBe(false)
  })

  // 面板重启的几秒钟里刷新页面：探测失败不是"没登录"，下一次导航要再试。
  it('probes again after a server or network failure', async () => {
    probe.results = [502, 'ok']
    const auth = await freshAuth()
    await auth.ensureLoaded()
    expect(auth.isAuthenticated.value).toBe(false)
    await auth.ensureLoaded()
    expect(probe.calls).toBe(2)
    expect(auth.isAuthenticated.value).toBe(true)
  })
})
