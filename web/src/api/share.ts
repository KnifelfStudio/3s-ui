import { request } from './client'

export interface ShareLink {
  inbound_id: number
  inbound_name: string
  protocol: string
  /** 入站是否启用：停用的入站连不上。 */
  enabled: boolean
  url: string
}

export interface UserLinks {
  user_id: number
  name: string
  links: ShareLink[]
  /**
   * 订阅地址。设置了面板对外地址时是完整地址；没设置时是以 / 开头的路径，按当前页面的源补全（absoluteUrl）。
   * 读取之间新建的用户可能为空串。
   */
  subscription_url: string
}

/** 把 subscription_url 补成完整地址：路径按当前页面的源补全，完整地址原样返回。 */
export const absoluteUrl = (url: string) => new URL(url, location.origin).href

/** 取用户的分享链接与订阅地址，userIds 为空表示全部用户。 */
export const fetchShareLinks = (userIds: number[]) => request<UserLinks[]>('POST', 'share-links', { user_ids: userIds })
