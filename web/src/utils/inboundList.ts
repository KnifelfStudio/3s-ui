import type { InboundHealth } from '../api/health'
import type { Inbound, Protocol } from '../api/inbounds'
import type { TrafficReport } from '../api/traffic'
import type { User } from '../api/users'
import { isProblem } from './health'
import { needsUsers } from './inbounds'

/**
 * 入站列表的筛选与统计，都在前端对已取回的整份列表做（与 userList.ts 同一套写法）。
 * health 是按入站 id 的端口检查结果；为 null 表示没有结果（核心没运行、还没检查过）：那不是"没有异常"。
 */
export type InboundHealthMap = ReadonlyMap<number, InboundHealth> | null

/** 统计带上可选的两类；"全部"就是没有筛选。 */
export type InboundFilterState = 'enabled' | 'abnormal'

export interface InboundFilter {
  state: InboundFilterState | null
  protocol: Protocol | null
  /** 匹配名称（不分大小写）与端口（数字子串），首尾空白忽略。 */
  query: string
}

export interface InboundCounts {
  total: number
  enabled: number
  /** null：没有端口检查结果。 */
  abnormal: number | null
}

/** 端口异常：只看启用的入站。停用的不检查，表格里也不显示状态，哪怕上一份报告里还留着它的记录。 */
const isAbnormal = (inb: Inbound, health: InboundHealth | undefined) => inb.enabled && isProblem(health)

/**
 * 统计带的数字。与 filterInbounds 用同一个判定，所以点哪一格，表格就是几行。
 */
export function countInbounds(inbounds: Inbound[], health: InboundHealthMap): InboundCounts {
  const counts: InboundCounts = { total: inbounds.length, enabled: 0, abnormal: health ? 0 : null }
  for (const inb of inbounds) {
    if (inb.enabled) counts.enabled++
    if (health && isAbnormal(inb, health.get(inb.id))) counts.abnormal = (counts.abnormal ?? 0) + 1
  }
  return counts
}

/**
 * 按状态、协议、名称或端口筛选，三者同时生效。
 * 没有端口检查结果时忽略"端口异常"这一项：统计带上那一格此时不可选，不能让一个看不见的选择把表格筛空。
 */
export function filterInbounds(inbounds: Inbound[], filter: InboundFilter, health: InboundHealthMap): Inbound[] {
  const query = filter.query.trim().toLowerCase()
  const { state, protocol } = filter
  return inbounds.filter((inb) => {
    if (state === 'enabled' && !inb.enabled) return false
    if (state === 'abnormal' && health && !isAbnormal(inb, health.get(inb.id))) return false
    if (protocol && inb.protocol !== protocol) return false
    return !query || inb.name.toLowerCase().includes(query) || String(inb.port).includes(query)
  })
}

/** 绑定了这个入站的用户，保持原有顺序；表格的用户数与展开的列表都从它来，与用户页按入站筛选的结果一致。 */
export const boundUsers = (users: User[], inboundId: number): User[] => users.filter((u) => u.inbound_ids.includes(inboundId))

/**
 * 入站因为没有生效用户而不会被核心监听（Naive、Snell，见 needsUsers）。生效与后端 ActiveBindings 一致：
 * 启用且没被暂停（到期、流量用尽）。bound 为 null 是没取到用户列表，不知道就不下结论。
 */
export const lacksUsers = (inb: Inbound, bound: User[] | null): boolean =>
  needsUsers(inb.protocol) && bound !== null && !bound.some((u) => u.state === 'active' || u.state === 'expiring')

/** 本周期全部用户的上下行合计；统计接口不可用（核心没运行、不带接口）或还没取到时是 null，那不是 0。 */
export function trafficTotals(report: TrafficReport | null): { up: number; down: number } | null {
  if (!report?.available) return null
  return report.users.reduce((sum, u) => ({ up: sum.up + u.up_bytes, down: sum.down + u.down_bytes }), { up: 0, down: 0 })
}
