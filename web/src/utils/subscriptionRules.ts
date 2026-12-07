import type { CatalogItem, SubscriptionRule } from '../api/subscriptionRules'

const isFallback = (r: SubscriptionRule) => r.type === 'MATCH'

/** 能拖动、能删除的行：除兜底之外的全部（兜底永远在最后）。 */
export const movableRules = (rules: readonly SubscriptionRule[]): SubscriptionRule[] => rules.filter((r) => !isFallback(r))

/**
 * 把 movableRules 里的第 from 行挪到第 to 行后整张表的 id 顺序，兜底在最后。
 * from、to 越界（含挪到兜底上）时是原顺序：兜底不可挪动，也不能让别的行排到它后面。
 */
export function reorderedIds(rules: readonly SubscriptionRule[], from: number, to: number): number[] {
  const moving = movableRules(rules).map((r) => r.id)
  if (from !== to && from >= 0 && to >= 0 && from < moving.length && to < moving.length) {
    const [id] = moving.splice(from, 1)
    moving.splice(to, 0, id as number)
  }
  return [...moving, ...rules.filter(isFallback).map((r) => r.id)]
}

/** 目录里还不在表里的规则集，保持目录的顺序。 */
export function addableSets(catalog: readonly CatalogItem[], rules: readonly SubscriptionRule[]): CatalogItem[] {
  const have = new Set(rules.filter((r) => r.type === 'RULE-SET').map((r) => r.value))
  return catalog.filter((c) => !have.has(c.name))
}

/** 一行的展示名：i18n 键与参数（键在 locales 的 subscriptionRules.row 下）。 */
export function ruleLabelKey(r: SubscriptionRule): { key: string; params: Record<string, string> } {
  switch (r.type) {
    case 'RULE-SET':
      return { key: 'subscriptionRules.row.ruleSet', params: { name: r.value } }
    case 'DOMAIN':
      return { key: 'subscriptionRules.row.domain', params: { value: r.value } }
    case 'GEOIP':
      return { key: 'subscriptionRules.row.geoip', params: { value: r.value } }
    default:
      return { key: 'subscriptionRules.row.match', params: {} }
  }
}
