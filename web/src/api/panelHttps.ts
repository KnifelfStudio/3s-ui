import { request } from './client'

/** 说的是这次启动时的监听：off 没选证书；on 在监听；error 选了证书却没在监听（证书不可用或端口被占），面板只有 HTTP。 */
export type PanelHttpsState = 'off' | 'on' | 'error'

/** 面板自身的 HTTPS：HTTP 之外另开的一个端口。设置保存后在重启面板时生效。 */
export interface PanelHttps {
  /** 保存的证书，0 表示关。 */
  cert_id: number
  /** 保存的 HTTPS 端口，缺省 443。 */
  port: number
  /** 保存的证书的域名（可能是泛域名），关着时为空。 */
  domain: string
  /** 这次启动时用的 HTTPS 端口，state 说的就是它。 */
  active_port: number
  /** 面板 HTTP 监听的端口。 */
  http_port: number
  /** 保存的设置与这次启动时用的不同，重启面板后生效。 */
  restart_required: boolean
  state: PanelHttpsState
  /** error 时是原因；on 时非空表示证书文件最近一次读取失败，出示的仍是上一份。 */
  error: string
}

export const getPanelHttps = () => request<PanelHttps>('GET', 'panel-https')

/** 保存证书（certId 为 0 关闭）与端口，重启面板后生效。 */
export const updatePanelHttps = (certId: number, port: number) => request<PanelHttps>('PUT', 'panel-https', { cert_id: certId, port })

/** 让面板重启自己（202 之后开始）；sing-box 核心随之重启。 */
export const restartPanel = () => request<void>('POST', 'panel/restart', {})
