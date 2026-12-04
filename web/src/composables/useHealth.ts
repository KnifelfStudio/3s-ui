import { ref } from 'vue'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import * as api from '../api/health'
import { usePolling } from './usePolling'
import { t } from '../i18n'

/** 后端每 30 秒检查一次，轮询稍密一点，状态变化能较快显示出来。 */
const POLL_MS = 10_000

/** 入站端口的健康状态：定时读后端缓存的结果（页面不可见时暂停），可以立即重查。每次调用得到独立的实例。 */
export function useHealth() {
  const report = ref<api.HealthReport | null>(null)
  const loadError = ref('')
  const checking = ref(false)
  const recheckError = ref('')

  // 刷新失败时保留上一次的结果，并显示原因。
  const refresh = usePolling(async () => {
    try {
      report.value = await api.getHealth()
      loadError.value = ''
    } catch (e) {
      loadError.value = errorText(e)
    }
  }, POLL_MS)

  /** 立即重查。后端限频（几秒一次），太快时提示稍等，不当作故障。 */
  async function recheck() {
    checking.value = true
    recheckError.value = ''
    try {
      report.value = await api.recheckHealth()
    } catch (e) {
      recheckError.value = e instanceof ApiError && e.code === 'rate_limited' ? t('health.recheckTooSoon') : errorText(e)
    } finally {
      checking.value = false
    }
  }

  return { report, loadError, checking, recheckError, recheck, refresh }
}
