import { request } from './client'

/** 命中之后的去向：节点选择组、直连、拒绝。 */
export type RuleTarget = 'proxy' | 'direct' | 'reject'
/** RULE-SET 的 value 是 Loyalsoldier 规则集名；MATCH 是兜底（没有规则命中的流量），value 为空。 */
export type RuleType = 'RULE-SET' | 'DOMAIN' | 'GEOIP' | 'MATCH'

export interface SubscriptionRule {
  id: number
  type: RuleType
  value: string
  target: RuleTarget
  enabled: boolean
}

/** 可以添加的规则集；target 是添加时的默认去向。 */
export interface CatalogItem {
  name: string
  behavior: 'domain' | 'ipcidr' | 'classical'
  target: RuleTarget
}

export interface SubscriptionRules {
  rules: SubscriptionRule[]
  catalog: CatalogItem[]
}

export const listSubscriptionRules = () => request<SubscriptionRules>('GET', 'subscription-rules')
/** 追加在兜底之前；不在目录里或已在表里时 400。 */
export const addSubscriptionRule = (set: string) => request<SubscriptionRule>('POST', 'subscription-rules', { set })
/** 只改给出的字段；兜底不能停用（409）。 */
export const updateSubscriptionRule = (id: number, patch: { target?: RuleTarget; enabled?: boolean }) =>
  request<SubscriptionRule>('PUT', `subscription-rules/${id}`, patch)
/** 兜底不能删（409）。 */
export const deleteSubscriptionRule = (id: number) => request<void>('DELETE', `subscription-rules/${id}`)
/** ids 必须恰好是现有的全部行，否则 409（列表过时了）。 */
export const reorderSubscriptionRules = (ids: number[]) => request<SubscriptionRules>('PUT', 'subscription-rules/order', { ids })
/** 恢复内置的默认表，全部启用。 */
export const resetSubscriptionRules = () => request<SubscriptionRules>('POST', 'subscription-rules/reset', {})
