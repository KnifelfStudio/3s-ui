import type { HistoryRange, TrafficHistory } from '../api/traffic'
import { t } from '../i18n'
import { formatBytes } from './bytes'
import { curveTo, toY } from './series'

export type Dimension = 'total' | 'user'

// 文案在 traffic.ranges.<值>、traffic.dimensions.<值>。
export const RANGES: HistoryRange[] = ['7d', '30d', '90d', '12m']

export const DIMENSIONS: Dimension[] = ['total', 'user']

/** 堆叠图的一层。color 是语义色名（经 utils/tone 的 chartColor 取 Tailwind 调色板色），不是色值。 */
export interface Segment {
  key: string
  label: string
  color: string
  values: number[]
}

/** 按用户时最多单列几个用户，其余合并成"其他"：颜色再多就分不清了。 */
export const MAX_USER_SEGMENTS = 5

// 用户层依次取这些 M3 角色色；"其他"用中性的 outline。
const USER_COLORS = ['primary', 'tertiary', 'secondary', 'info', 'warning']
const OTHER_COLOR = 'outline'

const sum = (a: number[]) => a.reduce((x, y) => x + y, 0)
const add = (a: number[], b: number[]) => a.map((v, i) => v + b[i])

/**
 * 由后端的历史得到堆叠图的各层（自下而上）。
 * 总量：下载与上传两层；按用户：每个用户一层（上行 + 下行），总量最大的 MAX_USER_SEGMENTS 个单列、其余合并为"其他"。
 * 总量相同的用户按 id 排，保证颜色稳定。
 */
export function buildSegments(h: TrafficHistory, dimension: Dimension, nameOf: (userId: number) => string): Segment[] {
  if (dimension === 'total') {
    return [
      { key: 'down', label: t('traffic.down'), color: 'primary', values: h.total.down_bytes },
      { key: 'up', label: t('traffic.up'), color: 'tertiary', values: h.total.up_bytes },
    ]
  }
  const users = h.users
    .map((u) => ({ id: u.user_id, values: add(u.up_bytes, u.down_bytes) }))
    .sort((a, b) => sum(b.values) - sum(a.values) || a.id - b.id)
  const segs: Segment[] = users.slice(0, MAX_USER_SEGMENTS).map((u, i) => ({
    key: `u${u.id}`,
    label: nameOf(u.id),
    color: USER_COLORS[i],
    values: u.values,
  }))
  const rest = users.slice(MAX_USER_SEGMENTS)
  if (rest.length > 0) {
    segs.push({ key: 'other', label: t('traffic.others', { n: rest.length }, rest.length), color: OTHER_COLOR, values: rest.map((u) => u.values).reduce(add) })
  }
  return segs
}

/** 每个桶的堆叠总高度。 */
export function bucketTotals(segs: Segment[], n: number): number[] {
  return Array.from({ length: n }, (_, i) => segs.reduce((t, s) => t + s.values[i], 0))
}

/** 不小于 v 的"好看"数：1、2、5 乘以 10 的幂。 */
function niceCeil(v: number): number {
  const pow = 10 ** Math.floor(Math.log10(v))
  const m = v / pow
  return (m <= 1 ? 1 : m <= 2 ? 2 : m <= 5 ? 5 : 10) * pow
}

/**
 * 纵轴：把最大值向上取到整齐的数。先换算到 formatBytes 会选的单位（1024 进制）再取整，所以刻度读起来是"2 GB"而不是"1.9 GB"。
 * 全为 0 时返回 0，调用方应显示空状态而不是画一张空图。
 */
export function niceMax(maxBytes: number): number {
  if (!(maxBytes > 0)) return 0
  let unit = 1
  while (maxBytes / unit >= 1024) unit *= 1024
  return niceCeil(maxBytes / unit) * unit
}

/** 纵轴刻度，自上而下：最大值、一半、0。 */
export function axisTicks(max: number): string[] {
  return [max, max / 2, 0].map(formatBytes)
}

/**
 * 堆叠面积各层的 SVG 路径（d 属性），顺序同 segs。坐标系是 viewBox `-0.5 0 n 100`：第 i 个桶的点在 x = i，
 * 所以每个桶占 [i-0.5, i+0.5] 一列，与悬停列、横轴标签对齐；y 向下、100 是基线、max 在顶。
 * 每层的上沿是它与下面各层的累计，下沿是下面各层的累计（最底层是基线）；上下沿都是平滑曲线，层与层之间没有缝隙或重叠。
 * 少于两个桶画不出面积，返回空串。
 */
export function stackedAreas(segs: Segment[], n: number, max: number): string[] {
  if (n < 2 || max <= 0) return segs.map(() => '')
  let below = Array<number>(n).fill(0)
  return segs.map((s) => {
    const above = below.map((v, i) => v + s.values[i])
    const top = above.map((v) => toY(v, max))
    const bottom = below.map((v) => toY(v, max))
    below = above
    return `M0,${top[0]}${curveTo(top, 0, 1)}L${n - 1},${bottom[n - 1]}${curveTo([...bottom].reverse(), n - 1, -1)}Z`
  })
}

/** 横轴要显示标签的桶下标：首尾必选，中间均匀取，总数不超过 want。 */
export function labelIndexes(n: number, want = 5): Set<number> {
  if (n <= 0) return new Set()
  if (n <= want) return new Set(Array.from({ length: n }, (_, i) => i))
  const out = new Set<number>()
  for (let k = 0; k < want; k++) out.add(Math.round((k * (n - 1)) / (want - 1)))
  return out
}

/** 桶名的显示：按天 "11-22"，按月 "2026-11"。 */
export function bucketLabel(bucket: string, unit: TrafficHistory['unit']): string {
  return unit === 'day' ? bucket.slice(5) : bucket
}
