export const GIB = 1024 ** 3

/** 把字节数显示成最合适的单位，如 "512 MB"、"5 GB"、"1.5 TB"。 */
export function formatBytes(bytes: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = Math.max(0, bytes)
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  // 整数不带小数点；其余保留一位。
  return `${Number.isInteger(value) ? value : value.toFixed(1)} ${units[i]}`
}
