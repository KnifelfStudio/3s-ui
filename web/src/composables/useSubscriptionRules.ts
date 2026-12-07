import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/subscriptionRules'
import { reorderedIds } from '../utils/subscriptionRules'

/**
 * 订阅的分流表与规则集目录（设置里的「订阅规则管理」）。没有后台状态，不轮询；
 * 改动以服务端返回的为准（兜底的位置、去向的校验都在服务端）。
 */
export function useSubscriptionRules() {
  const rules = ref<api.SubscriptionRule[]>([])
  const catalog = ref<api.CatalogItem[]>([])
  const loaded = ref(false)
  const loadError = ref('')

  const apply = (all: api.SubscriptionRules) => {
    rules.value = all.rules
    catalog.value = all.catalog
  }

  async function load() {
    loadError.value = ''
    try {
      apply(await api.listSubscriptionRules())
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  const replace = (updated: api.SubscriptionRule) => (rules.value = rules.value.map((r) => (r.id === updated.id ? updated : r)))

  async function add(set: string) {
    const created = await api.addSubscriptionRule(set)
    // 新行落在兜底之前：重新排一遍，不在这里猜位置。
    const fallback = rules.value.filter((r) => r.type === 'MATCH')
    rules.value = [...rules.value.filter((r) => r.type !== 'MATCH'), created, ...fallback]
  }

  const setTarget = async (id: number, target: api.RuleTarget) => replace(await api.updateSubscriptionRule(id, { target }))
  const setEnabled = async (id: number, enabled: boolean) => replace(await api.updateSubscriptionRule(id, { enabled }))

  async function remove(id: number) {
    await api.deleteSubscriptionRule(id)
    rules.value = rules.value.filter((r) => r.id !== id)
  }

  /** from、to 是 movableRules（不含兜底）里的下标：先在页面上挪（拖拽要立即看到结果），再提交；失败重新加载并抛出。 */
  async function move(from: number, to: number) {
    const ids = reorderedIds(rules.value, from, to)
    if (ids.every((id, i) => id === rules.value[i]?.id)) return
    const byId = new Map(rules.value.map((r) => [r.id, r]))
    rules.value = ids.map((id) => byId.get(id) as api.SubscriptionRule)
    try {
      apply(await api.reorderSubscriptionRules(ids))
    } catch (e) {
      await load()
      throw e
    }
  }

  async function reset() {
    apply(await api.resetSubscriptionRules())
  }

  return { rules, catalog, loaded, loadError, load, add, setTarget, setEnabled, remove, move, reset }
}
