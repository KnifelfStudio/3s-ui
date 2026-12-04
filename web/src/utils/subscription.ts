/** 订阅端点认的 ?format= 取值（后端 subscription/detect.go 的 formatNames），label 是客户端的名字。 */
export const SUBSCRIPTION_FORMATS = [
  { value: 'clash', label: 'Clash Meta' },
  { value: 'sing-box', label: 'sing-box' },
  { value: 'v2ray', label: 'v2ray' },
] as const

/**
 * 在订阅地址上显式指定格式：覆盖按 User-Agent 的自动选择，给不会自报家门的客户端（或浏览器里看看）用。
 * 用 URL 而不是拼字符串：地址已有查询串时追加、已有 format 时替换，并保留 # 之后的部分。
 */
export function formatUrl(base: string, format: string): string {
  const u = new URL(base)
  u.searchParams.set('format', format)
  return u.href
}
