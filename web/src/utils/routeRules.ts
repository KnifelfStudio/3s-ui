import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import type { Inbound, ProtocolInfo } from '../api/inbounds'
import type { Condition, ConditionGroup, ConditionId, RouteAction, RouteMatch, RouteRule, RouteRuleCatalog, RouteRuleInput } from '../api/routeRules'
import type { User } from '../api/users'
import { t } from '../i18n'
import { PROTOCOL_LABELS } from './inbounds'

/** 把 list 里第 from 个挪到第 to 个的位置，返回新数组；越界时原样返回一份拷贝。拖拽与上移下移共用。 */
export function moveItem<T>(list: readonly T[], from: number, to: number): T[] {
  const out = [...list]
  if (from === to || from < 0 || to < 0 || from >= out.length || to >= out.length) return out
  const [item] = out.splice(from, 1)
  out.splice(to, 0, item as T)
  return out
}

/** 表单里一个条件的值：文字条件是一整段文字（一行或逗号、空白隔开一个），多选条件是选中的值。 */
export type ConditionValue = string | (string | number)[]

/** 规则表单的草稿，路由规则与 DNS 规则（5.3）共用：target 是命中之后交给的出站或 DNS 服务器。 */
export interface RuleDraft {
  name: string
  action: RouteAction
  target: string
  values: Partial<Record<ConditionId, ConditionValue>>
}

const emptyValue = (c: Condition): ConditionValue => (c.kind === 'values' ? '' : [])

export function emptyRuleDraft(catalog: RouteRuleCatalog): RuleDraft {
  return {
    name: '',
    action: 'route',
    target: catalog.builtin[0] ?? '',
    values: Object.fromEntries(catalog.conditions.map((c) => [c.id, emptyValue(c)])),
  }
}

/** 从已有的规则读出草稿；target 是它的出站或 DNS 服务器（拒绝的规则没有，取缺省）。 */
export function draftFrom(r: Pick<RouteRule, 'name' | 'action' | 'match'>, target: string | undefined, catalog: RouteRuleCatalog): RuleDraft {
  const values: RuleDraft['values'] = {}
  for (const c of catalog.conditions) {
    const v = r.match[c.id] ?? []
    values[c.id] = c.kind === 'values' ? (v as string[]).join('\n') : [...v]
  }
  return { name: r.name, action: r.action, target: target ?? catalog.builtin[0] ?? '', values }
}

export const fromRule = (r: RouteRule, catalog: RouteRuleCatalog): RuleDraft => draftFrom(r, r.outbound, catalog)

/** 草稿里的条件：空的条件不带；规范化（小写、网段写法、端口范围）交给服务端，不在这里猜。 */
export function matchOf(d: RuleDraft, catalog: RouteRuleCatalog): RouteMatch {
  const match: Record<string, unknown> = {}
  for (const c of catalog.conditions) {
    const v = d.values[c.id]
    const list = typeof v === 'string' ? splitValues(v) : (v ?? [])
    if (list.length) match[c.id] = list
  }
  return match as RouteMatch
}

export function toRuleInput(d: RuleDraft, catalog: RouteRuleCatalog): RouteRuleInput {
  const input: RouteRuleInput = { name: d.name.trim(), action: d.action, match: matchOf(d, catalog) }
  if (d.action === 'route') input.outbound = d.target
  return input
}

/** 至少填了一个条件：服务端不收"匹配一切"的规则（要改所有其他流量的去向，用兜底出站）。 */
export function hasCondition(d: RuleDraft, catalog: RouteRuleCatalog): boolean {
  return catalog.conditions.some((c) => {
    const v = d.values[c.id]
    return typeof v === 'string' ? splitValues(v).length > 0 : !!v?.length
  })
}

/** 有内容的高级条件：对话框据此在「高级」标签上标一个点。 */
export function usesAdvanced(d: RuleDraft, catalog: RouteRuleCatalog): boolean {
  return catalog.conditions.filter((c) => c.advanced).some((c) => {
    const v = d.values[c.id]
    return typeof v === 'string' ? splitValues(v).length > 0 : !!v?.length
  })
}

/**
 * 用到了规则集（geosite/geoip）：规则集由面板下载（见 rules.Updater），没下载到时服务端整条略去这条规则、只在日志里警告，
 * 下载到之后自动生效；页面上看不出这一点，对话框据此提示。
 */
export function usesRuleSets(d: RuleDraft): boolean {
  return (['geosite', 'geoip'] as const).some((id) => {
    const v = d.values[id]
    return typeof v === 'string' && splitValues(v).length > 0
  })
}

/** 交给的出站（或 DNS 服务器）不在可选的列表里。服务端的引用保护让这几乎不会发生（列表过时才可能），万一发生要在列表上看得出来。 */
export const targetMissing = (r: { action: RouteAction }, target: string | undefined, available: string[]) =>
  r.action === 'route' && !!target && !available.includes(target)

const GROUP_ORDER: ConditionGroup[] = ['destination', 'port', 'user', 'source', 'inbound', 'protocol', 'query_type']

type Named = Pick<Inbound, 'id' | 'name'>

/** 值太多时只列前几个。 */
function shortList(values: string[], max = 3): string {
  const sep = t('common.listSep')
  return values.length > max ? t('routing.conditions.more', { list: values.slice(0, max).join(sep), n: values.length }) : values.join(sep)
}

const nameOf = (list: Named[], id: number) => list.find((x) => x.id === id)?.name ?? `#${id}`

/**
 * 规则的条件说明，按 sing-box 的语义写出"或"与"且"：同一组（如目标地址：域名类、geosite、目标 IP 段、geoip）里的条件是"或"，
 * 不同组之间是"且"。入站与用户显示名称（找不到时是 #id）。
 */
export function conditionsText(match: RouteMatch, catalog: RouteRuleCatalog, inbounds: Named[] = [], users: Named[] = []): string {
  const groups = GROUP_ORDER.map((g) =>
    catalog.conditions
      .filter((c) => c.group === g)
      .map((c) => {
        const raw = match[c.id] ?? []
        if (!raw.length) return ''
        const ids = raw as number[]
        const values = c.kind === 'inbounds' ? ids.map((id) => nameOf(inbounds, id)) : c.kind === 'users' ? ids.map((id) => nameOf(users, id)) : (raw as string[])
        return `${c.label} ${shortList(values)}`
      })
      .filter(Boolean)
      .join(t('routing.conditions.or')),
  ).filter(Boolean)
  return groups.join(t('routing.conditions.and'))
}

/** 列表里一行的说明："域名后缀 openai.com → up"。 */
export function summarizeRule(r: RouteRule, catalog: RouteRuleCatalog, inbounds: Named[] = [], users: Named[] = []): string {
  const target = r.action === 'reject' ? t('routing.reject') : `→ ${r.outbound}`
  return `${conditionsText(r.match, catalog, inbounds, users)} ${target}`
}

/** 用户下拉里的一项：停用、被配额暂停的用户不在服务端配置里，规则对他们暂时不起作用，标出来。 */
export function userItem(u: Pick<User, 'id' | 'name' | 'state'>): { title: string; value: number } {
  const note = u.state === 'disabled' ? t('routing.conditions.userDisabled') : u.state === 'exhausted' || u.state === 'expired' ? t('routing.conditions.userSuspended') : ''
  return { title: u.name + note, value: u.id }
}

/**
 * 选中的用户里，经哪些入站进来的连接命中不到用户条件：入站的协议不把认证出的用户名交给路由（ProtocolInfo.user_routing 为假）。
 * 返回给人看的说明，如「alice 的入站 n1（Naive）」；没有就是空数组。现在七种协议都支持（5.5 核实），这里防的是将来的协议或核心。
 */
export function userRoutingGaps(
  ids: number[],
  users: Pick<User, 'id' | 'name' | 'inbound_ids'>[],
  inbounds: Pick<Inbound, 'id' | 'name' | 'protocol'>[],
  protocols: Pick<ProtocolInfo, 'protocol' | 'user_routing'>[],
): string[] {
  const unsupported = new Set(protocols.filter((p) => !p.user_routing).map((p) => p.protocol))
  const out: string[] = []
  for (const id of ids) {
    const u = users.find((x) => x.id === id)
    for (const inb of inbounds) {
      if (u?.inbound_ids.includes(inb.id) && unsupported.has(inb.protocol)) out.push(t('routing.conditions.gap', { user: u.name, inbound: inb.name, protocol: PROTOCOL_LABELS[inb.protocol] }))
    }
  }
  return out
}

/** 重排失败的说明：409 是列表过时了（别处刚加了或删了规则）。 */
export function reorderErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('routing.reorderConflict')
  return errorText(err)
}

/** 把输入框的文字拆成值：逗号、空白、换行都算分隔，空的丢掉。规范化（小写、去前导点、网段写法）交给服务端。 */
export function splitValues(text: string): string[] {
  return text.split(/[\s,，]+/).filter(Boolean)
}
