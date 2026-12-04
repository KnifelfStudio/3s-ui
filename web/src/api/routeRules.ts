import { request } from './client'

/** 匹配条件。键与后端 route.Match 的 json 键一致；哪些条件存在、长什么样由 RouteRuleCatalog.conditions 决定（路由规则与 DNS 规则共用）。 */
export interface RouteMatch {
  domain?: string[]
  domain_suffix?: string[]
  domain_keyword?: string[]
  geosite?: string[]
  ip_cidr?: string[]
  geoip?: string[]
  /** "443" 或 "1000-2000"。 */
  port?: string[]
  source_ip_cidr?: string[]
  /** 入站 id。 */
  inbound?: number[]
  protocol?: string[]
  /** 用户 id（5.5）；服务端配置里是 auth_user。 */
  users?: number[]
  /** 查询类型（A、AAAA……），只有 DNS 规则有（5.3）。 */
  query_type?: string[]
}

export type ConditionId = keyof RouteMatch

export type RouteAction = 'route' | 'reject'

export interface RouteRule {
  id: number
  /** 备注，可空。 */
  name: string
  enabled: boolean
  match: RouteMatch
  action: RouteAction
  /** action 为 route 时的出站 tag。 */
  outbound?: string
  created_at: string
}

export type RouteRuleInput = Pick<RouteRule, 'name' | 'match' | 'action' | 'outbound'>

/** values 是一组文字值，options 从 options 里多选，inbounds 是若干个入站，users 是若干个用户。 */
export type ConditionKind = 'values' | 'options' | 'inbounds' | 'users'

/** sing-box 默认规则里的条件分组：组内是"或"，组间是"且"。 */
export type ConditionGroup = 'destination' | 'port' | 'user' | 'source' | 'inbound' | 'protocol' | 'query_type'

export interface Condition {
  id: ConditionId
  label: string
  kind: ConditionKind
  group: ConditionGroup
  /** 收进「高级」。 */
  advanced: boolean
  hint?: string
  options?: string[]
}

/** 后端的字段定义：规则只写在后端一处。builtin 是可以被引用、但不在出站列表里的内置出站（direct）。 */
export interface RouteRuleCatalog {
  conditions: Condition[]
  actions: RouteAction[]
  builtin: string[]
}

/** 兜底出站，以及可以选作兜底的出站（只读，内置的在前）。 */
export interface RouteSettings {
  final: string
  outbounds: string[]
}

export const getRouteRuleCatalog = () => request<RouteRuleCatalog>('GET', 'route-rules/conditions')
export const listRouteRules = () => request<RouteRule[]>('GET', 'route-rules')
export const createRouteRule = (input: RouteRuleInput) => request<RouteRule>('POST', 'route-rules', input)
export const updateRouteRule = (id: number, input: RouteRuleInput) => request<RouteRule>('PUT', `route-rules/${id}`, input)
export const setRouteRuleEnabled = (id: number, enabled: boolean) => request<RouteRule>('PATCH', `route-rules/${id}`, { enabled })
export const deleteRouteRule = (id: number) => request<void>('DELETE', `route-rules/${id}`)
export const reorderRouteRules = (ids: number[]) => request<RouteRule[]>('PUT', 'route-rules/order', { ids })
export const getRouteSettings = () => request<RouteSettings>('GET', 'route/settings')
export const updateRouteSettings = (final: string) => request<RouteSettings>('PUT', 'route/settings', { final })

/** 自定义规则：Clash 语法的文本，一行一条，排在路由规则之前；空串表示没有。 */
export interface CustomRules {
  rules: string
}

export const getCustomRules = () => request<CustomRules>('GET', 'route/custom-rules')
/** 整体替换。内容变了会重启核心；失败时整体回滚，错误里有出错的行号。 */
export const setCustomRules = (rules: string) => request<CustomRules>('PUT', 'route/custom-rules', { rules })
