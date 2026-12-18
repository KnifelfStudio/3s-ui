import { onBeforeUnmount, onMounted, ref } from 'vue'
import { listInbounds, type Inbound } from '../api/inbounds'
import * as api from '../api/users'
import { getTraffic, type TrafficReport } from '../api/traffic'
import { errorText } from '../api/errors'

/** 用量与状态的刷新间隔：采集器每 10 秒入账一次，更频繁的刷新看不到变化。 */
const POLL_MS = 10_000

/** 用户列表与操作（挂载后定时刷新，已用流量与状态随之更新）。列表只属于用户页，每次调用得到独立的实例；入站只读，用来让用户选择绑定哪些。 */
export function useUsers() {
  const users = ref<api.User[]>([])
  const inbounds = ref<Inbound[]>([])
  const loaded = ref(false)
  const loadError = ref('')
  /** 流量采集是否可用（核心要带统计接口）；用量本身在每个用户的 used_bytes 里。 */
  const traffic = ref<TrafficReport | null>(null)

  // 流量只是展示：取不到就保留上一次的数字，下一轮再试，不打扰用户。
  async function refreshTraffic() {
    try {
      traffic.value = await getTraffic()
    } catch {
      /* 见上 */
    }
  }

  // 每次本地改动列表就加一。定时刷新发出请求时记下它：返回时若已变，说明期间有改动（开关、编辑、删除）落了地，
  // 这份响应可能还是改动之前的快照，丢掉它，免得把刚完成的改动盖回去；下一轮再取。
  let generation = 0

  // 定时刷新只换用户列表，不动入站；失败同样保留上一次的。
  async function refreshUsers() {
    const started = generation
    try {
      const list = await api.listUsers()
      if (started === generation) users.value = list
    } catch {
      /* 见上 */
    }
  }

  async function load() {
    loadError.value = ''
    try {
      ;[users.value, inbounds.value] = await Promise.all([api.listUsers(), listInbounds(), refreshTraffic()])
      generation++
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  // 改动都以服务端返回的为准，不在本地猜。
  function replace(updated: api.User) {
    generation++
    users.value = users.value.map((u) => (u.id === updated.id ? updated : u))
  }

  async function create(input: api.UserInput) {
    const created = await api.createUser(input)
    generation++
    users.value = [...users.value, created]
    return created
  }

  async function update(id: number, input: api.UserInput) {
    const updated = await api.updateUser(id, input)
    replace(updated)
    return updated
  }

  async function setEnabled(id: number, enabled: boolean) {
    replace(await api.setUserEnabled(id, enabled))
  }

  async function remove(id: number) {
    await api.deleteUser(id)
    generation++
    users.value = users.value.filter((u) => u.id !== id)
  }

  let timer: ReturnType<typeof setInterval> | undefined
  onMounted(() => {
    timer = setInterval(() => {
      if (document.visibilityState !== 'visible') return
      // 首次加载没成功时（面板刚重启、网络抖动）整个页面是空的：定时器改为重试完整的加载，成功后才转入只刷新用户与流量。
      if (!loaded.value) void load()
      else void Promise.all([refreshUsers(), refreshTraffic()])
    }, POLL_MS)
  })
  onBeforeUnmount(() => clearInterval(timer))

  return { users, inbounds, loaded, loadError, traffic, load, create, update, setEnabled, remove }
}
