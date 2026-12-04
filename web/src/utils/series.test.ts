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
  it.each([
    ['full window, scaled to yMax', [0, 50, 100], 3, 100, '0,100 1,50 2,0', '0,100 0,100 1,50 2,0 2,100'],
    ['newest point is on the right, the left stays empty', [50, 100], 4, 100, '2,50 3,0', '2,100 2,50 3,0 3,100'],
    ['a value above yMax is clamped to the top', [0, 200], 2, 100, '0,100 1,0', '0,100 0,100 1,0 1,100'],
    ['a yMax of 0 does not divide by zero', [0, 0], 2, 0, '0,100 1,100', '0,100 0,100 1,100 1,100'],
    ['a negative value sits on the baseline', [-5, 10], 2, 10, '0,100 1,0', '0,100 0,100 1,0 1,100'],
    ['a single point is not a line', [50], 3, 100, '', ''],
    ['no points', [], 3, 100, '', ''],
  ])('%s', (_name, values, slots, yMax, line, area) => {
    expect(sparkPaths(values, slots, yMax)).toEqual({ line, area })
  })
})
