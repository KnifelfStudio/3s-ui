import type { RouteLocationRaw } from 'vue-router'
import { settingsTabRoute } from './settingsTabs'

/**
 * 面板内跳转链接允许的目标，与后端 diag.LinkTargets 同名同序（Go 测试盯着，读的就是这个数组）。
 * 链接只能指向清单里的位置：清单之外的一律不当链接。
 */
export const PANEL_TARGETS = [
  'home', 'inbounds', 'users', 'connections', 'outbounds', 'routing', 'dns', 'certs',
  'settings-general', 'settings-security', 'settings-notify', 'settings-rules', 'settings-template',
  'logs', 'backup', 'versions', 'update', 'new-inbound', 'new-user', 'edit-inbound',
] as const
export type PanelTarget = (typeof PANEL_TARGETS)[number]

export interface PanelLink {
  target: string
  /** 仅 edit-inbound。 */
  id?: number
  /** 仅 edit-inbound：编辑弹窗的分页。 */
  tab?: string
}

const ROUTES: Record<Exclude<PanelTarget, 'edit-inbound'>, RouteLocationRaw> = {
  home: { name: 'home' },
  inbounds: { name: 'inbounds' },
  users: { name: 'users' },
  connections: { name: 'connections' },
  outbounds: { name: 'outbounds' },
  routing: { name: 'routeRules' },
  dns: { name: 'dns' },
  certs: { name: 'certs' },
  'settings-general': settingsTabRoute('general'),
  'settings-security': settingsTabRoute('security'),
  'settings-notify': settingsTabRoute('notify'),
  'settings-rules': settingsTabRoute('rules'),
  'settings-template': settingsTabRoute('template'),
  logs: { name: 'home', query: { open: 'logs' } },
  backup: { name: 'home', query: { open: 'backup' } },
  versions: { name: 'home', query: { open: 'versions' } },
  update: { name: 'home', query: { open: 'update' } },
  'new-inbound': { name: 'inbounds', query: { new: '1' } },
  'new-user': { name: 'users', query: { new: '1' } },
}

/** 链接对应的路由；清单之外的目标、缺 id 的 edit-inbound 返回 null。 */
export function panelRoute(link: PanelLink): RouteLocationRaw | null {
  const target = PANEL_TARGETS.find((known) => known === link.target)
  if (!target) return null
  if (target !== 'edit-inbound') return ROUTES[target]
  if (!link.id) return null
  return { name: 'inbounds', query: { edit: String(link.id), ...(link.tab && { tab: link.tab }) } }
}
