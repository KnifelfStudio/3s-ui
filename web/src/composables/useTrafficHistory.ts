import { computed, ref, watch } from 'vue'
import { errorText } from '../api/errors'
import { getTrafficHistory, type HistoryRange, type TrafficHistory } from '../api/traffic'
import { listUsers } from '../api/users'
import { buildSegments, type Dimension } from '../utils/trafficHistory'
import { usePolling } from './usePolling'

/** 当天的数字每 10 秒才增长一次，历史图不需要比分钟更勤地刷新。 */
const POLL_MS = 60_000

/** 流量历史图：范围与维度由调用方切换；维度只是同一份响应的两种看法，不重新请求。状态只属于总览的卡片。 */
export function useTrafficHistory() {
  const range = ref<HistoryRange>('30d')
  const dimension = ref<Dimension>('total')
  const history = ref<TrafficHistory | null>(null)
  const loadError = ref('')
  const loading = ref(false)
  const names = ref(new Map<number, string>())

  // 切换范围时旧请求可能比新请求更晚返回；只认最后一次发出的。
  let latest = 0
  async function load() {
    const mine = ++latest
    loading.value = true
    try {
      const [h, users] = await Promise.all([
        getTrafficHistory(range.value),
        // 名字只是标注：取不到（比如令牌没有权限）就显示 #id，不让图表失败。
        listUsers().catch(() => null),
      ])
      if (mine !== latest) return
      history.value = h
      if (users) names.value = new Map(users.map((u) => [u.id, u.name]))
      loadError.value = ''
    } catch (e) {
      if (mine === latest) loadError.value = errorText(e)
    } finally {
      if (mine === latest) loading.value = false
    }
  }

  usePolling(load, POLL_MS)
  // 直接调用 load 而不是 usePolling 返回的 refresh：后者在上一次请求未完成时会跳过，切换范围就看不到新数据。
  watch(range, () => void load())

  const segments = computed(() =>
    history.value ? buildSegments(history.value, dimension.value, (id) => names.value.get(id) ?? `#${id}`) : [],
  )

  return { range, dimension, history, segments, loading, loadError }
}
