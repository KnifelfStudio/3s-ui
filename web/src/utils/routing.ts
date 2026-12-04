// 出站与 DNS 服务器两张列表共用的小逻辑：行的形状、搜索、"被谁引用"的一行说明。
import { t } from '../i18n'

/**
 * 出站与 DNS 服务器列表（`TagTable`）的一行：标签、类型、地址、被谁引用。
 * 内置的（direct、local、fakeip）没有 item：锁住，没有编辑与删除。
 */
export interface TagRow<T = unknown> {
  key: string
  tag: string
  typeName: string
  address: string
  usedBy: string[]
  item?: T
}

/**
 * 按标签、类型名、地址搜索（不分大小写，首尾空白忽略，空查询全部保留）。地址里含前置出站、成员等说明，所以搜被引用的名字也找得到引用它的行。
 * 搜索在前端对已取回的整份列表做，保持原有顺序。
 */
export function filterTagRows<T>(rows: TagRow<T>[], query: string): TagRow<T>[] {
  const q = query.trim().toLowerCase()
  if (!q) return rows
  return rows.filter((r) => [r.tag, r.typeName, r.address].some((s) => s.toLowerCase().includes(q)))
}

/** 列表里"被谁引用"的一行：没人引用时给出 idle（出站没人引用就不承载流量，这一点要看得出来）。 */
export const usageText = (usedBy: string[], idle: string) => (usedBy.length ? t('routing.usedBy', { list: usedBy.join(t('common.listSep')) }) : idle)
