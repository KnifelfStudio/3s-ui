import { computed, ref, type Ref } from 'vue'
import { errorText } from '../api/errors'
import { listInbounds, listProtocols, type Inbound, type ProtocolInfo } from '../api/inbounds'
import * as api from '../api/routeRules'
import { listUsers, type User } from '../api/users'
import { localizeFields } from '../utils/backendText'
import { moveItem } from '../utils/routeRules'

/**
 * 路由规则、条件定义、兜底设置，以及条件里要选、列表里要显示名字的入站与用户（5.5；协议表用来提示哪些入站的用户匹配不到）。
 * 规则没有后台状态，不轮询；
 * 改动以服务端返回的为准（它做了规范化）。
 */
export function useRouteRules() {
  const rules = ref<api.RouteRule[]>([])
  const rawCatalog = ref<api.RouteRuleCatalog>({ conditions: [], actions: [], builtin: [] })
  // 条件的文字由后端给出（中文），按当前语言换成译文，见 useOutbounds。
  const catalog = computed(() => ({ ...rawCatalog.value, conditions: localizeFields('condition', rawCatalog.value.conditions) }))
  const settings = ref<api.RouteSettings>({ final: 'direct', outbounds: [] })
  const inbounds = ref<Inbound[]>([])
  const users = ref<User[]>([])
  const protocols = ref<ProtocolInfo[]>([])
  const loaded = ref(false)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      ;[rules.value, rawCatalog.value, settings.value, inbounds.value, users.value, protocols.value] = await Promise.all([
        api.listRouteRules(),
        api.getRouteRuleCatalog(),
        api.getRouteSettings(),
        listInbounds(),
        listUsers(),
        listProtocols(),
      ])
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  const replace = (updated: api.RouteRule) => (rules.value = rules.value.map((r) => (r.id === updated.id ? updated : r)))

  async function create(input: api.RouteRuleInput) {
    const created = await api.createRouteRule(input)
    rules.value = [...rules.value, created]
  }

  async function update(id: number, input: api.RouteRuleInput) {
    replace(await api.updateRouteRule(id, input))
  }

  async function setEnabled(id: number, enabled: boolean) {
    replace(await api.setRouteRuleEnabled(id, enabled))
  }

  async function remove(id: number) {
    await api.deleteRouteRule(id)
    rules.value = rules.value.filter((r) => r.id !== id)
  }

  const move = (from: number, to: number) => moveOrdered(rules, from, to, api.reorderRouteRules, load)

  async function saveFinal(final: string) {
    settings.value = await api.updateRouteSettings(final)
  }

  return { rules, catalog, settings, inbounds, users, protocols, loaded, loadError, load, create, update, setEnabled, remove, move, saveFinal }
}

/**
 * 把有序列表的第 from 条挪到第 to 条：先在页面上挪（拖拽要立即看到结果），再提交整个顺序、以服务端返回的为准；
 * 失败则重新加载服务端的顺序并抛出错误。路由规则与 DNS 规则共用。
 */
export async function moveOrdered<T extends { id: number }>(list: Ref<T[]>, from: number, to: number, save: (ids: number[]) => Promise<T[]>, reload: () => Promise<void>) {
  const next = moveItem(list.value, from, to)
  if (next.every((r, i) => r.id === list.value[i]?.id)) return
  list.value = next
  try {
    list.value = await save(next.map((r) => r.id))
  } catch (e) {
    await reload()
    throw e
  }
}
