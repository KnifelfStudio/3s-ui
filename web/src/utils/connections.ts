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
  const inbound = inboundNames.get(c.inbound_id) ?? t('connections.inboundId', { id: c.inbound_id })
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
