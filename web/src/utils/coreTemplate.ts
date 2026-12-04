/** 面板独占的顶层键：入站、出站页面整个生成它们，模板里写了也一定被盖掉（与后端 core.managedKeys 一致）。 */
export const MANAGED_KEYS = ['inbounds', 'outbounds', 'endpoints'] as const

export type TemplateProblem = { kind: 'syntax'; message: string } | { kind: 'notObject' } | { kind: 'managedKey'; key: string }

/**
 * 模板文本有没有明显的问题；空白算合法（没有模板）。规则与后端 CheckTemplate 一致，让人不必等到保存才知道。
 * 不查大小：上限只由服务端管，不在两处各写一份。
 */
export function checkTemplate(text: string): TemplateProblem | null {
  if (!text.trim()) return null
  let value: unknown
  try {
    value = JSON.parse(text)
  } catch (e) {
    return { kind: 'syntax', message: e instanceof Error ? e.message : String(e) }
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return { kind: 'notObject' }
  const key = MANAGED_KEYS.find((k) => k in value)
  return key ? { kind: 'managedKey', key } : null
}

/**
 * 缩进成两个空格；空白返回空串，不合法的 JSON 抛 SyntaxError。
 * ponytail: 超过 2^53 的整数经 JSON.parse 会失精度；sing-box 配置里没有这样的数，而保存发的是原文，只有这个按钮受影响。
 */
export function formatTemplate(text: string): string {
  return text.trim() ? JSON.stringify(JSON.parse(text), null, 2) : ''
}
