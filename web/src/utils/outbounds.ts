import type { DnsServer } from '../api/dns'
import type { Outbound, OutboundType, OutboundTypeInfo } from '../api/outbounds'
import type { RouteRule } from '../api/routeRules'
import { t } from '../i18n'
import type { TagRow } from './routing'

/** 表单里一个字段的值：数字框里是字符串（可能还没填完），提交时再转。 */
export type DraftValue = string | boolean | string[]

/**
 * 后端字段定义的公共形状（route.Field）：出站与 DNS 服务器（5.3）都是"tag + 类型 + 按类型的参数"，
 * 表单（TypedFormDialog）与下面的草稿函数按它工作，两边共用。
 */
export interface FormField {
  id: string
  label: string
  kind: string
  required: boolean
  advanced: boolean
  hint?: string
  options?: string[]
}

export interface FormType<T extends string = string> {
  type: T
  name: string
  fields: FormField[]
}

/** 有 tag、类型与参数的对象（出站、DNS 服务器）。 */
export interface TypedItem<T extends string = string> {
  id: number
  tag: string
  type: T
  options: object
}

export interface TypedInput<T extends string = string> {
  tag: string
  type: T
  options: Record<string, unknown>
}

export interface Draft<T extends string = OutboundType> {
  tag: string
  type: T
  values: Partial<Record<string, DraftValue>>
}

function emptyValue(f: FormField): DraftValue {
  switch (f.kind) {
    case 'bool':
      return false
    case 'outbounds':
      return []
    case 'select':
      return f.options?.[0] ?? '' // 与服务端一致：留空取第一个
    default:
      return ''
  }
}

function toValue(f: FormField, v: unknown): DraftValue {
  if (v === undefined || v === null || f.kind === 'secret') return emptyValue(f) // 只写的值读不到，编辑时总是空的
  if (f.kind === 'outbounds') return Array.isArray(v) ? [...v] : []
  if (f.kind === 'list') return Array.isArray(v) ? v.join(', ') : String(v)
  if (f.kind === 'bool') return v === true
  return String(v)
}

export function emptyDraft<T extends string>(info: FormType<T>): Draft<T> {
  return { tag: '', type: info.type, values: Object.fromEntries(info.fields.map((f) => [f.id, emptyValue(f)])) }
}

export function fromOutbound<T extends string>(o: Omit<TypedItem<T>, 'id'>, info: FormType<T>): Draft<T> {
  const options = o.options as Record<string, unknown>
  return { tag: o.tag, type: o.type, values: Object.fromEntries(info.fields.map((f) => [f.id, toValue(f, options[f.id])])) }
}

/** 值能不能原样用在字段 f 上；下拉换了类型后旧值未必在新选项里。 */
function fits(f: FormField, v: DraftValue | undefined): boolean {
  if (f.kind === 'outbounds') return Array.isArray(v)
  if (f.kind === 'bool') return typeof v === 'boolean'
  if (f.kind === 'select') return typeof v === 'string' && (f.options ?? []).includes(v)
  return typeof v === 'string'
}

/** 换类型：同名的字段（服务器、端口、密码、成员这些在几种类型之间通用）保留已填的值，其余取新类型的空值。 */
export function switchType<T extends string>(d: Draft<T>, info: FormType<T>): Draft<T> {
  const values = Object.fromEntries(info.fields.map((f) => [f.id, fits(f, d.values[f.id]) ? d.values[f.id] : emptyValue(f)]))
  return { tag: d.tag, type: info.type, values }
}

/** 提交的内容：只带这种类型的字段，空值不带（服务端补默认值）。数字框里不是数字的原样交给服务端拒绝，不在这里猜。 */
export function toInput<T extends string>(d: Draft<T>, info: FormType<T>): TypedInput<T> {
  const options: Record<string, unknown> = {}
  for (const f of info.fields) {
    const v = d.values[f.id]
    if (v === undefined || v === false || (Array.isArray(v) && !v.length)) continue
    if (typeof v === 'string') {
      const s = f.kind === 'password' ? v : v.trim() // 密码原样：空格也可能是密码的一部分
      if (s === '') continue
      options[f.id] = f.kind === 'number' ? Number(s) : f.kind === 'list' ? splitList(s) : s
    } else {
      options[f.id] = v
    }
  }
  return { tag: d.tag.trim(), type: d.type, options }
}

/** list 字段的值：逗号或空白隔开。 */
export const splitList = (s: string) => s.split(/[\s,]+/).filter(Boolean)

/**
 * 只写的值（secret）是否已经存在：编辑同一类型的对象时，服务端存着它，留空即保持原值。
 * 换了类型就没有了（服务端同样按"原记录也是这个类型"判断）。
 */
export const secretsKept = (d: Draft<string>, target: { type: string } | null) => target !== null && target.type === d.type

/** 还没填的必填项（标签）。下拉有缺省值，不算；只写的值已存在（keepSecrets）时也不算。服务端照样会校验。 */
export function missingRequired<T extends string>(d: Draft<T>, info: FormType<T>, keepSecrets = false): string[] {
  return info.fields
    .filter((f) => f.required && f.kind !== 'select' && !(f.kind === 'secret' && keepSecrets))
    .filter((f) => {
      const v = d.values[f.id]
      return Array.isArray(v) ? !v.length : typeof v === 'string' ? !v.trim() : !v
    })
    .map((f) => f.label)
}

/**
 * field 可以引用的出站 tag：outbound/outbounds 是内置的与其他出站（不含正在编辑的这个：引用自己就成环），
 * member 只能是已选的成员。
 */
export function refCandidates(field: FormField, d: Draft, outbounds: Outbound[], builtin: string[], editingId: number | null): string[] {
  if (field.kind === 'member') return (d.values.members as string[] | undefined) ?? []
  return [...builtin, ...outbounds.filter((o) => o.id !== editingId).map((o) => o.tag)]
}

/** 出站可能被引用的地方（与后端 route.referrers 同一份清单）：其他出站、路由规则（含停用的）、兜底出站、DNS 服务器的 detour。 */
export interface OutboundRefs {
  outbounds: Pick<Outbound, 'tag' | 'type' | 'options'>[]
  rules: Pick<RouteRule, 'name' | 'enabled' | 'action' | 'outbound'>[]
  final: string
  dnsServers: Pick<DnsServer, 'tag' | 'options'>[]
}

const GROUP_TYPES = new Set(['selector', 'urltest'])

/**
 * 引用 tag 的地方，给人看的说明：列表里标出"被谁用"（没人用的出站不承载流量），删除确认与编辑时锁住标签也用它。
 * 只用于提前提示，以服务端的 409 为准（列表可能过时）。规则的序号从 1 起，与列表一致。
 */
export function outboundUsedBy(tag: string, refs: OutboundRefs): string[] {
  const out: string[] = []
  for (const o of refs.outbounds) {
    if ((o.options.members ?? []).includes(tag)) out.push(t(GROUP_TYPES.has(o.type) ? 'outbounds.refs.groupMember' : 'outbounds.refs.outboundMember', { tag: o.tag }))
    if (o.options.detour === tag) out.push(t('outbounds.refs.detour', { tag: o.tag }))
  }
  refs.rules.forEach((r, i) => {
    if (r.action === 'route' && r.outbound === tag) out.push(ruleRef(t('outbounds.refs.rule', { n: i + 1 }), r))
  })
  if (refs.final === tag) out.push(t('outbounds.refs.final'))
  for (const s of refs.dnsServers) if (s.options.detour === tag) out.push(t('outbounds.refs.dnsDetour', { tag: s.tag }))
  return out
}

/** 引用者里的一条规则：「第 n 条路由规则「名字」（已停用）」，DNS 规则（utils/dns.ts）共用。 */
export const ruleRef = (base: string, r: { name: string; enabled: boolean }) =>
  base + (r.name ? t('routing.named', { name: r.name }) : '') + (r.enabled ? '' : t('routing.disabledSuffix'))

const hostPort = (host: string, port?: number) => (host.includes(':') ? `[${host}]` : host) + (port ? `:${port}` : '')

const typeNameOf = (o: Outbound, types: OutboundTypeInfo[]) => types.find((i) => i.type === o.type)?.name ?? o.type

/** 列表的"地址"一栏：服务器、前置出站、分组成员、出口；没有任何说明（如没有选项的直连）是空串。 */
export function outboundAddress(o: Outbound): string {
  const opt = o.options
  const parts: string[] = []
  if (opt.server) parts.push(hostPort(opt.server, opt.port))
  if (opt.detour) parts.push(t('outbounds.summary.via', { tag: opt.detour }))
  if (opt.members?.length) parts.push(t('outbounds.summary.members', { list: opt.members.join(t('common.listSep')) }))
  const bind = [opt.inet4_bind_address, opt.inet6_bind_address, opt.bind_interface].filter(Boolean)
  if (bind.length) parts.push(t('outbounds.summary.bind', { list: bind.join(' / ') }))
  return parts.join(' · ')
}

/**
 * 出站列表的行：内置的（锁住，没有 item）在前，自建的按库里的顺序。
 * usedBy 由调用方给（引用者要看路由规则、兜底与 DNS，不只出站自己）。
 */
export function outboundRows(builtin: string[], outbounds: Outbound[], types: OutboundTypeInfo[], usedBy: (tag: string) => string[]): TagRow<Outbound>[] {
  return [
    ...builtin.map((tag) => ({ key: `builtin-${tag}`, tag, typeName: t('routing.builtin'), address: t('outbounds.builtinNote'), usedBy: usedBy(tag) })),
    ...outbounds.map((o) => ({ key: String(o.id), tag: o.tag, typeName: typeNameOf(o, types), address: outboundAddress(o), usedBy: usedBy(o.tag), item: o })),
  ]
}
