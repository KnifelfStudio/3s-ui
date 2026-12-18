// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h } from 'vue'
import { usePolling } from './usePolling'

const INTERVAL = 1000

let visibility: 'visible' | 'hidden'

beforeEach(() => {
  vi.useFakeTimers()
  visibility = 'visible'
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility })
})

afterEach(() => {
  vi.useRealTimers()
})

/** 在一个真实的组件里调用 usePolling（它依赖 onMounted/onBeforeUnmount），返回 refresh 与卸载函数。 */
function mountPolling(load: () => Promise<void>, paused?: () => boolean) {
  let refresh!: () => Promise<void>
  const app = createApp(
    defineComponent({
      setup() {
        refresh = usePolling(load, INTERVAL, paused)
        return () => h('div')
      },
    }),
  )
  app.mount(document.createElement('div'))
  return { refresh, unmount: () => app.unmount() }
}

function setVisibility(v: 'visible' | 'hidden') {
  visibility = v
  document.dispatchEvent(new Event('visibilitychange'))
}

/** 一个手动完成的请求，模拟"慢接口"。 */
function slowLoad() {
  const resolvers: Array<() => void> = []
  const load = vi.fn(() => new Promise<void>((resolve) => resolvers.push(resolve)))
  return { load, finish: () => resolvers.shift()?.() }
}

describe('usePolling', () => {
  it('挂载后立即加载一次，之后每个间隔加载一次', async () => {
    const load = vi.fn(async () => {})
    mountPolling(load)
    expect(load).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(3 * INTERVAL)
    expect(load).toHaveBeenCalledTimes(4)
  })

  it('上一次请求没回来就不发下一次，回来之后恢复', async () => {
    const { load, finish } = slowLoad()
    mountPolling(load)
    await vi.advanceTimersByTimeAsync(3 * INTERVAL)
    expect(load).toHaveBeenCalledTimes(1)

    finish()
    await vi.advanceTimersByTimeAsync(INTERVAL)
    expect(load).toHaveBeenCalledTimes(2)
  })

  it('请求在途时手动 refresh 不丢：回来之后补一次，拿到改动之后的数据', async () => {
    const { load, finish } = slowLoad()
    const { refresh } = mountPolling(load)
    void refresh()
    void refresh() // 多次合并成一次补读
    expect(load).toHaveBeenCalledTimes(1)

    finish()
    await vi.advanceTimersByTimeAsync(0)
    expect(load).toHaveBeenCalledTimes(2)
    finish()
    await vi.advanceTimersByTimeAsync(0)
    expect(load).toHaveBeenCalledTimes(2)
  })

  it('请求抛错也要放开防重入，不能把后面的轮询卡死', async () => {
    // 约定是 load 自己处理错误；这里只确认即使它没处理，防重入标志也会复位。
    const load = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('boom')).mockResolvedValue(undefined)
    const { refresh } = mountPolling(load)
    await vi.advanceTimersByTimeAsync(0)

    await expect(refresh()).rejects.toThrow('boom')
    await refresh()
    expect(load).toHaveBeenCalledTimes(3)
  })

  it('paused 为真时跳过定时轮询，恢复后继续', async () => {
    let paused = true
    const load = vi.fn(async () => {})
    mountPolling(load, () => paused)
    expect(load).toHaveBeenCalledTimes(1) // 挂载时的第一次不受 paused 影响

    await vi.advanceTimersByTimeAsync(3 * INTERVAL)
    expect(load).toHaveBeenCalledTimes(1)

    paused = false
    await vi.advanceTimersByTimeAsync(INTERVAL)
    expect(load).toHaveBeenCalledTimes(2)
  })

  it('页面不可见时暂停，重新可见时立即刷新一次', async () => {
    const load = vi.fn(async () => {})
    mountPolling(load)

    setVisibility('hidden')
    await vi.advanceTimersByTimeAsync(3 * INTERVAL)
    expect(load).toHaveBeenCalledTimes(1)

    setVisibility('visible')
    expect(load).toHaveBeenCalledTimes(2) // 不用等下一个间隔
  })

  it('变为不可见的那一刻不刷新', () => {
    const load = vi.fn(async () => {})
    mountPolling(load)
    setVisibility('hidden')
    expect(load).toHaveBeenCalledTimes(1)
  })

  it('返回的 refresh 同样不重叠', async () => {
    const { load, finish } = slowLoad()
    const { refresh } = mountPolling(load)
    void refresh()
    void refresh()
    expect(load).toHaveBeenCalledTimes(1)

    finish()
    await vi.advanceTimersByTimeAsync(0)
    void refresh()
    expect(load).toHaveBeenCalledTimes(2)
  })

  it('卸载后停止轮询并移除可见性监听', async () => {
    const load = vi.fn(async () => {})
    const { unmount } = mountPolling(load)
    unmount()

    await vi.advanceTimersByTimeAsync(3 * INTERVAL)
    setVisibility('hidden')
    setVisibility('visible')
    expect(load).toHaveBeenCalledTimes(1)
  })
})
