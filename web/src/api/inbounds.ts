import { request } from './client'

export type Protocol = 'vless' | 'vmess' | 'trojan' | 'hysteria2' | 'tuic' | 'anytls' | 'naive' | 'snell'
export type TlsMode = 'none' | 'tls' | 'reality'
export type TransportType = 'tcp' | 'ws' | 'httpupgrade' | 'grpc'

export interface Reality {
  /** 被借用握手的真实站点，同时是客户端的 SNI。 */
  handshake_server: string
  handshake_port: number
  /** 十六进制，最长 16 个字符。 */
  short_id: string
  private_key: string
  /** 由私钥推出，只读。 */
  public_key: string
}

export interface Tls {
  mode: TlsMode
  /** 面板证书（证书页里的 id），与下面两个路径互斥；只能选已签发的。 */
  cert_id?: number
  /** 手动填写的证书与私钥路径，供面板之外签发的证书使用。 */
  certificate_path?: string
  key_path?: string
  reality?: Reality
  /** 以下只在证书模式、且协议允许时有效（见 ProtocolInfo.tls_tuning）。 */
  /** 客户端握手用的 SNI，写进分享链接与订阅，不写进服务端配置。 */
  server_name?: string
  /** 按偏好顺序；空表示用缺省。 */
  alpn?: string[]
  min_version?: string
  max_version?: string
  cipher_suites?: string[]
}

/** 监听地址与 socket 选项；全空与不写一样（监听 ::）。 */
export interface Listener {
  address?: string
  /** 只对 TCP 协议有意义。 */
  tcp_fast_open?: boolean
  tcp_multi_path?: boolean
}

export type MasqueradeKind = 'proxy' | 'file' | 'string'

/** Hysteria2 对认证失败的请求怎么应答；只有所选类型的字段有效。 */
export interface Masquerade {
  type: MasqueradeKind
  url?: string
  rewrite_host?: boolean
  directory?: string
  status_code?: number
  headers?: Record<string, string>
  content?: string
}

export interface Transport {
  type?: TransportType
  path?: string
  host?: string
  service_name?: string
}

export interface InboundOptions {
  obfs_password?: string
  /** Hysteria2 端口跳跃的范围，可多段，如 20000-30000,40000-40100；服务端转发由面板用 nft 配。 */
  port_range?: string
  masquerade?: Masquerade
  /** Hysteria2：服务端最大带宽（Mbps），0 不限；与 ignore_client_bandwidth 互斥。 */
  up_mbps?: number
  down_mbps?: number
  ignore_client_bandwidth?: boolean
  congestion_control?: string
  zero_rtt?: boolean
  /** VLESS、VMess、Trojan：多路复用；padding 在服务端是强制的，订阅会照写。 */
  multiplex?: boolean
  multiplex_padding?: boolean
  /** Trojan：回落目标；只在纯 TCP 传输下有效。 */
  fallback?: { server: string; port: number }
  /** AnyTLS：padding scheme，一行一条，留空用内置方案。 */
  padding_scheme?: string
  /** TUIC：等客户端发认证命令的秒数，0 为核心缺省（3 秒）。 */
  auth_timeout?: number
  /** Snell：版本 5（有 HTTP 混淆）或 6（流量整形）。 */
  snell_version?: number
  /** Snell：服务端密钥，所有用户共用；令牌读到的是空串。 */
  psk?: string
  obfs_mode?: string
  shaping?: string
}

export interface Inbound {
  id: number
  name: string
  protocol: Protocol
  port: number
  enabled: boolean
  /** 客户端连这个入站用的主机名或 IP（套 CDN、换域名时填）；空表示沿用设置里的节点地址。 */
  node_address?: string
  listener: Listener
  tls: Tls
  transport: Transport
  options: InboundOptions
  created_at: string
}

/** 创建/编辑时提交的内容：id、启用状态和创建时间由服务端决定。 */
export type InboundInput = Pick<Inbound, 'name' | 'protocol' | 'port' | 'node_address' | 'listener' | 'tls' | 'transport' | 'options'>

/** 一种协议允许的选项；服务端的规则只写在一处，表单据此渲染。 */
export interface ProtocolInfo {
  protocol: Protocol
  /** 第一个是默认。 */
  tls_modes: TlsMode[]
  /** 空表示没有传输层（基于 QUIC 的协议）；第一个是默认。 */
  transports: TransportType[]
  /** 经这种入站进来的连接能否被路由规则的用户条件匹配（5.5）。 */
  user_routing: boolean
  /** 监听的传输层协议：只有 tcp 才有 TCP Fast Open 与 MPTCP 可选。 */
  network: 'tcp' | 'udp'
  /** 证书 TLS 下能调的项；调不了的不显示（服务端也会清掉）。 */
  tls_tuning: TlsTuning
  /** 这种协议的入站能开多路复用（VLESS、VMess、Trojan）。 */
  multiplex: boolean
}

export interface TlsTuning {
  sni: boolean
  alpn: boolean
  /** 最低/最高版本与密码套件。 */
  versions: boolean
}

export const listProtocols = () => request<ProtocolInfo[]>('GET', 'inbounds/protocols')
export const listInbounds = () => request<Inbound[]>('GET', 'inbounds')
export const createInbound = (input: InboundInput) => request<Inbound>('POST', 'inbounds', input)
export const updateInbound = (id: number, input: InboundInput) => request<Inbound>('PUT', `inbounds/${id}`, input)
export const setInboundEnabled = (id: number, enabled: boolean) => request<Inbound>('PATCH', `inbounds/${id}`, { enabled })
export const deleteInbound = (id: number) => request<void>('DELETE', `inbounds/${id}`)
