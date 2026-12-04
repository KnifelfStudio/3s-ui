import { request } from './client'
import type { RouteAction, RouteMatch, RouteRuleCatalog } from './routeRules'
import type { FormType } from '../utils/outbounds'

export type DnsType = 'https' | 'tls' | 'udp' | 'tcp'

/** 各类型的参数；哪种类型有哪些字段由 DnsCatalog.types[].fields 决定，表单按它渲染。 */
export interface DnsOptions {
  server?: string
  port?: number
  path?: string
  server_name?: string
  /** 经由的出站 tag，空即直连。 */
  detour?: string
  /** 服务器写成域名时，解析它的 DNS 服务器。 */
  domain_resolver?: string
}

export interface DnsServer {
  id: number
  /** 也是 sing-box 里的标签，规则、兜底与 domain_resolver 按它引用。 */
  tag: string
  type: DnsType
  options: DnsOptions
  created_at: string
}

export type DnsServerInput = Pick<DnsServer, 'tag' | 'type' | 'options'>

/** 后端的字段定义。builtin 是可以被引用、但不在列表里的内置服务器（local：系统解析器）。 */
export interface DnsCatalog {
  builtin: string[]
  types: FormType<DnsType>[]
}

/** DNS 规则与路由规则同形，只是交给的是 DNS 服务器（server），条件里多了查询类型、没有 IP 段与端口。 */
export interface DnsRule {
  id: number
  name: string
  enabled: boolean
  match: RouteMatch
  action: RouteAction
  server?: string
  created_at: string
}

export type DnsRuleInput = Pick<DnsRule, 'name' | 'match' | 'action' | 'server'>

export interface FakeIp {
  enabled: boolean
  inet4_range: string
  inet6_range: string
}

export interface DnsSettings {
  final: string
  /** 空即 sing-box 的缺省（同时查 IPv4 与 IPv6）。 */
  strategy: string
  hijack_dns: boolean
  fakeip: FakeIp
}

/** GET 的内容：设置，加上可以选的服务器（local、用户的，FakeIP 开着时还有 fakeip）与策略（只读）。 */
export interface DnsSettingsView extends DnsSettings {
  servers: string[]
  strategies: string[]
}

export const getDnsCatalog = () => request<DnsCatalog>('GET', 'dns/servers/types')
export const listDnsServers = () => request<DnsServer[]>('GET', 'dns/servers')
export const createDnsServer = (input: DnsServerInput) => request<DnsServer>('POST', 'dns/servers', input)
export const updateDnsServer = (id: number, input: DnsServerInput) => request<DnsServer>('PUT', `dns/servers/${id}`, input)
export const deleteDnsServer = (id: number) => request<void>('DELETE', `dns/servers/${id}`)
export const getDnsRuleCatalog = () => request<RouteRuleCatalog>('GET', 'dns/rules/conditions')
export const listDnsRules = () => request<DnsRule[]>('GET', 'dns/rules')
export const createDnsRule = (input: DnsRuleInput) => request<DnsRule>('POST', 'dns/rules', input)
export const updateDnsRule = (id: number, input: DnsRuleInput) => request<DnsRule>('PUT', `dns/rules/${id}`, input)
export const setDnsRuleEnabled = (id: number, enabled: boolean) => request<DnsRule>('PATCH', `dns/rules/${id}`, { enabled })
export const deleteDnsRule = (id: number) => request<void>('DELETE', `dns/rules/${id}`)
export const reorderDnsRules = (ids: number[]) => request<DnsRule[]>('PUT', 'dns/rules/order', { ids })
export const getDnsSettings = () => request<DnsSettingsView>('GET', 'dns/settings')
export const updateDnsSettings = (v: DnsSettings) => request<DnsSettingsView>('PUT', 'dns/settings', v)
export const applyDnsPreset = () => request<void>('POST', 'dns/preset', {})
