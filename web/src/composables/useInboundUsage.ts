import { onMounted, ref } from 'vue'
import { getTraffic, type TrafficReport } from '../api/traffic'
import { listUsers, type User } from '../api/users'
import { usePolling } from './usePolling'

/** 与用户页、用量采集的节奏一致：采集器每 10 秒入账一次，更频繁看不到变化。 */
const POLL_MS = 10_000

/**
 * 入站页要用到的、来自用户的数据：绑定了入站的用户（挂载时取一次，用户数与展开的列表都从它来）
 * 与本周期流量（定时刷新）。两样都只是展示，取失败不影响入站列表：users 为 null、trafficFailed 为 true，页面显示"—"。
 */
export function useInboundUsage() {
  /** null：没取到（还在取、或失败了）。 */
  const users = ref<User[] | null>(null)
  const usersFailed = ref(false)
  const traffic = ref<TrafficReport | null>(null)
  const trafficFailed = ref(false)

  onMounted(async () => {
    try {
      users.value = await listUsers()
    } catch {
      usersFailed.value = true
    }
  })

  // 失败时丢掉旧数字：合计要么是此刻的，要么是"—"，不拿过期的当现状。
  usePolling(async () => {
    try {
      traffic.value = await getTraffic()
      trafficFailed.value = false
    } catch {
      traffic.value = null
      trafficFailed.value = true
    }
  }, POLL_MS)

  return { users, usersFailed, traffic, trafficFailed }
}
