import { ApiError } from '../api/client'
import type { DnsRule, DnsRuleInput, DnsServer, DnsSettings } from '../api/dns'
import { errorText } from '../api/errors'
import type { Outbound } from '../api/outbounds'
import type { RouteRuleCatalog } from '../api/routeRules'
import { t, tOr } from '../i18n'
import { ruleRef, type FormField, type FormType } from './outbounds'
import { conditionsText, matchOf, type RuleDraft } from './routeRules'
import type { TagRow } from './routing'

/** 后端 route.Strategies 加上空串（缺省）；认不出的原样显示。 */
export const strategyLabel = (s: string) => tOr(`dns.strategies.${s || 'default'}`, s)

/** 没有任何选项的直连出站：sing-box 拒绝把它作 detour（"detour to an empty direct outbound makes no sense"），不列出来。 */
const emptyDirect = (o: Outbound) => o.type === 'direct' && !o.options.bind_interface && !o.options.inet4_bind_address && !o.options.inet6_bind_address

/**
 * DNS 服务器表单里引用类字段可以选的值：detour 是用户的出站（不含内置的 direct：留空就是直连），
 * domain_resolver 是内置的 local 与其他服务器（不含正在编辑的这个：解析自己的地址就成环）。环与不存在以服务端为准。
 */
export function dnsCandidates(field: FormField, servers: DnsServer[], outbounds: Outbound[], editingId: number | null): string[] {
  if (field.kind === 'outbound') return outbounds.filter((o) => !emptyDirect(o)).map((o) => o.tag)
  if (field.kind === 'dns_server') return ['local', ...servers.filter((s) => s.id !== editingId).map((s) => s.tag)]
  return []
}

/** 引用 tag 的地方（规则、其他服务器的 domain_resolver、兜底）。只用于提前提示，以服务端的 409 为准。 */
export function dnsServerUsedBy(tag: string, servers: DnsServer[], rules: DnsRule[], settings: Pick<DnsSettings, 'final'>): string[] {
  const out: string[] = []
  rules.forEach((r, i) => {
    if (r.action === 'route' && r.server === tag) out.push(ruleRef(t('dns.refs.rule', { n: i + 1 }), r))
  })
  for (const s of servers) if (s.options.domain_resolver === tag) out.push(t('dns.refs.resolver', { tag: s.tag }))
  if (settings.final === tag) out.push(t('dns.refs.final'))
  return out
}

const hostPort = (host: string, port?: number) => (host.includes(':') ? `[${host}]` : host) + (port ? `:${port}` : '')

const typeNameOf = (s: DnsServer, types: FormType[]) => types.find((i) => i.type === s.type)?.name ?? s.type

/** 列表的"地址"一栏："1.1.1.1:443/dns-query · 经 up"。 */
export function dnsServerAddress(s: DnsServer): string {
  const o = s.options
  const parts: string[] = []
  if (o.server) parts.push(hostPort(o.server, o.port) + (s.type === 'https' ? (o.path ?? '') : ''))
  if (o.server_name) parts.push(`SNI ${o.server_name}`)
  if (o.detour) parts.push(t('dns.summary.via', { tag: o.detour }))
  if (o.domain_resolver) parts.push(t('dns.summary.resolvedBy', { tag: o.domain_resolver }))
  return parts.join(' · ')
}

/**
 * DNS 服务器列表的行：内置的 local、FakeIP 开着时的 fakeip（都锁住，没有 item）在前，自建的随后。
 * usedBy 由调用方给（引用者要看规则、其他服务器与兜底）。
 */
export function dnsServerRows(
  builtin: string[],
  servers: DnsServer[],
  types: FormType[],
  fakeip: Pick<DnsSettings['fakeip'], 'enabled' | 'inet4_range' | 'inet6_range'>,
  usedBy: (tag: string) => string[],
): TagRow<DnsServer>[] {
  const locked = (key: string, tag: string, address: string): TagRow<DnsServer> => ({ key, tag, typeName: t('routing.builtin'), address, usedBy: usedBy(tag) })
  return [
    ...builtin.map((tag) => locked(`builtin-${tag}`, tag, t('dns.builtinLocal'))),
    ...(fakeip.enabled ? [locked('fakeip', 'fakeip', t('dns.builtinFakeip', { v4: fakeip.inet4_range, v6: fakeip.inet6_range }))] : []),
    ...servers.map((s) => ({ key: String(s.id), tag: s.tag, typeName: typeNameOf(s, types), address: dnsServerAddress(s), usedBy: usedBy(s.tag), item: s })),
  ]
}

export function summarizeDnsRule(r: DnsRule, catalog: RouteRuleCatalog): string {
  return `${conditionsText(r.match, catalog)} ${r.action === 'reject' ? t('routing.reject') : `→ ${r.server}`}`
}

export function toDnsRuleInput(d: RuleDraft, catalog: RouteRuleCatalog): DnsRuleInput {
  const input: DnsRuleInput = { name: d.name.trim(), action: d.action, match: matchOf(d, catalog) }
  if (d.action === 'route') input.server = d.target
  return input
}

/** 保存设置失败的说明：409 是还有规则交给 fakeip 却要关掉 FakeIP。 */
export function dnsSettingsErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('dns.fakeipInUse', { message: err.message })
  return errorText(err)
}

/** 表单是否改过：只比可以改的四项，只读的 servers、strategies 不算。 */
export function settingsDirty(a: DnsSettings, b: DnsSettings): boolean {
  const pick = (v: DnsSettings) => JSON.stringify([v.final, v.strategy, v.hijack_dns, v.fakeip.enabled, v.fakeip.inet4_range, v.fakeip.inet6_range])
  return pick(a) !== pick(b)
}
