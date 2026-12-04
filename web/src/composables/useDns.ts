import { computed, ref } from 'vue'
import * as api from '../api/dns'
import { errorText } from '../api/errors'
import { listOutbounds, type Outbound } from '../api/outbounds'
import type { RouteRuleCatalog } from '../api/routeRules'
import { localizeFields, localizeTypes } from '../utils/backendText'
import { moveOrdered } from './useRouteRules'

/**
 * DNS 页的数据：服务器与其字段定义、规则与条件定义、全局设置，以及出站（detour 从中选）。没有后台状态，不轮询；
 * 改动以服务端返回的为准（它做了规范化）。服务器的增删改会改变设置里可选的服务器，所以之后重读设置。
 */
export function useDns() {
  const servers = ref<api.DnsServer[]>([])
  const rawCatalog = ref<api.DnsCatalog>({ builtin: [], types: [] })
  const rules = ref<api.DnsRule[]>([])
  const rawRuleCatalog = ref<RouteRuleCatalog>({ conditions: [], actions: [], builtin: [] })
  // 字段与条件的文字由后端给出（中文），按当前语言换成译文，见 useOutbounds。
  const catalog = computed(() => ({ ...rawCatalog.value, types: localizeTypes('dns', rawCatalog.value.types) }))
  const ruleCatalog = computed(() => ({ ...rawRuleCatalog.value, conditions: localizeFields('condition', rawRuleCatalog.value.conditions) }))
  const settings = ref<api.DnsSettingsView>({ final: 'local', strategy: '', hijack_dns: false, fakeip: { enabled: false, inet4_range: '', inet6_range: '' }, servers: [], strategies: [] })
  const outbounds = ref<Outbound[]>([])
  const loaded = ref(false)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      ;[servers.value, rawCatalog.value, rules.value, rawRuleCatalog.value, settings.value, outbounds.value] = await Promise.all([
        api.listDnsServers(),
        api.getDnsCatalog(),
        api.listDnsRules(),
        api.getDnsRuleCatalog(),
        api.getDnsSettings(),
        listOutbounds(),
      ])
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  const reloadSettings = async () => (settings.value = await api.getDnsSettings())

  async function createServer(input: api.DnsServerInput) {
    servers.value = [...servers.value, await api.createDnsServer(input)]
    await reloadSettings()
  }

  async function updateServer(id: number, input: api.DnsServerInput) {
    const updated = await api.updateDnsServer(id, input)
    servers.value = servers.value.map((s) => (s.id === id ? updated : s))
    await reloadSettings()
  }

  async function removeServer(id: number) {
    await api.deleteDnsServer(id)
    servers.value = servers.value.filter((s) => s.id !== id)
    await reloadSettings()
  }

  const replaceRule = (updated: api.DnsRule) => (rules.value = rules.value.map((r) => (r.id === updated.id ? updated : r)))

  async function createRule(input: api.DnsRuleInput) {
    rules.value = [...rules.value, await api.createDnsRule(input)]
  }

  async function updateRule(id: number, input: api.DnsRuleInput) {
    replaceRule(await api.updateDnsRule(id, input))
  }

  async function setRuleEnabled(id: number, enabled: boolean) {
    replaceRule(await api.setDnsRuleEnabled(id, enabled))
  }

  async function removeRule(id: number) {
    await api.deleteDnsRule(id)
    rules.value = rules.value.filter((r) => r.id !== id)
  }

  const moveRule = (from: number, to: number) => moveOrdered(rules, from, to, api.reorderDnsRules, load)

  async function saveSettings(v: api.DnsSettings) {
    settings.value = await api.updateDnsSettings(v)
  }

  /** 推荐默认值替换了全部服务器、规则与设置：整页重读。 */
  async function applyPreset() {
    await api.applyDnsPreset()
    await load()
  }

  return {
    servers, catalog, rules, ruleCatalog, settings, outbounds, loaded, loadError, load,
    createServer, updateServer, removeServer, createRule, updateRule, setRuleEnabled, removeRule, moveRule, saveSettings, applyPreset,
  }
}
