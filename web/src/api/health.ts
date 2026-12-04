import { request } from './client'

/**
 * ok：sing-box 在监听；not_listening：核心在运行但没有进程监听这个端口；occupied_by_other：端口被别的程序占着；
 * unknown：没能判断（读不出核心的 socket 表等），不算故障。
 */
export type PortState = 'ok' | 'not_listening' | 'occupied_by_other' | 'unknown'

export interface InboundHealth {
  inbound_id: number
  name: string
  protocol: string
  port: number
  /** QUIC 协议（Hysteria2、TUIC）是 udp，其余 tcp。 */
  network: 'tcp' | 'udp'
  state: PortState
  /** 不是 ok 时的原因，可直接显示。 */
  detail: string
}

export interface HealthReport {
  /** false 时 inbounds 为空，原因见 reason。 */
  available: boolean
  /** pending：面板刚启动还没检查过；not_installed：没装核心；not_running：核心没在运行；starting：核心刚（重）启动，给它几秒绑定端口。 */
  reason: '' | 'pending' | 'not_installed' | 'not_running' | 'starting'
  /** ISO 时间；还没检查过为 null。 */
  checked_at: string | null
  inbounds: InboundHealth[]
}

/** 后台最近一次检查的结果（只检查本机，外部能否连上要从别的机器验证）。 */
export const getHealth = () => request<HealthReport>('GET', 'health')
/** 立即重查一次（限频）。 */
export const recheckHealth = () => request<HealthReport>('POST', 'health/check', {})
