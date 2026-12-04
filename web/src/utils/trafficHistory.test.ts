import { describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import type { TrafficHistory } from '../api/traffic'
import { axisTicks, bucketLabel, bucketTotals, buildSegments, heightPercent, labelIndexes, MAX_USER_SEGMENTS, niceMax } from './trafficHistory'

const MB = 1024 ** 2
const GB = 1024 ** 3

function history(users: Record<number, [number[], number[]]>): TrafficHistory {
  const n = Object.values(users)[0]?.[0].length ?? 3
  const sum = (i: 0 | 1) => Array.from({ length: n }, (_, k) => Object.values(users).reduce((t, u) => t + u[i][k], 0))
  return {
    unit: 'day',
    buckets: Array.from({ length: n }, (_, i) => `2026-11-0${i + 1}`),
    total: { up_bytes: sum(0), down_bytes: sum(1) },
    users: Object.entries(users).map(([id, [up, down]]) => ({ user_id: Number(id), up_bytes: up, down_bytes: down })),
  }
}

const name = (id: number) => `u${id}`

describe('buildSegments', () => {
  it('总量：下载在下、上传在上，直接取后端的总量', () => {
    const h = history({ 1: [[1, 0, 2], [10, 0, 20]] })
    const segs = buildSegments(h, 'total', name)
    expect(segs.map((s) => [s.key, s.values])).toEqual([
      ['down', [10, 0, 20]],
      ['up', [1, 0, 2]],
    ])
  })

  it('按用户：每个用户上行加下行为一层，总量大的在前，层数据与桶对齐', () => {
    const h = history({ 1: [[1, 1, 1], [1, 1, 1]], 2: [[0, 5, 0], [0, 5, 0]] })
    const segs = buildSegments(h, 'user', name)
    expect(segs.map((s) => [s.label, s.values])).toEqual([
      ['u2', [0, 10, 0]],
      ['u1', [2, 2, 2]],
    ])
    expect(new Set(segs.map((s) => s.color)).size).toBe(2)
  })

  it('按用户：总量相同的按 id 排，颜色稳定', () => {
    const h = history({ 7: [[1], [1]], 3: [[1], [1]] })
    expect(buildSegments(h, 'user', name).map((s) => s.label)).toEqual(['u3', 'u7'])
  })

  it('按用户：超过上限的合并为"其他"，合并后总量不变', () => {
    const users: Record<number, [number[], number[]]> = {}
    for (let id = 1; id <= MAX_USER_SEGMENTS + 2; id++) users[id] = [[id, 0], [0, id]]
    const h = history(users)
    const segs = buildSegments(h, 'user', name)
    expect(segs).toHaveLength(MAX_USER_SEGMENTS + 1)
    const other = segs.at(-1)!
    expect(other.key).toBe('other')
    expect(other.label).toBe('其他 2 人')
    setLocale('en')
    expect(buildSegments(h, 'user', name).at(-1)!.label).toBe('2 others')
    setLocale('zh-CN')
    // 总量最小的两个（id 1、2）被合并：桶 0 里是它们的上行 1+2，桶 1 里是下行 1+2
    expect(other.values).toEqual([3, 3])
    const all = bucketTotals(segs, 2)
    expect(all).toEqual(bucketTotals(buildSegments(h, 'total', name), 2))
    // 层的颜色互不相同
    expect(new Set(segs.map((s) => s.color)).size).toBe(segs.length)
  })

  it('没有用户时没有层', () => {
    const h: TrafficHistory = { unit: 'day', buckets: ['2026-11-01'], total: { up_bytes: [0], down_bytes: [0] }, users: [] }
    expect(buildSegments(h, 'user', name)).toEqual([])
  })
})

describe('niceMax', () => {
  it.each([
    [0, 0],
    [-1, 0],
    [1, 1],
    [3, 5],
    [700, 1000],
    [1500, 2048], // 1.46 KB → 2 KB
    [1.2 * GB, 2 * GB],
    [300 * MB, 500 * MB],
    [1025 * MB, 2 * GB], // 刚过 1 GB：换单位后再取整
    [1000 * MB, 1000 * MB],
  ])('%d → %d', (v, want) => {
    expect(niceMax(v)).toBe(want)
  })

  it('总是不小于输入', () => {
    for (const v of [1, 7, 99, 1023, 1025, 5 * MB + 1, 9.9 * GB, 123 * GB]) expect(niceMax(v)).toBeGreaterThanOrEqual(v)
  })
})

describe('axisTicks / heightPercent', () => {
  it('刻度自上而下：最大值、一半、0', () => {
    expect(axisTicks(2 * GB)).toEqual(['2 GB', '1 GB', '0 B'])
  })
  it.each([
    [0, 100, 0],
    [50, 100, 50],
    [150, 100, 100],
    [5, 0, 0],
  ])('heightPercent(%d, %d) = %d', (v, m, want) => {
    expect(heightPercent(v, m)).toBe(want)
  })
})

describe('labelIndexes', () => {
  it('桶少时全部标注', () => {
    expect([...labelIndexes(4)]).toEqual([0, 1, 2, 3])
  })
  it('桶多时首尾必选、均匀取', () => {
    expect([...labelIndexes(7)]).toEqual([0, 2, 3, 5, 6]) // round(k*6/4)
    const idx = [...labelIndexes(90)]
    expect(idx).toHaveLength(5)
    expect(idx[0]).toBe(0)
    expect(idx.at(-1)).toBe(89)
  })
  it('空', () => {
    expect(labelIndexes(0).size).toBe(0)
  })
})

describe('bucketLabel', () => {
  it('按天去掉年份，按月原样', () => {
    expect(bucketLabel('2026-11-22', 'day')).toBe('11-22')
    expect(bucketLabel('2026-11', 'month')).toBe('2026-11')
  })
})
