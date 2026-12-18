import { computed, ref } from 'vue'
import { listDnsServers, type DnsServer } from '../api/dns'
import { errorText } from '../api/errors'
import * as api from '../api/outbounds'
import { toast } from 'vue-sonner'
import { createRouteRule, getRouteSettings, listRouteRules, type RouteRule } from '../api/routeRules'
import { t } from '../i18n'
import { localizeTypes } from '../utils/backendText'
import type { OutboundRefs } from '../utils/outbounds'

/**
 * 出站列表与操作。出站不会自己变化（没有后台状态），所以不轮询；改动都以服务端返回的为准（它补全了默认值）。
 * 同时取路由规则、兜底出站与 DNS 服务器：列表要标出每个出站被谁用（没人用就不承载流量），这些是出站的全部引用者。
 */
export function useOutbounds() {
  const outbounds = ref<api.Outbound[]>([])
  const rawCatalog = ref<api.OutboundCatalog>({ builtin: [], types: [] })
  // 字段定义里的文字由后端给出（中文），按当前语言换成译文；computed 让切换语言时表单跟着变。
  const catalog = computed(() => ({ ...rawCatalog.value, types: localizeTypes('outbound', rawCatalog.value.types) }))
  const rules = ref<RouteRule[]>([])
  const final = ref('direct')
  const dnsServers = ref<DnsServer[]>([])
  const loaded = ref(false)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      const [list, types, ruleList, settings, servers] = await Promise.all([
        api.listOutbounds(),
        api.getOutboundCatalog(),
        listRouteRules(),
        getRouteSettings(),
        listDnsServers(),
      ])
      outbounds.value = list
      rawCatalog.value = types
      rules.value = ruleList
      final.value = settings.final
      dnsServers.value = servers
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  const refs = computed<OutboundRefs>(() => ({ outbounds: outbounds.value, rules: rules.value, final: final.value, dnsServers: dnsServers.value }))

  // onionRule：同时建一条"域名后缀 onion → 这个出站"的规则（Tor 出站几乎只为访问 .onion）。
  // 两次请求不是原子的，但出站没人引用时不承载流量，所以规则失败只留下一个闲置出站：提示去路由页补，不让整个创建失败（重试会撞上标签重复）。
  async function create(input: api.OutboundInput, onionRule = false) {
    const created = await api.createOutbound(input)
    outbounds.value = [...outbounds.value, created]
    if (!onionRule) return
    try {
      const rule = await createRouteRule({ name: `.onion → ${created.tag}`, match: { domain_suffix: ['onion'] }, action: 'route', outbound: created.tag })
      rules.value = [...rules.value, rule]
    } catch (e) {
      toast.error(t('outbounds.onionRule.failed', { tag: created.tag, reason: errorText(e) }))
    }
  }

  async function registerWarp(tag: string, acceptTerms: boolean) {
    const created = await api.registerWarp(tag, acceptTerms)
    outbounds.value = [...outbounds.value, created]
  }

  async function update(id: number, input: api.OutboundInput) {
    const updated = await api.updateOutbound(id, input)
    outbounds.value = outbounds.value.map((o) => (o.id === id ? updated : o))
  }

  async function remove(id: number) {
    await api.deleteOutbound(id)
    outbounds.value = outbounds.value.filter((o) => o.id !== id)
  }

  return { outbounds, catalog, refs, loaded, loadError, load, create, registerWarp, update, remove }
}
