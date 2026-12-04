import { request } from './client'

/** 一条经入站进来、此刻还开着的连接。 */
export interface Connection {
  /** 核心给的标识，断开时用。 */
  id: string
  network: 'tcp' | 'udp' | string
  /** 0 表示不是面板的入站（不会出现）。 */
  inbound_id: number
  /** 0 表示没认出是哪个用户：核心的连接列表里没有用户，面板从核心日志里对出来，尽力而为。 */
  user_id: number
  source_ip: string
  source_port: number
  /** 要访问的域名或 IP 加端口。 */
  destination: string
  /** 最终经由的出站（tag）。 */
  outbound: string
  /** ISO 时间。 */
  start: string
  up_bytes: number
  down_bytes: number
}

export interface ConnectionsReport {
  /** false 时 connections 为空，原因见 reason。 */
  available: boolean
  /** unsupported：核心没有编译 Clash API（with_clash_api），要换核心；not_running：核心没在运行。 */
  reason: '' | 'unsupported' | 'not_running'
  /** 服务端列出时的时刻：已持续时间按它算，不受浏览器时钟偏差影响。 */
  now: string
  /** 按开始时间从早到晚。 */
  connections: Connection[]
}

export const listConnections = () => request<ConnectionsReport>('GET', 'connections')
export const closeConnection = (id: string) => request<void>('DELETE', `connections/${encodeURIComponent(id)}`)
/** 断开认出是这个用户的全部连接，返回断开了几条。 */
export const closeUserConnections = (userId: number) => request<{ closed: number }>('DELETE', `users/${userId}/connections`)
