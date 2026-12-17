import type { Connection, ConnectionsReport } from '../api/connections'
import { t } from '../i18n'
import { formatBytes } from './bytes'
import { pushSample } from './series'
import { formatDuration } from './time'

/** 页面上最多画多少行：轮询每几秒就重画一次，几千行会让页面发卡；汇总仍按全部连接算。 */
export const MAX_ROWS = 500

/** 一个用户（或认不出的那些，userId 为 0）此刻的连接汇总。 */
export interface UserSummary {
  userId: number
  count: number
  /** 去重的来源 IP，按出现的先后。 */
  sources: string[]
  up: number
  down: number
}

/** 按用户汇总：连接数、来源 IP、上下行合计。连接多的在前（一样多按用户 id），认不出的排在最后。 */
export function summarizeByUser(conns: Connection[]): UserSummary[] {
  const by = new Map<number, UserSummary>()
  for (const c of conns) {
    let s = by.get(c.user_id)
    if (!s) {
      s = { userId: c.user_id, count: 0, sources: [], up: 0, down: 0 }
      by.set(c.user_id, s)
    }
    s.count++
    s.up += c.up_bytes
    s.down += c.down_bytes
    if (!s.sources.includes(c.source_ip)) s.sources.push(c.source_ip)
  }
  return [...by.values()].sort((a, b) => Number(a.userId === 0) - Number(b.userId === 0) || b.count - a.count || a.userId - b.userId)
}

/** 已持续的秒数：服务端列出时的时刻减去开始时间，不会是负数。 */
export function ageSeconds(now: string, start: string): number {
  return Math.max(0, (Date.parse(now) - Date.parse(start)) / 1000)
}

/** 用户的显示名：认不出的是「未识别」，名字找不到的（用户列表过时了）是 #id。 */
export function userLabel(id: number, names: ReadonlyMap<number, string>): string {
  if (id === 0) return t('connections.unknownUser')
  return names.get(id) ?? `#${id}`
}

/** 来源地址，IPv6 加方括号。 */
export function sourceText(c: Pick<Connection, 'source_ip' | 'source_port'>): string {
  return c.source_ip.includes(':') ? `[${c.source_ip}]:${c.source_port}` : `${c.source_ip}:${c.source_port}`
}

/** 列表一行的说明：来源 · 入站 · 协议 · 出站 · 已持续 · 流量。 */
export function connDetails(c: Connection, now: string, inboundNames: ReadonlyMap<number, string>): string {
  const inbound = inboundLabel(c.inbound_id, inboundNames)
  return [
    t('connections.from', { source: sourceText(c) }),
    inbound,
    c.network.toUpperCase(),
    t('connections.via', { outbound: c.outbound }),
    ageText(c, now),
    trafficText(c.up_bytes, c.down_bytes),
  ].join(' · ')
}

/** 用户汇总的说明：几条连接、来自哪些 IP（多了只列前三个）、流量。 */
export function summaryDetails(s: UserSummary): string {
  return [t('connections.count', { n: s.count }, s.count), t('connections.from', { source: ipsText(s) }), trafficText(s.up, s.down)].join(' · ')
}

/** 来自哪些 IP，多了只列前三个。 */
export function ipsText(s: UserSummary): string {
  const sep = t('common.listSep')
  return s.sources.length > 3 ? t('connections.manyIps', { ips: s.sources.slice(0, 3).join(sep), n: s.sources.length }) : s.sources.join(sep)
}

/** 入站的显示名：名字找不到的（入站列表过时了）是「入站 #id」。 */
export const inboundLabel = (id: number, names: ReadonlyMap<number, string>) => names.get(id) ?? t('connections.inboundId', { id })

/**
 * 搜索框里一个条件能限定的字段。没写字段的条件在全部字段里找。
 * 字段名不翻译：它们是给人手敲的语法，中英文界面写法一样，教程与收藏的写法也就通用。
 */
export type ConnField = 'user' | 'source' | 'dest' | 'inbound' | 'network' | 'outbound'

const FIELD_ALIASES: Record<string, ConnField> = {
  user: 'user',
  u: 'user',
  ip: 'source',
  src: 'source',
  source: 'source',
  from: 'source',
  dest: 'dest',
  dst: 'dest',
  host: 'dest',
  to: 'dest',
  in: 'inbound',
  inbound: 'inbound',
  net: 'network',
  network: 'network',
  proto: 'network',
  out: 'outbound',
  outbound: 'outbound',
  via: 'outbound',
}

/** 搜索框里的一个条件：在 field（null 是全部字段）里含有 value（已转小写）；negate 时反过来，是"不含"。 */
export interface ConnTerm {
  field: ConnField | null
  value: string
  negate: boolean
}

// 一个条件：可选的 "-"（排除），可选的 "字段:"，然后是带引号的值（引号里可以有空格，缺右引号到末尾为止）或一段不含空白的值（可以为空：只敲了 "user:" 时整段仍按字段认，值空、被忽略）。
const TERM = /(-)?(?:([a-z]+):)?(?:"([^"]*)"?|(\S*))/gi

/**
 * 解析搜索框：空白分隔的多个条件同时满足；"字段:值" 只在这个字段里找，"-" 开头表示排除。
 * 认不出的字段名不当语法，整段按普通文字找：IPv6 地址（fe:…）、"localhost:443" 这类目标里本来就有冒号。
 * 值为空的条件（只敲了 "user:" 或 "-"）还没写完，忽略，免得边打字表格边闪成空的。
 */
export function parseConnQuery(query: string): ConnTerm[] {
  const terms: ConnTerm[] = []
  for (const m of query.matchAll(TERM)) {
    const [whole, minus, key, quoted, bare] = m
    let field: ConnField | null = null
    let value = quoted ?? bare ?? ''
    if (key) {
      const f = FIELD_ALIASES[key.toLowerCase()]
      if (f) field = f
      else value = whole.slice(minus ? 1 : 0)
    }
    value = value.trim().toLowerCase()
    if (value) terms.push({ field, value, negate: Boolean(minus) })
  }
  return terms
}

/** 连接页的筛选条件：搜索框与三个下拉框，同时生效。null 是不按这一项筛。 */
export interface ConnFilter {
  query: string
  inboundId: number | null
  network: string | null
  outbound: string | null
}

export const emptyConnFilter = (): ConnFilter => ({ query: '', inboundId: null, network: null, outbound: null })

/** 有没有在筛：搜索框只有空白、或只有还没写完的条件时不算。 */
export const isFiltering = (f: ConnFilter) => f.inboundId !== null || f.network !== null || f.outbound !== null || parseConnQuery(f.query).length > 0

export interface ConnNames {
  users: ReadonlyMap<number, string>
  inbounds: ReadonlyMap<number, string>
}

/**
 * 按筛选条件过滤，返回新数组、保持原顺序。文字一律按页面上显示的样子找（用户名、带端口的来源、入站名…），
 * 看得见什么就能搜什么：认不出的用户搜「未识别」，名字找不到的搜 #id。
 */
export function filterConnections(conns: Connection[], filter: ConnFilter, names: ConnNames): Connection[] {
  const terms = parseConnQuery(filter.query)
  const { inboundId, outbound } = filter
  const network = filter.network?.toLowerCase() ?? null
  if (!terms.length && inboundId === null && network === null && outbound === null) return conns
  return conns.filter((c) => {
    if (inboundId !== null && c.inbound_id !== inboundId) return false
    if (network !== null && c.network.toLowerCase() !== network) return false
    if (outbound !== null && c.outbound !== outbound) return false
    if (!terms.length) return true
    // 每条连接只算一次各字段的文字，几千条连接、几个条件也不会重复格式化。
    const text: Record<ConnField, string> = {
      user: userLabel(c.user_id, names.users).toLowerCase(),
      source: sourceText(c).toLowerCase(),
      dest: c.destination.toLowerCase(),
      inbound: inboundLabel(c.inbound_id, names.inbounds).toLowerCase(),
      network: c.network.toLowerCase(),
      outbound: c.outbound.toLowerCase(),
    }
    const all = Object.values(text)
    return terms.every(({ field, value, negate }) => (field ? text[field].includes(value) : all.some((s) => s.includes(value))) !== negate)
  })
}

// 数字按大小比（in-2 在 in-10 前面），不分大小写。
const nameCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** 下拉框的选项。 */
export interface ConnFilterOptions {
  inboundIds: number[]
  networks: string[]
  outbounds: string[]
}

/**
 * 下拉框只列此刻连接里出现过的值（选了也没有连接的项不列）。已选的值即使已经没有连接了也留着，
 * 否则下拉框会显示成空白、看不出还在按它筛。入站按名称排，协议与出站按字母排。
 */
export function connFilterOptions(conns: Connection[], filter: ConnFilter, inboundNames: ReadonlyMap<number, string>): ConnFilterOptions {
  const inbounds = new Set<number>()
  const networks = new Set<string>()
  const outbounds = new Set<string>()
  for (const c of conns) {
    inbounds.add(c.inbound_id)
    networks.add(c.network.toLowerCase())
    if (c.outbound) outbounds.add(c.outbound)
  }
  if (filter.inboundId !== null) inbounds.add(filter.inboundId)
  if (filter.network !== null) networks.add(filter.network.toLowerCase())
  if (filter.outbound !== null) outbounds.add(filter.outbound)
  const label = (id: number) => inboundLabel(id, inboundNames)
  return {
    inboundIds: [...inbounds].sort((a, b) => nameCollator.compare(label(a), label(b)) || a - b),
    networks: [...networks].sort(),
    outbounds: [...outbounds].sort(nameCollator.compare),
  }
}

export const trafficText = (up: number, down: number) => `↑ ${formatBytes(up)} ↓ ${formatBytes(down)}`

/** 连接已持续多久。 */
export const ageText = (c: Connection, now: string) => formatDuration(ageSeconds(now, c.start))

/** TCP 与 UDP 的连接条数（别的协议只计入总数）。 */
export function countNetworks(conns: Connection[]): { tcp: number; udp: number } {
  let tcp = 0
  let udp = 0
  for (const c of conns) {
    const n = c.network.toLowerCase()
    if (n === 'tcp') tcp++
    else if (n === 'udp') udp++
  }
  return { tcp, udp }
}

/** 总览连接图的数据：TCP 与 UDP 的条数。 */
export interface ConnSeries {
  tcp: number[]
  udp: number[]
}

export const emptyConnSeries = (): ConnSeries => ({ tcp: [], udp: [] })

/** 把一次连接报告加进曲线。核心没运行或不带接口（available 为 false）时连接数是未知而不是 0，不入曲线。 */
export function pushConnections(series: ConnSeries, report: ConnectionsReport): ConnSeries {
  if (!report.available) return series
  const { tcp, udp } = countNetworks(report.connections)
  return { tcp: pushSample(series.tcp, tcp), udp: pushSample(series.udp, udp) }
}
