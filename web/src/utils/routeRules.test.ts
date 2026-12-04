// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { RouteRule, RouteRuleCatalog } from '../api/routeRules'
import { setLocale } from '../i18n'
import {
  conditionsText,
  emptyRuleDraft,
  fromRule,
  hasCondition,
  splitValues,
  moveItem,
  reorderErrorText,
  summarizeRule,
  targetMissing,
  toRuleInput,
  userItem,
  userRoutingGaps,
  usesAdvanced,
  usesRuleSets,
} from './routeRules'

// 与后端 route.DescribeRules 同形的一小份定义。
const catalog: RouteRuleCatalog = {
  conditions: [
    { id: 'domain_suffix', label: '域名后缀', kind: 'values', group: 'destination', advanced: false },
    { id: 'geosite', label: 'geosite', kind: 'values', group: 'destination', advanced: false },
    { id: 'ip_cidr', label: '目标 IP 段', kind: 'values', group: 'destination', advanced: false },
    { id: 'port', label: '目标端口', kind: 'values', group: 'port', advanced: false },
    { id: 'users', label: '用户', kind: 'users', group: 'user', advanced: false },
    { id: 'source_ip_cidr', label: '来源 IP 段', kind: 'values', group: 'source', advanced: true },
    { id: 'inbound', label: '入站', kind: 'inbounds', group: 'inbound', advanced: true },
    { id: 'protocol', label: '协议', kind: 'options', group: 'protocol', advanced: true, options: ['http', 'tls', 'quic'] },
  ],
  actions: ['route', 'reject'],
  builtin: ['direct'],
}

const rule = (r: Partial<RouteRule>): RouteRule => ({ id: 1, name: '', enabled: true, match: {}, action: 'route', outbound: 'direct', created_at: '', ...r })

describe('moveItem', () => {
  it.each([
    { from: 0, to: 2, want: ['b', 'c', 'a'] },
    { from: 2, to: 0, want: ['c', 'a', 'b'] },
    { from: 1, to: 1, want: ['a', 'b', 'c'] },
    { from: -1, to: 0, want: ['a', 'b', 'c'] },
    { from: 0, to: 3, want: ['a', 'b', 'c'] },
  ])('$from → $to', ({ from, to, want }) => {
    const list = ['a', 'b', 'c']
    expect(moveItem(list, from, to)).toEqual(want)
    expect(list).toEqual(['a', 'b', 'c']) // 不改原数组
  })
})

describe('draft', () => {
  it('starts empty and routes to the built-in outbound', () => {
    const d = emptyRuleDraft(catalog)
    expect(d).toMatchObject({ name: '', action: 'route', target: 'direct' })
    expect(d.values.domain_suffix).toBe('')
    expect(d.values.inbound).toEqual([])
    expect(d.values.users).toEqual([])
    expect(hasCondition(d, catalog)).toBe(false)
    expect(toRuleInput(d, catalog)).toEqual({ name: '', action: 'route', outbound: 'direct', match: {} })
  })

  it('round-trips a rule and drops empty conditions', () => {
    const r = rule({ name: 'ai', outbound: 'up', match: { domain_suffix: ['openai.com', 'chatgpt.com'], inbound: [3], protocol: ['tls'], users: [2, 1] } })
    const d = fromRule(r, catalog)
    expect(d.values.domain_suffix).toBe('openai.com\nchatgpt.com')
    expect(d.values.port).toBe('')
    expect(toRuleInput(d, catalog)).toEqual({ name: 'ai', action: 'route', outbound: 'up', match: r.match })
  })

  it('splits text on lines, commas and spaces; reject has no outbound', () => {
    const d = emptyRuleDraft(catalog)
    d.name = '  block  '
    d.action = 'reject'
    d.values.port = '25, 465\n1000-2000 '
    expect(toRuleInput(d, catalog)).toEqual({ name: 'block', action: 'reject', match: { port: ['25', '465', '1000-2000'] } })
  })

  it.each([
    { name: 'blank text', values: { domain_suffix: ' \n, ' }, has: false, advanced: false },
    { name: 'basic text', values: { geosite: 'openai' }, has: true, advanced: false },
    { name: 'advanced text', values: { source_ip_cidr: '10.0.0.0/8' }, has: true, advanced: true },
    { name: 'advanced pick', values: { inbound: [1] }, has: true, advanced: true },
    { name: 'empty pick', values: { protocol: [] }, has: false, advanced: false },
    { name: 'users are basic', values: { users: [1] }, has: true, advanced: false },
  ])('hasCondition / usesAdvanced: $name', ({ values, has, advanced }) => {
    const d = { ...emptyRuleDraft(catalog), values: { ...emptyRuleDraft(catalog).values, ...values } }
    expect(hasCondition(d, catalog)).toBe(has)
    expect(usesAdvanced(d, catalog)).toBe(advanced)
  })
})

describe('conditionsText', () => {
  const inbounds = [{ id: 3, name: 'vless-main' }]
  it.each([
    { name: 'or within the destination group', match: { domain_suffix: ['a.com'], geosite: ['openai'] }, want: '域名后缀 a.com 或 geosite openai' },
    { name: 'and across groups', match: { ip_cidr: ['10.0.0.0/8'], port: ['443'], protocol: ['tls'] }, want: '目标 IP 段 10.0.0.0/8，且 目标端口 443，且 协议 tls' },
    { name: 'inbound names, unknown ids', match: { inbound: [3, 9] }, want: '入站 vless-main、#9' },
    { name: 'user names, unknown ids', match: { users: [1, 8] }, want: '用户 alice、#8' },
    { name: 'users and the rest', match: { domain_suffix: ['a.com'], users: [1], inbound: [3] }, want: '域名后缀 a.com，且 用户 alice，且 入站 vless-main' },
    { name: 'long lists are cut short', match: { port: ['1', '2', '3', '4'] }, want: '目标端口 1、2、3 等 4 个' },
  ])('$name', ({ match, want }) => {
    expect(conditionsText(match, catalog, inbounds, [{ id: 1, name: 'alice' }])).toBe(want)
  })

  it('summarizes the action', () => {
    expect(summarizeRule(rule({ outbound: 'up', match: { port: ['443'] } }), catalog)).toBe('目标端口 443 → up')
    expect(summarizeRule(rule({ action: 'reject', outbound: undefined, match: { port: ['25'] } }), catalog)).toBe('目标端口 25 拒绝')
  })

  it('in English (labels come from the catalog)', () => {
    setLocale('en')
    try {
      const en = { ...catalog, conditions: catalog.conditions.map((c) => ({ ...c, label: c.id })) }
      expect(conditionsText({ domain_suffix: ['a.com'], geosite: ['openai'], port: ['1', '2', '3', '4'] }, en)).toBe('domain_suffix a.com or geosite openai, and port 1, 2, 3, … (4 in total)')
      expect(summarizeRule(rule({ action: 'reject', outbound: undefined, match: { port: ['25'] } }), en)).toBe('port 25 → reject')
      expect(userItem({ id: 3, name: 'c', state: 'expired' }).title).toBe('c (suspended)')
    } finally {
      setLocale('zh-CN')
    }
  })
})

describe('users condition', () => {
  it('marks users that are not in the server config', () => {
    expect(userItem({ id: 1, name: 'a', state: 'active' })).toEqual({ title: 'a', value: 1 })
    expect(userItem({ id: 1, name: 'a', state: 'expiring' }).title).toBe('a')
    expect(userItem({ id: 2, name: 'b', state: 'disabled' }).title).toBe('b（已停用）')
    expect(userItem({ id: 3, name: 'c', state: 'exhausted' }).title).toBe('c（已暂停）')
    expect(userItem({ id: 4, name: 'd', state: 'expired' }).title).toBe('d（已暂停）')
  })

  const users = [
    { id: 1, name: 'alice', inbound_ids: [10, 11] },
    { id: 2, name: 'bob', inbound_ids: [10] },
  ]
  const inbounds = [
    { id: 10, name: 'v', protocol: 'vless' as const },
    { id: 11, name: 'n', protocol: 'naive' as const },
  ]
  it.each([
    { name: 'every protocol supports it', protocols: [{ protocol: 'vless' as const, user_routing: true }, { protocol: 'naive' as const, user_routing: true }], ids: [1, 2], want: [] },
    { name: 'an unsupported protocol', protocols: [{ protocol: 'vless' as const, user_routing: true }, { protocol: 'naive' as const, user_routing: false }], ids: [1, 2], want: ['alice 的入站 n（Naive）'] },
    { name: 'only picked users count', protocols: [{ protocol: 'naive' as const, user_routing: false }], ids: [2], want: [] },
    { name: 'unknown user', protocols: [{ protocol: 'naive' as const, user_routing: false }], ids: [9], want: [] },
  ])('userRoutingGaps: $name', ({ protocols, ids, want }) => {
    expect(userRoutingGaps(ids, users, inbounds, protocols)).toEqual(want)
  })
})

describe('规则集与去向', () => {
  it.each([
    [{ geosite: 'openai' }, true],
    [{ geosite: ' \n ', domain_suffix: 'a.com' }, false],
    [{ ip_cidr: '10.0.0.0/8' }, false],
  ])('usesRuleSets %#', (values, want) => {
    const d = emptyRuleDraft(catalog)
    Object.assign(d.values, values)
    expect(usesRuleSets(d)).toBe(want)
  })

  it.each([
    [rule({ outbound: 'up' }), ['direct', 'up'], false],
    [rule({ outbound: 'gone' }), ['direct', 'up'], true],
    [rule({ action: 'reject', outbound: undefined }), ['direct'], false],
  ])('targetMissing %#', (r, available, want) => {
    expect(targetMissing(r, r.outbound, available)).toBe(want)
  })
})

describe('reorderErrorText', () => {
  it('explains a stale list and passes other errors through', () => {
    expect(reorderErrorText(new ApiError(409, 'conflict', 'stale'))).toContain('已重新加载')
    expect(reorderErrorText(new ApiError(404, 'route_rule_not_found', ''))).toBe('这条路由规则不存在或已被删除')
  })
})

describe('splitValues', () => {
  it.each([
    ['', []],
    ['  \n ', []],
    ['google.com', ['google.com']],
    ['a.com\nb.com', ['a.com', 'b.com']],
    ['a.com, b.com,c.com', ['a.com', 'b.com', 'c.com']],
    ['a.com，b.com', ['a.com', 'b.com']], // 中文输入法打出的逗号
    ['\ta.com  \r\n\r\nb.com\n', ['a.com', 'b.com']],
  ])('%j', (text, want) => {
    expect(splitValues(text)).toEqual(want)
  })
})
