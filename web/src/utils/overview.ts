/** 总览上以弹窗打开的四项，也是路由 query `open` 的合法取值（命令面板的动作与旧路径 /logs、/backup 的重定向都靠它）。 */
export const OVERVIEW_DIALOGS = ['logs', 'backup', 'versions', 'update'] as const
export type OverviewDialog = (typeof OVERVIEW_DIALOGS)[number]

/** 取 `?open=` 的值：只认四个名字，其余（缺省、未知、重复出现的参数）都是 null。 */
export function parseOpen(query: unknown): OverviewDialog | null {
  return OVERVIEW_DIALOGS.find((d) => d === query) ?? null
}
