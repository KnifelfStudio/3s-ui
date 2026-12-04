import { request } from './client'

/** 设置页上的全部设置。整体替换：保存时要回传完整的内容。 */
export interface Settings {
  /** 分享链接与订阅里的节点地址（主机名或 IP）；空表示自动：取面板对外地址的主机，再没有就用访问面板的主机。 */
  node_address: string
  /** 面板对外地址（订阅链接前缀），如 https://panel.example.com。 */
  public_url: string
  /** 面板路径段（不带斜杠）；与当前页面的路径不同时，重启面板后生效。 */
  panel_path: string
  /** 要求每条连接带 PROXY protocol 头；重启面板后生效。 */
  proxy_protocol: boolean
  /** 核心二进制的绝对路径；空表示数据目录里的 core/sing-box。 */
  core_binary_path: string
}

export const getSettings = () => request<Settings>('GET', 'settings')

export const updateSettings = (settings: Settings) => request<Settings>('PUT', 'settings', settings)
