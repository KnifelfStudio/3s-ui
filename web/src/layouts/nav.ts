import {
  ArrowDownToLine,
  ArrowUpFromLine,
  Bell,
  CirclePlus,
  CloudDownload,
  Code,
  Compass,
  Database,
  File,
  House,
  IdCard,
  ListFilter,
  Save,
  Settings,
  ShieldCheck,
  Tags,
  UserPlus,
  Users,
  Wrench,
  Zap,
} from '@lucide/vue'
import type { Component } from 'vue'
import type { RouteLocationRaw } from 'vue-router'
import type { OverviewDialog } from '../utils/overview'
import type { PaletteItem } from '../utils/palette'
import { SETTINGS_TABS, settingsTabRoute, type SettingsTab } from '../utils/settingsTabs'

/**
 * 菜单项。名称就是路由名，文案取 nav.<label>（缺省同名称）；`to` 缺省时按名称跳转，
 * 要带 query 的子项（如设置页的标签）才需要写，这样的子项名称也只作菜单的键。
 * 有 children 的是分组（只有一层），名称同样只作菜单的键、不是路由。
 * tabs 是页内标签（如「路由」页里的 DNS）：不是菜单项，菜单高亮落在这一项上，命令面板里作为"这一项 · 标签"列出。
 */
export interface NavItem {
  name: string
  icon: Component
  label?: string
  to?: RouteLocationRaw
  children?: NavItem[]
  tabs?: NavItem[]
}

const settingsIcons: Record<SettingsTab, Component> = {
  general: Wrench,
  security: ShieldCheck,
  notify: Bell,
  rules: ListFilter,
  template: Code,
}

/** 侧栏里的一段菜单，带小标题（文案取 nav.section.<key>）。 */
export interface NavSection {
  key: 'run' | 'proxy' | 'system'
  items: NavItem[]
}

/** 导航清单只有这一份：侧栏菜单、命令面板与顶栏的页名都读它，新增菜单项只改这里。 */
export const navSections: NavSection[] = [
  {
    key: 'run',
    items: [
      { name: 'home', icon: House },
      { name: 'connections', icon: Zap },
    ],
  },
  {
    key: 'proxy',
    items: [
      { name: 'inbounds', icon: ArrowDownToLine },
      { name: 'users', icon: Users },
      { name: 'outbounds', icon: ArrowUpFromLine },
      // 路由规则是缺省页；DNS 在页内标签里（路由名 dns），不占菜单位置。
      { name: 'routing', icon: Compass, tabs: [{ name: 'dns', icon: Database }] },
    ],
  },
  {
    key: 'system',
    items: [
      { name: 'certs', icon: IdCard },
      {
        name: 'settingsGroup',
        label: 'settings',
        icon: Settings,
        // 子项就是设置页的各个标签：键是标签名，不是路由名（路由都是 settings）。
        children: SETTINGS_TABS.map((tab) => ({ name: tab, icon: settingsIcons[tab], to: settingsTabRoute(tab) })),
      },
    ],
  },
]

export const nav: NavItem[] = navSections.flatMap((s) => s.items)

/** 摊平成可以跳转的叶子项（分组本身不是页面）。 */
export const flattenNav = (items: NavItem[]): NavItem[] => items.flatMap((n) => (n.children ? flattenNav(n.children) : [n]))

export const navLabelKey = (n: NavItem) => `nav.${n.label ?? n.name}`
export const navTarget = (n: NavItem): RouteLocationRaw => n.to ?? { name: n.name }

/** 叶子项连同它所在的分组（「面板设置 / 通用」）；不在菜单里的名称是空数组。 */
export function navTrail(name: string | undefined): NavItem[] {
  for (const n of nav) {
    if (n.name === name) return [n]
    const child = n.children?.find((c) => c.name === name)
    if (child) return [n, child]
  }
  return []
}

const pageItem = (n: NavItem, group?: NavItem): PaletteItem => ({
  key: n.name,
  labelKey: navLabelKey(n),
  groupKey: group && navLabelKey(group),
  icon: n.icon,
  to: navTarget(n),
})

/** 命令面板的"页面"组。分组下的子项与页内标签带着所属项的名字（"面板设置 · 通知"、"路由 · DNS"），搜"设置"、"路由"也找得到。 */
export const navPaletteItems: PaletteItem[] = nav.flatMap((n) =>
  n.children ? n.children.map((c) => pageItem(c, n)) : [pageItem(n), ...(n.tabs ?? []).map((tab) => pageItem(tab, n))],
)

/** 总览上以弹窗打开的东西：总览处理 `?open=` 后把参数去掉（见 HomeView）。 */
const openOnHome = (dialog: OverviewDialog, icon: Component): PaletteItem => ({
  key: `open-${dialog}`,
  labelKey: `palette.open.${dialog}`,
  icon,
  to: { name: 'home', query: { open: dialog } },
})

/** 命令面板的"动作"组：带 query 的路由（总览的 `?open=`、入站与用户页的 `?new=1`），由各页面自己处理。 */
export const paletteActions: PaletteItem[] = [
  { key: 'new-inbound', labelKey: 'palette.newInbound', icon: CirclePlus, to: { name: 'inbounds', query: { new: '1' } } },
  { key: 'new-user', labelKey: 'palette.newUser', icon: UserPlus, to: { name: 'users', query: { new: '1' } } },
  openOnHome('logs', File),
  openOnHome('backup', Save),
  openOnHome('versions', Tags),
  openOnHome('update', CloudDownload),
]
