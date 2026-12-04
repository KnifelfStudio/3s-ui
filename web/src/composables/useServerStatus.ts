import { ref } from 'vue'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import * as api from '../api/system'
import { emptyStatusSeries, pushStatus } from '../utils/vitals'
import { usePolling } from './usePolling'

/** 后端每 2 秒采样一次，轮询再密也不会有新数据。 */
const POLL_MS = 3000

/**
 * 服务器状态。挂载后立即取一次并定时轮询；状态只属于总览，每次调用得到独立的实例。
 * series 是迷你曲线的数据：每次轮询到的读数存进定长数组（只在页面打开期间有，刷新即清空）。
 */
export function useServerStatus() {
  const status = ref<api.SystemStatus | null>(null)
  const series = ref(emptyStatusSeries())
  const loadError = ref('')

  usePolling(async () => {
    try {
      const next = await api.getSystemStatus()
      status.value = next
      series.value = pushStatus(series.value, next)
      loadError.value = ''
    } catch (e) {
      // 面板刚启动、第一轮采样还没完成：不是故障，下一轮就有了。
      if (e instanceof ApiError && e.code === 'not_ready') return
      loadError.value = errorText(e)
    }
  }, POLL_MS)

  return { status, series, loadError }
}
