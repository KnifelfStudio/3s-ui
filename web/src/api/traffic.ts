import { request } from './client'

/** 一个用户当前周期累计的流量（字节）。没有记录的用户不在列表里，按 0 处理。 */
export interface UserTraffic {
  user_id: number
  up_bytes: number
  down_bytes: number
}

export interface TrafficReport {
  /** false 表示数字不会再增长，原因见 reason。 */
  available: boolean
  /** unsupported：核心没有编译统计接口，要换核心；not_running：核心没在运行。 */
  reason: '' | 'unsupported' | 'not_running'
  users: UserTraffic[]
}

export const getTraffic = () => request<TrafficReport>('GET', 'traffic')

/** 历史范围：最近 7/30/90 天按天，或最近 12 个月按月。与后端 traffic.ParseRange 同步。 */
export type HistoryRange = '7d' | '30d' | '90d' | '12m'

/** 与 buckets 逐项对应的字节数。 */
export interface HistorySeries {
  up_bytes: number[]
  down_bytes: number[]
}

export interface TrafficHistory {
  unit: 'day' | 'month'
  /** 升序，已补齐没有流量的日子：YYYY-MM-DD 或 YYYY-MM。 */
  buckets: string[]
  total: HistorySeries
  /** 只含范围内有过流量的用户；已删除用户的历史随用户一起删除。 */
  users: (HistorySeries & { user_id: number })[]
}

export const getTrafficHistory = (range: HistoryRange) => request<TrafficHistory>('GET', `traffic/history?range=${range}`)
