import { request } from './client'

export interface Usage {
  used_bytes: number
  total_bytes: number
}

export type Metric = 'cpu' | 'memory' | 'disk' | 'network' | 'uptime'

/** 服务器的资源占用，来自后端后台定时的采样（面板刚启动、第一轮采样完成前接口返回 503 not_ready）。 */
export interface SystemStatus {
  /** 0–100，相邻两次采样之间。 */
  cpu_percent: number
  memory: Usage
  /** 面板数据目录所在的文件系统。 */
  disk: Usage
  network: {
    rx_bytes_per_sec: number
    tx_bytes_per_sec: number
    /** 开机以来累计。 */
    rx_total_bytes: number
    tx_total_bytes: number
  }
  /** 服务器开机以来。 */
  uptime_seconds: number
  /** 这次读不出来的指标（个别接口读不到不影响其余），对应的数字是 0、不能当真；原因在面板日志里。 */
  unavailable: Metric[]
}

export const getSystemStatus = () => request<SystemStatus>('GET', 'system')
