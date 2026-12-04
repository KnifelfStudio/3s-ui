import type { Metric, SystemStatus } from '../api/system'
import { pushSample } from './series'

export type UsageLevel = 'normal' | 'warning' | 'danger'

/** 占用越高越醒目：平时正常，到 75% 提醒，到 90% 告警。 */
export function usageLevel(percent: number): UsageLevel {
  if (percent >= 90) return 'danger'
  if (percent >= 75) return 'warning'
  return 'normal'
}

// 用量等级对应的语义色（经 utils/tone 取类名）：平时是主色，提醒是 warning，告警是 error。
const USAGE_TONES: Record<UsageLevel, string> = { normal: 'primary', warning: 'warning', danger: 'error' }

/** 占用百分比 → 语义色名：用量条（用户页）与总览磁贴共用，两处的颜色因此一直一致。 */
export const usageTone = (percent: number): string => USAGE_TONES[usageLevel(percent)]

/** 已用占总量的百分比（0–100）；总量未知（0）时是 0。 */
export function percentOf(used: number, total: number): number {
  return total > 0 ? Math.min(100, (used / total) * 100) : 0
}

/** 总览曲线的数据：三个占用百分比，加网络的上行与下行（字节每秒）。 */
export interface StatusSeries {
  cpu: number[]
  memory: number[]
  disk: number[]
  tx: number[]
  rx: number[]
}

export const emptyStatusSeries = (): StatusSeries => ({ cpu: [], memory: [], disk: [], tx: [], rx: [] })

/**
 * 把一次采样加进各条曲线。后端读不出来的指标（unavailable）对应的数字是 0、不能当真，不入曲线，
 * 否则一次读取失败就会在曲线上画出一道掉到 0 的谷。
 */
export function pushStatus(series: StatusSeries, s: SystemStatus): StatusSeries {
  const down = new Set<Metric>(s.unavailable ?? [])
  const next = (key: keyof StatusSeries, metric: Metric, value: number) => (down.has(metric) ? series[key] : pushSample(series[key], value))
  return {
    cpu: next('cpu', 'cpu', s.cpu_percent),
    memory: next('memory', 'memory', percentOf(s.memory.used_bytes, s.memory.total_bytes)),
    disk: next('disk', 'disk', percentOf(s.disk.used_bytes, s.disk.total_bytes)),
    tx: next('tx', 'network', s.network.tx_bytes_per_sec),
    rx: next('rx', 'network', s.network.rx_bytes_per_sec),
  }
}
