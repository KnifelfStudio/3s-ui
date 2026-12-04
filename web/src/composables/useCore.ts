import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/core'
import { usePolling } from './usePolling'

/** 状态轮询间隔。核心崩溃重启、启动完成都要尽快反映到界面上。 */
const POLL_MS = 3000

export type CoreAction = 'start' | 'stop' | 'restart'

const actions: Record<CoreAction, () => Promise<api.CoreStatus>> = {
  start: api.startCore,
  stop: api.stopCore,
  restart: api.restartCore,
}

/**
 * 核心状态与启停操作。挂载后立即取一次并每隔几秒轮询（见 usePolling）。
 * 状态只属于总览，每次调用得到独立的实例。
 */
export function useCore() {
  const status = ref<api.CoreStatus | null>(null)
  const loadError = ref('')
  /** 正在执行的操作；执行期间禁用所有按钮，避免重复点击。 */
  const busy = ref<CoreAction | null>(null)
  const actionError = ref('')

  // 操作执行期间不轮询，免得中途的状态闪一下；核心重启时状态接口可能比轮询间隔慢，usePolling 不会重叠请求。
  const refresh = usePolling(
    async () => {
      try {
        status.value = await api.getCoreStatus()
        loadError.value = ''
      } catch (e) {
        loadError.value = errorText(e)
      }
    },
    POLL_MS,
    () => busy.value !== null,
  )

  async function run(action: CoreAction) {
    busy.value = action
    actionError.value = ''
    try {
      status.value = await actions[action]()
    } catch (e) {
      actionError.value = errorText(e)
      await refresh() // 失败后核心的真实状态（比如已回到旧配置）以服务端为准
    } finally {
      busy.value = null
    }
  }

  return { status, loadError, busy, actionError, run }
}
