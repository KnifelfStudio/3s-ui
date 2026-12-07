import { request } from './client'

/**
 * 面板端口上 HTTPS 的状态（证书按面板基础域名现找，不用重启）：
 * off 没设置基础域名；no_cert 没有覆盖它的已签发证书，只有明文可用；on 在用证书；error 找到了证书但文件读不出，只有明文可用。
 */
export type HttpsState = 'off' | 'no_cert' | 'on' | 'error'

export interface HttpsStatus {
  state: HttpsState
  /** 在用（或读不出）的证书记录的域名，可能是泛域名。 */
  cert_domain: string
  /** error 时是原因；on 时非空表示证书文件最近一次重新读取失败，出示的仍是上一份。 */
  error: string
}

/** 设置页上可以保存的设置。整体替换：保存时要回传完整的内容。 */
export interface SettingsInput {
  /** 分享链接与订阅里的节点地址（主机名或 IP）；空表示自动：取面板基础域名，再没有就用访问面板的主机。 */
  node_address: string
  /** 面板基础域名（用户访问面板用的域名）：订阅地址的前缀用它，面板 HTTPS 的证书按它找；空表示没设置。 */
  domain: string
  /** 保存的面板端口；重启面板后生效。 */
  port: number
  /** 面板路径段（不带斜杠）；与当前页面的路径不同时，重启面板后生效。 */
  panel_path: string
}

/** GET/PUT 设置的响应：保存的设置，加上这次启动的端口情况与 HTTPS 状态。 */
export interface Settings extends SettingsInput {
  /** 这次启动时面板实际监听的端口。 */
  active_port: number
  /** 端口由 -listen / PANEL_LISTEN 指定，设置里改不了。 */
  port_locked: boolean
  /** 保存的端口与这次启动用的不同，重启面板后生效。 */
  restart_required: boolean
  https: HttpsStatus
}

export const getSettings = () => request<Settings>('GET', 'settings')

export const updateSettings = (settings: SettingsInput) => request<Settings>('PUT', 'settings', settings)

/** 让面板重启自己（202 之后开始）；sing-box 核心随之重启。 */
export const restartPanel = () => request<void>('POST', 'panel/restart', {})
