import type { RouteLocationRaw } from 'vue-router'

/** 设置页的标签，也是菜单里「面板设置」各子项的键；顺序就是显示顺序。 */
export const SETTINGS_TABS = ['general', 'security', 'notify', 'rules', 'template'] as const
export type SettingsTab = (typeof SETTINGS_TABS)[number]

/** `?tab=` 的取值：缺省与未知值都当作通用；同一个参数写了几次时取第一个。 */
export function parseSettingsTab(raw: unknown): SettingsTab {
  const value = Array.isArray(raw) ? raw[0] : raw
  return SETTINGS_TABS.find((tab) => tab === value) ?? 'general'
}

/** 去某个标签的路由（菜单子项、旧路径的重定向与页内链接共用）；不带别的参数。 */
export const settingsTabRoute = (tab: SettingsTab): RouteLocationRaw => ({ name: 'settings', query: { tab } })

/**
 * 当前页在菜单里对应的叶子项：设置页看 `?tab=`（菜单子项的高亮才与页内标签一致），
 * 其余按路由名（「路由」页下的路由规则与 DNS 都算「路由」）。不在菜单里的页面返回空串。
 */
export function activeNavName(matched: readonly (string | symbol | undefined)[], query: Record<string, unknown>, leaves: readonly string[]): string {
  if (matched.includes('settings')) return parseSettingsTab(query.tab)
  return leaves.find((name) => matched.includes(name)) ?? ''
}

/**
 * 把一项滚进横向滚动条的可视范围所需的 scrollLeft：已经完整可见（两边各留 margin）就不动，
 * 否则滚到它刚好露出并留出 margin，结果落在 [0, total - size] 内。
 * 单位同为像素；item.start 是它在滚动内容里的左边位置（不是相对视口）。
 * 不用 scrollIntoView：它连页面本身也会纵向滚。
 */
export function revealScrollLeft(view: { scroll: number; size: number; total: number }, item: { start: number; size: number }, margin = 8): number {
  const from = item.start - margin
  const to = item.start + item.size + margin
  const next = from < view.scroll ? from : to > view.scroll + view.size ? to - view.size : view.scroll
  return Math.min(Math.max(0, view.total - view.size), Math.max(0, next))
}
