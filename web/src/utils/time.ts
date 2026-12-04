import { currentLocale, t } from '../i18n'

/** 把后端的 ISO 时间按当前语言显示成本地时间，如 "2026/01/01 08:00"、"1/1/26, 08:00"。 */
export function formatDateTime(iso: string): string {
  return new Date(iso).toLocaleString(currentLocale(), { hour12: false, dateStyle: 'short', timeStyle: 'short' })
}

const DURATION_UNITS: [number, string][] = [
  [86400, 'time.day'],
  [3600, 'time.hour'],
  [60, 'time.minute'],
  [1, 'time.second'],
]

/** 把秒数显示成最粗的两级非零单位，如 "3 天 4 小时"、"5 分 12 秒"、"8 秒"（英文 "3d 4h"）。 */
export function formatDuration(totalSeconds: number): string {
  let rest = Math.max(0, Math.floor(totalSeconds))
  const parts: string[] = []
  for (const [size, key] of DURATION_UNITS) {
    const n = Math.floor(rest / size)
    rest -= n * size
    if (n > 0) parts.push(t(key, { n }))
    if (parts.length === 2) break
  }
  return parts.join(' ') || t('time.second', { n: 0 })
}
