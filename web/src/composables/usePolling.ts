import { onBeforeUnmount, onMounted } from 'vue'

/**
 * 挂载后立即加载一次，之后每隔 intervalMs 再加载一次。页面不可见（切到别的标签页）时暂停，回来时立刻刷新。
 * 上一次请求还没回来就不发下一次（慢接口不会堆积请求）；paused 返回 true 时跳过本轮（比如正在执行会改变状态的操作）。
 * 返回带同样防重入保护的 refresh，调用方需要立即刷新时用它。load 自己处理错误。
 */
export function usePolling(load: () => Promise<void>, intervalMs: number, paused: () => boolean = () => false) {
  let timer: ReturnType<typeof setInterval> | undefined
  let inFlight = false

  async function refresh() {
    if (inFlight) return
    inFlight = true
    try {
      await load()
    } finally {
      inFlight = false
    }
  }

  function onVisibility() {
    if (document.visibilityState === 'visible') void refresh()
  }

  onMounted(() => {
    void refresh()
    timer = setInterval(() => {
      if (document.visibilityState === 'visible' && !paused()) void refresh()
    }, intervalMs)
    document.addEventListener('visibilitychange', onVisibility)
  })
  onBeforeUnmount(() => {
    clearInterval(timer)
    document.removeEventListener('visibilitychange', onVisibility)
  })

  return refresh
}
