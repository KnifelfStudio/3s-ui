import { describe, expect, it } from 'vitest'
import type { Metric, SystemStatus } from '../api/system'
import { emptyStatusSeries, percentOf, pushStatus, usageLevel, usageTone } from './vitals'

describe('usageLevel', () => {
  it.each([
    [0, 'normal'],
    [74.9, 'normal'],
    [75, 'warning'],
    [89.9, 'warning'],
    [90, 'danger'],
    [100, 'danger'],
  ] as const)('%s%% is %s', (percent, want) => {
    expect(usageLevel(percent)).toBe(want)
  })
})

describe('usageTone', () => {
  // 与 usageLevel 的三档对齐：平时是主色，提醒是 warning，告警是 error。用量条与总览磁贴共用这一张映射。
  it.each([
    [0, 'primary'],
    [74.9, 'primary'],
    [75, 'warning'],
    [89.9, 'warning'],
    [90, 'error'],
    [100, 'error'],
  ] as const)('%s%% is %s', (percent, want) => {
    expect(usageTone(percent)).toBe(want)
  })
})

describe('percentOf', () => {
  it.each([
    [0, 100, 0],
    [25, 100, 25],
    [100, 100, 100],
    [150, 100, 100], // 读数略超过总量时不画出界
    [5, 0, 0], // 总量未知
  ])('%s of %s is %s', (used, total, want) => {
    expect(percentOf(used, total)).toBe(want)
  })
})

const status = (unavailable: Metric[] = []): SystemStatus => ({
  cpu_percent: 40,
  memory: { used_bytes: 50, total_bytes: 100 },
  disk: { used_bytes: 20, total_bytes: 100 },
  network: { rx_bytes_per_sec: 300, tx_bytes_per_sec: 100, rx_total_bytes: 0, tx_total_bytes: 0 },
  uptime_seconds: 1,
  unavailable,
})

describe('pushStatus', () => {
  it('adds one point to every curve', () => {
    expect(pushStatus(emptyStatusSeries(), status())).toEqual({ cpu: [40], memory: [50], disk: [20], tx: [100], rx: [300] })
  })

  it.each([
    ['cpu', { cpu: [], memory: [50], disk: [20], tx: [100], rx: [300] }],
    ['memory', { cpu: [40], memory: [], disk: [20], tx: [100], rx: [300] }],
    ['disk', { cpu: [40], memory: [50], disk: [], tx: [100], rx: [300] }],
    ['network', { cpu: [40], memory: [50], disk: [20], tx: [], rx: [] }],
  ] as const)('does not push the unavailable %s metric (its 0 is not a reading)', (metric, want) => {
    expect(pushStatus(emptyStatusSeries(), status([metric]))).toEqual(want)
  })

  it('an unavailable metric leaves its earlier points alone', () => {
    const before = { ...emptyStatusSeries(), cpu: [10, 20] }
    expect(pushStatus(before, status(['cpu'])).cpu).toEqual([10, 20])
  })

  it('treats a missing unavailable list as all available', () => {
    const s = { ...status(), unavailable: undefined } as unknown as SystemStatus
    expect(pushStatus(emptyStatusSeries(), s).cpu).toEqual([40])
  })

  it('does not change the input', () => {
    const before = emptyStatusSeries()
    pushStatus(before, status())
    expect(before).toEqual(emptyStatusSeries())
  })
})
