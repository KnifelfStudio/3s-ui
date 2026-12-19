import type { ConnectionsReport } from '../api/connections'
import type { User, UserState } from '../api/users'
import { toneDotClass } from './tone'
import { usageTone } from './vitals'

/**
 * 用户列表的筛选、排序与统计，都在前端对已取回的整份列表做（几百个用户，不需要服务端分页）。
 * 在线是"此刻有连接"，不是用户自己的状态，所以统计带上的筛选把它与五种状态并列；
 * online 为 null 表示取不到（核心没在运行或不带统计接口）：它不是"没有人在线"。
 */
export type UserFilterState = UserState | 'online'

export interface UserFilter {
  state: UserFilterState | null
  inboundId: number | null
  /** 按名称搜索，不分大小写，首尾空白忽略。 */
  query: string
}

export interface UserCounts {
  total: number
  /** null：取不到。 */
  online: number | null
  active: number
  expiring: number
  exhausted: number
  expired: number
  disabled: number
}

export type UserSortKey = 'created' | 'name' | 'used' | 'expires'
export type SortDir = 'asc' | 'desc'

/** 从连接报告里取出此刻在线的用户；报告还没到、核心没运行或不带接口时是 null。user_id 为 0 是没认出用户的连接，不算。 */
export function onlineUserIds(report: ConnectionsReport | null): ReadonlySet<number> | null {
  if (!report?.available) return null
  return new Set(report.connections.filter((c) => c.user_id > 0).map((c) => c.user_id))
}

/**
 * 统计带的数字。与 filterUsers 按同一个口径数（状态看服务端给的 state，在线看集合），
 * 所以点哪一格，表格就是几行；只数列表里还有的用户，已删除用户的残留连接不算。
 */
export function countByState(users: User[], online: ReadonlySet<number> | null): UserCounts {
  const counts: UserCounts = { total: users.length, online: online ? 0 : null, active: 0, expiring: 0, exhausted: 0, expired: 0, disabled: 0 }
  for (const u of users) {
    counts[u.state]++
    if (online?.has(u.id)) counts.online = (counts.online ?? 0) + 1
  }
  return counts
}

/**
 * 按状态（或在线）、入站、名称筛选，三者同时生效。
 * 在线不可得时忽略"在线"这一项：统计带上那一格此时不可选，不能让一个看不见的选择把表格筛空。
 */
export function filterUsers(users: User[], filter: UserFilter, online: ReadonlySet<number> | null): User[] {
  const query = filter.query.trim().toLowerCase()
  const { state, inboundId } = filter
  return users.filter((u) => {
    if (state === 'online') {
      if (online && !online.has(u.id)) return false
    } else if (state && u.state !== state) return false
    if (inboundId !== null && !u.inbound_ids.includes(inboundId)) return false
    return !query || u.name.toLowerCase().includes(query)
  })
}

// 数字按大小比（user2 在 user10 前面），不分大小写；模块级建一个，排序时反复比较不用每次新建。
const nameCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** 本周期已用占配额的比例（用超了大于 1）；不限配额没有比例，是 null。表格里的进度条与"已用"排序都按它。 */
export const usageRatio = (u: Pick<User, 'quota_bytes' | 'used_bytes'>): number | null => (u.quota_bytes > 0 ? u.used_bytes / u.quota_bytes : null)

// 用量条：占比换成条的长度，颜色按用量等级走语义色（平时是主色，到 75% 提醒，到 90% 告警）。没有配额（不限）就没有条。
// 用户页与订阅详情页共用。
export function usageBar(u: Pick<User, 'quota_bytes' | 'used_bytes'>): { percent: number; indicatorClass: string } | null {
  const ratio = usageRatio(u)
  if (ratio === null) return null
  return { percent: Math.min(100, ratio * 100), indicatorClass: toneDotClass(usageTone(ratio * 100)) }
}

/**
 * 排序的值。不限配额的没有比例，当作最小（"已用"升序排最前）；
 * 永不过期是"最晚"：到期时间升序排最后、降序排最前。
 */
const SORT_VALUES: Record<Exclude<UserSortKey, 'name'>, (u: User) => number> = {
  created: (u) => Date.parse(u.created_at),
  used: (u) => usageRatio(u) ?? -1,
  expires: (u) => (u.expires_at ? Date.parse(u.expires_at) : Infinity),
}

/** 返回新数组。值相同的按 id 排，所以降序正好是升序倒过来，换方向不会让相同值的行互相跳位。 */
export function sortUsers(users: User[], key: UserSortKey, dir: SortDir): User[] {
  const sign = dir === 'asc' ? 1 : -1
  const compare =
    key === 'name'
      ? (a: User, b: User) => nameCollator.compare(a.name, b.name)
      : (a: User, b: User) => {
          const [x, y] = [SORT_VALUES[key](a), SORT_VALUES[key](b)]
          // Infinity - Infinity 是 NaN，所以用比较而不是相减。
          return x < y ? -1 : x > y ? 1 : 0
        }
  return [...users].sort((a, b) => sign * (compare(a, b) || a.id - b.id))
}

/** 用户在（已筛选、已排序的）行里所在的页码，从 1 起；不在行里（被筛选掉了）是 null。新建后据此把表格翻到新用户那一页。 */
export function pageOf(rows: readonly Pick<User, 'id'>[], id: number, pageSize: number): number | null {
  const i = rows.findIndex((u) => u.id === id)
  return i < 0 ? null : Math.floor(i / pageSize) + 1
}

/** 表格里绑定的入站：只摆前 max 个名字，其余折成"+N"（名字放进悬停提示）。入站已不在列表里（不该发生）的显示 #id。 */
export function inboundTags(ids: number[], names: ReadonlyMap<number, string>, max = 2): { shown: string[]; hidden: string[] } {
  const all = ids.map((id) => names.get(id) ?? `#${id}`)
  return { shown: all.slice(0, max), hidden: all.slice(max) }
}
