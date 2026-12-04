// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { DnsRule, DnsServer } from '../api/dns'
import type { Outbound } from '../api/outbounds'
import type { RouteRuleCatalog } from '../api/routeRules'
import { setLocale } from '../i18n'
import { dnsCandidates, dnsServerAddress, dnsServerRows, dnsServerUsedBy, dnsSettingsErrorText, settingsDirty, strategyLabel, summarizeDnsRule, toDnsRuleInput } from './dns'
import { draftFrom, emptyRuleDraft } from './routeRules'

const server = (id: number, tag: string, s: Partial<DnsServer> = {}): DnsServer => ({ id, tag, type: 'tls', options: { server: '1.1.1.1', port: 853 }, created_at: '', ...s })
const outbound = (tag: string, o: Partial<Outbound> = {}): Outbound => ({ id: 1, tag, type: 'socks', options: {}, created_at: '', ...o })
const rule = (r: Partial<DnsRule>): DnsRule => ({ id: 1, name: '', enabled: true, match: {}, action: 'route', server: 'cf', created_at: '', ...r })

// 与后端 route.DescribeDNSRules 同形的一小份定义。
const catalog: RouteRuleCatalog = {
  conditions: [
    { id: 'domain_suffix', label: '域名后缀', kind: 'values', group: 'destination', advanced: false },
    { id: 'geosite', label: 'geosite', kind: 'values', group: 'destination', advanced: false },
    { id: 'query_type', label: '查询类型', kind: 'options', group: 'query_type', advanced: true, options: ['A', 'AAAA'] },
  ],
  actions: ['route', 'reject'],
  builtin: ['local'],
}

describe('dnsCandidates', () => {
  const field = (kind: string) => ({ id: 'x', label: 'x', kind, required: false, advanced: true })
  it('offers outbounds except empty direct ones as detours', () => {
    const outs = [outbound('up'), outbound('plain', { type: 'direct' }), outbound('bound', { type: 'direct', options: { inet4_bind_address: '10.0.0.1' } })]
    expect(dnsCandidates(field('outbound'), [], outs, null)).toEqual(['up', 'bound'])
  })
  it('offers local and the other servers as resolvers', () => {
    expect(dnsCandidates(field('dns_server'), [server(1, 'cf'), server(2, 'g')], [], 1)).toEqual(['local', 'g'])
    expect(dnsCandidates(field('text'), [server(1, 'cf')], [], null)).toEqual([])
  })
})

describe('dnsServerUsedBy', () => {
  it('lists rules, resolvers and the final server', () => {
    const servers = [server(1, 'cf'), server(2, 'name', { options: { server: 'dns.a.com', domain_resolver: 'cf' } })]
    const rules = [rule({ action: 'reject', server: undefined }), rule({ server: 'cf' })]
    expect(dnsServerUsedBy('cf', servers, rules, { final: 'cf' })).toEqual(['第 2 条 DNS 规则', '服务器 name 的域名解析', '兜底服务器'])
    const named = [rule({ server: 'cf', name: 'nf', enabled: false })]
    expect(dnsServerUsedBy('cf', [], named, { final: 'local' })).toEqual(['第 1 条 DNS 规则「nf」（已停用）'])
    expect(dnsServerUsedBy('name', servers, rules, { final: 'local' })).toEqual([])
    setLocale('en')
    try {
      expect(dnsServerUsedBy('cf', servers, rules, { final: 'cf' })).toEqual(['DNS rule 2', 'domain resolver of server name', 'the final server'])
      expect(strategyLabel('')).toBe('Default (IPv4 and IPv6)')
      expect(strategyLabel('somehow')).toBe('somehow')
    } finally {
      setLocale('zh-CN')
    }
  })
})

describe('summaries', () => {
  it('describes rules with "or" inside a group and "and" across groups', () => {
    expect(summarizeDnsRule(rule({ match: { domain_suffix: ['netflix.com'], geosite: ['netflix'], query_type: ['A'] } }), catalog)).toBe('域名后缀 netflix.com 或 geosite netflix，且 查询类型 A → cf')
    expect(summarizeDnsRule(rule({ action: 'reject', match: { query_type: ['AAAA'] } }), catalog)).toBe('查询类型 AAAA 拒绝')
  })
})

describe('server rows', () => {
  const types = [
    { type: 'https', name: 'DoH（HTTPS）', fields: [] },
    { type: 'tls', name: 'DoT（TLS）', fields: [] },
  ]
  const cf = server(1, 'cf', { type: 'https', options: { server: '1.1.1.1', port: 443, path: '/dns-query' } })
  const dot = server(2, 'dot', { options: { server: 'dns.example', port: 853, server_name: 'dns.example', detour: 'up', domain_resolver: 'cf' } })
  const fakeip = { enabled: true, inet4_range: '198.18.0.0/15', inet6_range: 'fc00::/18' }

  it('describes the address: host, port and path, SNI, detour and resolver', () => {
    expect(dnsServerAddress(cf)).toBe('1.1.1.1:443/dns-query')
    expect(dnsServerAddress(server(3, 'v6', { options: { server: '2001:db8::1', port: 853 } }))).toBe('[2001:db8::1]:853')
    expect(dnsServerAddress(dot)).toBe('dns.example:853 · SNI dns.example · 经 up · 地址由 cf 解析')
  })

  it('built-in servers come first and are locked; fakeip only while it is on', () => {
    const usedBy = (tag: string) => (tag === 'cf' ? ['兜底服务器'] : [])
    const rows = dnsServerRows(['local'], [cf, dot], types, fakeip, usedBy)
    expect(rows.map((r) => r.key)).toEqual(['builtin-local', 'fakeip', '1', '2'])
    expect(rows[0]).toEqual({ key: 'builtin-local', tag: 'local', typeName: '内置', address: '系统解析器，不能修改或删除', usedBy: [] })
    expect(rows[1]).toEqual({ key: 'fakeip', tag: 'fakeip', typeName: '内置', address: 'FakeIP 198.18.0.0/15 / fc00::/18，在「DNS 设置」里开关', usedBy: [] })
    expect(rows[2]).toEqual({ key: '1', tag: 'cf', typeName: 'DoH（HTTPS）', address: '1.1.1.1:443/dns-query', usedBy: ['兜底服务器'], item: cf })
    expect(dnsServerRows(['local'], [cf], types, { ...fakeip, enabled: false }, usedBy).map((r) => r.tag)).toEqual(['local', 'cf'])
  })
})

describe('toDnsRuleInput', () => {
  it('round-trips a rule through the shared draft', () => {
    const r = rule({ name: 'nf', server: 'g', match: { domain_suffix: ['netflix.com', 'nflxvideo.net'], query_type: ['A'] } })
    expect(toDnsRuleInput(draftFrom(r, r.server, catalog), catalog)).toEqual({ name: 'nf', action: 'route', server: 'g', match: r.match })
  })
  it('starts at local, and reject carries no server', () => {
    const d = emptyRuleDraft(catalog)
    expect(d.target).toBe('local')
    d.action = 'reject'
    d.values.query_type = ['AAAA']
    expect(toDnsRuleInput(d, catalog)).toEqual({ name: '', action: 'reject', match: { query_type: ['AAAA'] } })
  })
})

describe('settings', () => {
  const base = { final: 'local', strategy: '', hijack_dns: false, fakeip: { enabled: false, inet4_range: '198.18.0.0/15', inet6_range: 'fc00::/18' } }
  it('ignores the read-only lists when comparing', () => {
    expect(settingsDirty(base, { ...base, fakeip: { ...base.fakeip } })).toBe(false)
    expect(settingsDirty({ ...base, servers: ['local'] } as typeof base, base)).toBe(false)
    expect(settingsDirty({ ...base, strategy: 'prefer_ipv4' }, base)).toBe(true)
    expect(settingsDirty({ ...base, fakeip: { ...base.fakeip, inet4_range: '100.64.0.0/10' } }, base)).toBe(true)
  })
  it('explains conflicts', () => {
    const conflict = new ApiError(409, 'conflict', 'FakeIP is used by DNS rule 1')
    expect(dnsSettingsErrorText(conflict)).toContain('fakeip')
  })
})
