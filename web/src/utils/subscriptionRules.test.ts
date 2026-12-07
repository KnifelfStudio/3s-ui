import { describe, expect, it } from 'vitest'
import type { CatalogItem, SubscriptionRule } from '../api/subscriptionRules'
import { addableSets, movableRules, reorderedIds, ruleLabelKey } from './subscriptionRules'

const rule = (id: number, type: SubscriptionRule['type'], value = ''): SubscriptionRule => ({ id, type, value, target: 'direct', enabled: true })
const rules = [rule(1, 'RULE-SET', 'private'), rule(2, 'RULE-SET', 'reject'), rule(3, 'DOMAIN', 'a.example'), rule(4, 'GEOIP', 'CN'), rule(5, 'MATCH')]

describe('movableRules', () => {
  it('leaves the fallback out', () => {
    expect(movableRules(rules).map((r) => r.id)).toEqual([1, 2, 3, 4])
  })
})

describe('reorderedIds', () => {
  it.each([
    ['third to first', 2, 0, [3, 1, 2, 4, 5]],
    ['first to last movable: the fallback stays last', 0, 3, [2, 3, 4, 1, 5]],
    ['same place', 1, 1, [1, 2, 3, 4, 5]],
    ['from out of range', 9, 0, [1, 2, 3, 4, 5]],
    ['to out of range (onto the fallback)', 0, 4, [1, 2, 3, 4, 5]],
    ['negative', -1, 0, [1, 2, 3, 4, 5]],
  ])('%s', (_name, from, to, want) => {
    expect(reorderedIds(rules, from, to)).toEqual(want)
  })

  it('puts a fallback that is not last back last', () => {
    const odd = [rule(5, 'MATCH'), ...rules.slice(0, 4)]
    expect(reorderedIds(odd, 0, 1)).toEqual([2, 1, 3, 4, 5])
  })
})

describe('addableSets', () => {
  const catalog: CatalogItem[] = ['private', 'reject', 'gfw', 'tld-not-cn'].map((name) => ({ name, behavior: 'domain', target: 'proxy' }))
  it('lists catalog sets that are not in the table yet, in catalog order', () => {
    expect(addableSets(catalog, rules).map((c) => c.name)).toEqual(['gfw', 'tld-not-cn'])
  })
  it('is empty when everything is in the table', () => {
    expect(addableSets(catalog.slice(0, 2), rules)).toEqual([])
  })
  it('does not mistake a DOMAIN row for a rule set of the same name', () => {
    expect(addableSets(catalog, [rule(1, 'DOMAIN', 'gfw')]).map((c) => c.name)).toContain('gfw')
  })
})

describe('ruleLabelKey', () => {
  it.each([
    ['rule set', rule(1, 'RULE-SET', 'gfw'), 'subscriptionRules.row.ruleSet', { name: 'gfw' }],
    ['domain', rule(2, 'DOMAIN', 'a.example'), 'subscriptionRules.row.domain', { value: 'a.example' }],
    ['region', rule(3, 'GEOIP', 'CN'), 'subscriptionRules.row.geoip', { value: 'CN' }],
    ['fallback', rule(4, 'MATCH'), 'subscriptionRules.row.match', {}],
  ])('%s', (_name, r, key, params) => {
    expect(ruleLabelKey(r)).toEqual({ key, params })
  })
})
