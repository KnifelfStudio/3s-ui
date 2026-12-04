import type { Component } from 'vue'
import type { RouteLocationRaw } from 'vue-router'

/** 命令面板里的一条：跳到某个页面，或带 query 的路由（动作只是带参数的路由，页面不需要认识命令面板）。 */
export interface PaletteItem {
  key: string
  /** 文案键，显示时再取，切换语言即时生效。 */
  labelKey: string
  /** 所属菜单分组的文案键：分组下的子项（如「面板设置」的各标签）单看名字认不出是哪一块，显示与搜索时带上它。 */
  groupKey?: string
  icon?: Component
  to: RouteLocationRaw
}

const GROUP_SEP = ' · '

/** 一条的显示文字，也是搜索的对象：分组下的子项是"分组 · 名称"，所以搜分组名也找得到它们。 */
export const paletteLabel = (i: PaletteItem, translate: (key: string) => string): string =>
  i.groupKey ? `${translate(i.groupKey)}${GROUP_SEP}${translate(i.labelKey)}` : translate(i.labelKey)

/**
 * 按标签筛选：不分大小写的子串匹配，空查询（含只有空白）返回全部；
 * 匹配位置越靠前越优先，位置相同保持原有顺序。
 */
export function matchItems(items: PaletteItem[], query: string, label: (i: PaletteItem) => string): PaletteItem[] {
  const q = query.trim().toLowerCase()
  if (!q) return [...items]
  return items
    .map((item) => ({ item, at: label(item).toLowerCase().indexOf(q) }))
    .filter((m) => m.at >= 0)
    .sort((a, b) => a.at - b.at)
    .map((m) => m.item)
}

/** Ctrl/⌘ K。输入法组字期间（含 Shift、Alt 的组合）不算，免得抢了输入法自己的快捷键；按住不放的自动重复也不算，否则面板会一开一合地闪。 */
export const isPaletteShortcut = (e: Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'isComposing' | 'repeat'>) =>
  (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && !e.isComposing && !e.repeat && e.key.toLowerCase() === 'k'
