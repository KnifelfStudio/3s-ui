import { ref } from 'vue'
import { ApiError } from '../api/client'
import * as api from '../api/connections'
import { errorText } from '../api/errors'
import { listInbounds } from '../api/inbounds'
import { listUsers } from '../api/users'
import { emptyConnSeries, pushConnections } from '../utils/connections'
import { usePolling } from './usePolling'

/** 刷新间隔：几秒一轮足够看出连接的增减，又不让核心的接口一直忙。 */
const POLL_MS = 3000

/**
 * 在线连接：定时刷新的连接列表（页面不可见时暂停），用户与入站的名字，断开操作；
 * series 是 TCP/UDP 条数的迷你曲线（只在页面打开期间有）。
 * 只要数量的地方（总览）传 names: false，不去取用户与入站的名字。
 */
export function useConnections({ names = true }: { names?: boolean } = {}) {
  const report = ref<api.ConnectionsReport | null>(null)
  const series = ref(emptyConnSeries())
  const loadError = ref('')
  const userNames = ref<ReadonlyMap<number, string>>(new Map())
  const inboundNames = ref<ReadonlyMap<number, string>>(new Map())

  // 名字只是展示：取不到就显示 #id。列表里出现不认识的 id（页面打开后新建的用户、入站）时重取，每个 id 只试一次，
  // 免得一个已删除的 id 让每一轮都多发两个请求。
  const tried = new Set<string>()
  async function ensureNames(conns: api.Connection[]) {
    const unknown = conns.flatMap((c) => [
      ...(c.user_id && !userNames.value.has(c.user_id) ? [`u${c.user_id}`] : []),
      ...(c.inbound_id && !inboundNames.value.has(c.inbound_id) ? [`i${c.inbound_id}`] : []),
    ])
    if (!unknown.some((k) => !tried.has(k))) return
    unknown.forEach((k) => tried.add(k))
    try {
      const [users, inbounds] = await Promise.all([listUsers(), listInbounds()])
      userNames.value = new Map(users.map((u) => [u.id, u.name]))
      inboundNames.value = new Map(inbounds.map((i) => [i.id, i.name]))
    } catch {
      /* 见上 */
    }
  }

  // 刷新失败时保留上一次的列表，并显示原因。
  async function load() {
    try {
      const r = await api.listConnections()
      report.value = r
      series.value = pushConnections(series.value, r)
      loadError.value = ''
      if (names) await ensureNames(r.connections)
    } catch (e) {
      loadError.value = errorText(e)
    }
  }
  const refresh = usePolling(load, POLL_MS)

  // 断开成功后先在本地去掉，不等下一轮：正在进行的那一轮刷新会让 refresh 直接返回。
  function drop(keep: (c: api.Connection) => boolean) {
    if (report.value) report.value = { ...report.value, connections: report.value.connections.filter(keep) }
  }

  /** 断开一条连接。它恰好已经结束（connection_not_found）也算完成。 */
  async function close(id: string) {
    try {
      await api.closeConnection(id)
    } catch (e) {
      if (!(e instanceof ApiError && e.code === 'connection_not_found')) throw e
    }
    drop((c) => c.id !== id)
    void refresh()
  }

  /** 断开认出是这个用户的全部连接，返回断开了几条。 */
  async function closeUser(userId: number) {
    const { closed } = await api.closeUserConnections(userId)
    drop((c) => c.user_id !== userId)
    void refresh()
    return closed
  }

  return { report, series, loadError, userNames, inboundNames, close, closeUser }
}
