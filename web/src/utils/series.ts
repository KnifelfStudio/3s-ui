/** 曲线保留的点数：轮询 3 秒一个点，约 3 分钟。后端只有当前采样，历史只存在于页面打开期间。 */
export const SERIES_MAX = 60

/** 往序列末尾加一个点，超出 max 就丢最早的。返回新数组，不改入参。 */
export function pushSample(series: number[], value: number, max: number = SERIES_MAX): number[] {
  const next = [...series, value]
  return next.length > max ? next.slice(next.length - max) : next
}

const round = (n: number) => Math.round(n * 100) / 100

/**
 * 迷你曲线的 SVG 点串。坐标系是 viewBox `0 0 (slots-1) 100`：x 是时间槽（最新的点在最右边，没攒满时左边留空），
 * y 向下、100 是基线；yMax 是纵轴上限（不大于 0 当作 1），超出的点画在顶上、负数画在基线上。
 * line 给 polyline，area 给填充的 polygon（沿基线收口）；不足两个点画不出线，两者都是空串。
 */
export function sparkPaths(values: number[], slots: number, yMax: number): { line: string; area: string } {
  if (values.length < 2) return { line: '', area: '' }
  const top = yMax > 0 ? yMax : 1
  const first = slots - values.length
  const line = values
    .map((v, i) => `${first + i},${round(100 - (Math.min(Math.max(v, 0), top) / top) * 100)}`)
    .join(' ')
  return { line, area: `${first},100 ${line} ${slots - 1},100` }
}
