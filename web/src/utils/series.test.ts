import { describe, expect, it } from 'vitest'
import { pushSample, SERIES_MAX, sparkPaths } from './series'

describe('pushSample', () => {
  it.each([
    ['empty series', [], 1, 3, [1]],
    ['not yet full', [1, 2], 3, 5, [1, 2, 3]],
    ['just full', [1, 2], 3, 3, [1, 2, 3]],
    ['over the max drops the oldest', [1, 2, 3], 4, 3, [2, 3, 4]],
    ['max of 1 keeps only the latest', [1], 2, 1, [2]],
    ['max of 1 on an empty series', [], 7, 1, [7]],
    ['a series already over the max is trimmed', [1, 2, 3, 4, 5], 6, 3, [4, 5, 6]],
    ['zero is a sample like any other', [5], 0, 3, [5, 0]],
  ])('%s', (_name, series, value, max, want) => {
    expect(pushSample(series, value, max)).toEqual(want)
  })

  it('does not change the input', () => {
    const series = [1, 2, 3]
    pushSample(series, 4, 3)
    expect(series).toEqual([1, 2, 3])
  })

  it('defaults to SERIES_MAX points', () => {
    let series: number[] = []
    for (let i = 0; i < SERIES_MAX + 10; i++) series = pushSample(series, i)
    expect(series).toHaveLength(SERIES_MAX)
    expect(series[0]).toBe(10)
    expect(series[SERIES_MAX - 1]).toBe(SERIES_MAX + 9)
  })
})

describe('sparkPaths', () => {
  // 解析路径里的各段 [x1,y1,x2,y2,x,y]，检查形状而不是死盯字符串。
  const segs = (line: string) =>
    line
      .split('C')
      .slice(1)
      .map((s) => s.split(/[ ,]/).map(Number))
  const start = (line: string) => line.slice(1, line.indexOf('C')).split(',').map(Number)

  it.each([
    ['full window, scaled to yMax', [0, 50, 100], 3, 100, [0, 100], [1, 50], [2, 0]],
    ['newest point is on the right, the left stays empty', [50, 100], 4, 100, [2, 50], [3, 0]],
    ['a value above yMax is clamped to the top', [0, 200], 2, 100, [0, 100], [1, 0]],
    ['a yMax of 0 does not divide by zero', [0, 0], 2, 0, [0, 100], [1, 100]],
    ['a negative value sits on the baseline', [-5, 10], 2, 10, [0, 100], [1, 0]],
  ])('%s: the curve passes through every sample', (_name, values, slots, yMax, ...points) => {
    const { line } = sparkPaths(values, slots, yMax)
    expect(start(line)).toEqual(points[0])
    expect(segs(line).map((s) => s.slice(4))).toEqual(points.slice(1))
  })

  it('does not overshoot: a spike or a dip stays within its neighbours', () => {
    for (const values of [[0, 0, 100, 0, 0], [100, 100, 0, 100, 100], [0, 10, 11, 90, 100]]) {
      const ys = new Set(values.map((v) => 100 - v))
      const lo = Math.min(...ys)
      const hi = Math.max(...ys)
      for (const s of segs(sparkPaths(values, values.length, 100).line)) {
        for (const y of [s[1], s[3]]) {
          expect(y).toBeGreaterThanOrEqual(lo)
          expect(y).toBeLessThanOrEqual(hi)
        }
      }
    }
  })

  it('a flat series stays a flat line', () => {
    expect(segs(sparkPaths([5, 5, 5], 3, 10).line).every((s) => s[1] === 50 && s[3] === 50)).toBe(true)
  })

  it('area closes along the baseline', () => {
    const { line, area } = sparkPaths([0, 50, 100], 3, 100)
    expect(area).toBe(`${line}L2,100L0,100Z`)
  })

  it.each([
    ['a single point is not a line', [50]],
    ['no points', []],
  ])('%s', (_name, values) => {
    expect(sparkPaths(values, 3, 100)).toEqual({ line: '', area: '' })
  })
})
