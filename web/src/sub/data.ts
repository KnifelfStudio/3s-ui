import type { UserState } from '../api/users'

/**
 * 面板注入详情页的数据（后端 httpapi 的 subPageData），字段名与用户 API 一致，用量与状态的格式化直接复用 utils/users。
 * 用量是本周期的，口径同订阅响应头 Subscription-Userinfo。
 */
export interface SubPageData {
  name: string
  state: UserState
  up_bytes: number
  down_bytes: number
  used_bytes: number
  quota_bytes: number
  expires_at: string | null
  reset_day: number
}

/** 读出注入的数据；没有（开发服务器、面板路径下直接打开的 sub.html）或坏了返回 null。 */
export function readSubPageData(doc: Document): SubPageData | null {
  const text = doc.getElementById('sub-data')?.textContent
  if (!text) return null
  try {
    return JSON.parse(text) as SubPageData
  } catch {
    return null
  }
}

/** 订阅地址就是这个页面自己的地址：面板注入的 <base> 是 /sub/<令牌>/，去掉末尾的斜杠。它被打开了，就一定可达。 */
export const pageSubscriptionUrl = (baseURI: string): string => baseURI.replace(/\/$/, '')
