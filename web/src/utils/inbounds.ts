import type { Cert } from '../api/certs'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import type {
  Inbound,
  InboundInput,
  Masquerade,
  MasqueradeKind,
  Protocol,
  ProtocolInfo,
  Reality,
  TlsMode,
  TransportType,
} from '../api/inbounds'
import type { Settings } from '../api/settings'
import { t } from '../i18n'

export const PROTOCOL_LABELS: Record<Protocol, string> = {
  vless: 'VLESS',
  vmess: 'VMess',
  trojan: 'Trojan',
  hysteria2: 'Hysteria2',
  tuic: 'TUIC',
  anytls: 'AnyTLS',
  naive: 'Naive',
  snell: 'Snell',
}

export const tlsLabel = (m: TlsMode) => t(`inbounds.tlsModes.${m}`)
export const TRANSPORT_LABELS: Record<TransportType, string> = { tcp: 'TCP', ws: 'WebSocket', httpupgrade: 'HTTPUpgrade', grpc: 'gRPC' }

// WebSocket 与 HTTPUpgrade 共用路径与 Host 两个字段（服务端也是同一套校验）。
export const usesPathHost = (tr: TransportType | ''): boolean => tr === 'ws' || tr === 'httpupgrade'

// Reality 伪装的是一次普通的 TLS 握手，这两种传输承载不了（服务端同样会拒绝）。
export const realityBlocks = (tr: TransportType | ''): boolean => usesPathHost(tr)

export const CONGESTION_CONTROLS = ['bbr', 'cubic', 'new_reno']

/** Snell 的选项，与后端 inbound.snellOptions 一致：版本 5 有 HTTP 混淆，版本 6 改为流量整形。 */
export const SNELL_VERSIONS = [5, 6] as const
export const SNELL_OBFS = ['none', 'http'] as const
export const SNELL_SHAPINGS = ['default', 'unshaped', 'unsafe-raw'] as const
export const snellVersionLabel = (v: SnellVersion) => t(`inbounds.snellVersions.v${v}`)
export const snellObfsLabel = (m: SnellObfs) => t(`inbounds.snellObfsModes.${m}`)
// 路径里不放连字符，译文的键用驼峰。
export const snellShapingLabel = (s: SnellShaping) => t(`inbounds.snellShapings.${s === 'unsafe-raw' ? 'unsafeRaw' : s}`)
export type SnellVersion = (typeof SNELL_VERSIONS)[number]
export type SnellObfs = (typeof SNELL_OBFS)[number]
export type SnellShaping = (typeof SNELL_SHAPINGS)[number]

/** 服务端 TLS 能选的取值，与后端 inbound/spec.go 一致（版本只给 1.2 与 1.3）。 */
export const TLS_VERSIONS = ['1.2', '1.3'] as const
export type TlsVersion = (typeof TLS_VERSIONS)[number]
export const TLS_ALPNS = ['h3', 'h2', 'http/1.1'] as const
/** TLS 1.2 及以下的密码套件（1.3 的不可配置）。 */
export const TLS_CIPHER_SUITES = [
  'TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256',
  'TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384',
  'TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256',
  'TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384',
  'TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256',
  'TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256',
  'TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA',
  'TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA',
  'TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA',
  'TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA',
  'TLS_RSA_WITH_AES_128_GCM_SHA256',
  'TLS_RSA_WITH_AES_256_GCM_SHA384',
  'TLS_RSA_WITH_AES_128_CBC_SHA',
  'TLS_RSA_WITH_AES_256_CBC_SHA',
] as const

export const MASQUERADE_TYPES: MasqueradeKind[] = ['proxy', 'file', 'string']
export const masqueradeTypeLabel = (m: MasqueradeKind) => t(`inbounds.masqueradeTypes.${m}`)

/** 「名称: 值」一行一个的文本 ⇄ 应答头：表单里用文本框编辑，空行忽略。 */
export function parseHeaders(text: string): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line) continue
    const i = line.indexOf(':')
    // 没有冒号的整行当名称、值为空：服务端对不合法的名称会报错，比悄悄丢掉一行好。
    if (i < 0) out[line] = ''
    else out[line.slice(0, i).trim()] = line.slice(i + 1).trim()
  }
  return Object.keys(out).length ? out : undefined
}

export function formatHeaders(headers: Record<string, string> | undefined): string {
  return Object.entries(headers ?? {})
    .map(([k, v]) => `${k}: ${v}`)
    .join('\n')
}

/** 没有生效用户时核心不会监听的协议，与后端 core.NeedsUsers 一致。 */
export const needsUsers = (p: Protocol) => p === 'naive' || p === 'snell'

/** 有协议专属参数的协议：对话框里才有「协议参数」一页。 */
export const hasProtocolOptions = (p: Protocol) => p === 'trojan' || p === 'anytls' || p === 'hysteria2' || p === 'tuic' || p === 'snell'

/** TLS 证书的来源：面板证书（推荐，续签后自动生效）或手动填写路径（面板之外签发的证书）。 */
export type CertSource = 'panel' | 'manual'
export const CERT_SOURCES: CertSource[] = ['panel', 'manual']
export const certSourceLabel = (s: CertSource) => t(`inbounds.certSources.${s}`)

/**
 * 表单里编辑的状态：把 tls / transport / options 摊平成一层，v-model 才好绑定。
 * 与提交给服务端的结构互相转换（toInput / fromInbound），不适用于当前协议和模式的字段在转换时丢弃。
 */
export interface Draft {
  name: string
  protocol: Protocol
  /** null 表示让服务端自动分配（只在创建时有意义）。 */
  port: number | null
  tlsMode: TlsMode
  certSource: CertSource
  /** 选中的面板证书；null 表示还没选。 */
  certId: number | null
  certificatePath: string
  keyPath: string
  handshakeServer: string
  handshakePort: number | null
  shortId: string
  /** 空表示自动生成（创建）或重新生成（编辑）。 */
  privateKey: string
  /** 只读，编辑时展示。 */
  publicKey: string
  transport: TransportType | ''
  wsPath: string
  wsHost: string
  grpcService: string
  obfsPassword: string
  /** Hysteria2 端口跳跃，可多段："20000-30000,40000-40100"。 */
  portRange: string
  /** 带宽（Mbps），null 不限；与 ignoreClientBandwidth 互斥。 */
  upMbps: number | null
  downMbps: number | null
  ignoreClientBandwidth: boolean
  /** 空串表示不伪装（核心回 404）。 */
  masqueradeType: MasqueradeKind | ''
  masqueradeUrl: string
  masqueradeRewriteHost: boolean
  masqueradeDirectory: string
  /** null 用缺省 200。 */
  masqueradeStatus: number | null
  /** 「名称: 值」一行一个。 */
  masqueradeHeaders: string
  masqueradeContent: string
  congestionControl: string
  zeroRtt: boolean
  multiplex: boolean
  multiplexPadding: boolean
  fallbackServer: string
  fallbackPort: number | null
  paddingScheme: string
  /** 秒，null 用核心缺省。 */
  authTimeout: number | null
  /** 监听地址，空表示 ::（双栈）。 */
  listenAddress: string
  nodeAddress: string
  tcpFastOpen: boolean
  mptcp: boolean
  /** 证书模式下的 SNI、ALPN、版本范围与密码套件；空表示用缺省。 */
  tlsServerName: string
  alpn: string[]
  minVersion: TlsVersion | ''
  maxVersion: TlsVersion | ''
  cipherSuites: string[]
  snellVersion: SnellVersion
  /** 空表示自动生成（创建）或重新生成（编辑）。 */
  psk: string
  snellObfs: SnellObfs
  snellShaping: SnellShaping
}

/** 新建入站的初始表单：协议的默认 TLS 与传输，其余留空由服务端补默认值。 */
export function emptyDraft(info: ProtocolInfo): Draft {
  return {
    name: '',
    protocol: info.protocol,
    port: null,
    tlsMode: info.tls_modes[0],
    certSource: 'panel',
    certId: null,
    certificatePath: '',
    keyPath: '',
    handshakeServer: '',
    handshakePort: null,
    shortId: '',
    privateKey: '',
    publicKey: '',
    transport: info.transports[0] ?? '',
    wsPath: '',
    wsHost: '',
    grpcService: '',
    obfsPassword: '',
    portRange: '',
    upMbps: null,
    downMbps: null,
    ignoreClientBandwidth: false,
    masqueradeType: '',
    masqueradeUrl: '',
    masqueradeRewriteHost: false,
    masqueradeDirectory: '',
    masqueradeStatus: null,
    masqueradeHeaders: '',
    masqueradeContent: '',
    congestionControl: '',
    zeroRtt: false,
    multiplex: false,
    multiplexPadding: false,
    fallbackServer: '',
    fallbackPort: null,
    paddingScheme: '',
    authTimeout: null,
    listenAddress: '',
    nodeAddress: '',
    tcpFastOpen: false,
    mptcp: false,
    tlsServerName: '',
    alpn: [],
    minVersion: '',
    maxVersion: '',
    cipherSuites: [],
    snellVersion: 5,
    psk: '',
    snellObfs: 'none',
    snellShaping: 'default',
  }
}

export function fromInbound(inb: Inbound): Draft {
  const r: Partial<Reality> = inb.tls.reality ?? {}
  const m: Partial<Masquerade> = inb.options.masquerade ?? {}
  return {
    name: inb.name,
    protocol: inb.protocol,
    port: inb.port,
    tlsMode: inb.tls.mode,
    // 已有手填路径的入站保持手动；其余（包括还没用证书的）默认面板证书。
    certSource: inb.tls.certificate_path ? 'manual' : 'panel',
    certId: inb.tls.cert_id ?? null,
    certificatePath: inb.tls.certificate_path ?? '',
    keyPath: inb.tls.key_path ?? '',
    handshakeServer: r.handshake_server ?? '',
    handshakePort: r.handshake_port ?? null,
    shortId: r.short_id ?? '',
    privateKey: r.private_key ?? '',
    publicKey: r.public_key ?? '',
    transport: inb.transport.type ?? '',
    wsPath: inb.transport.path ?? '',
    wsHost: inb.transport.host ?? '',
    grpcService: inb.transport.service_name ?? '',
    obfsPassword: inb.options.obfs_password ?? '',
    portRange: inb.options.port_range ?? '',
    upMbps: inb.options.up_mbps || null,
    downMbps: inb.options.down_mbps || null,
    ignoreClientBandwidth: inb.options.ignore_client_bandwidth ?? false,
    masqueradeType: m.type ?? '',
    masqueradeUrl: m.url ?? '',
    masqueradeRewriteHost: m.rewrite_host ?? false,
    masqueradeDirectory: m.directory ?? '',
    masqueradeStatus: m.status_code ?? null,
    masqueradeHeaders: formatHeaders(m.headers),
    masqueradeContent: m.content ?? '',
    congestionControl: inb.options.congestion_control ?? '',
    zeroRtt: inb.options.zero_rtt ?? false,
    multiplex: inb.options.multiplex ?? false,
    multiplexPadding: inb.options.multiplex_padding ?? false,
    fallbackServer: inb.options.fallback?.server ?? '',
    fallbackPort: inb.options.fallback?.port || null,
    paddingScheme: inb.options.padding_scheme ?? '',
    authTimeout: inb.options.auth_timeout || null,
    listenAddress: inb.listener?.address ?? '',
    nodeAddress: inb.node_address ?? '',
    tcpFastOpen: inb.listener?.tcp_fast_open ?? false,
    mptcp: inb.listener?.tcp_multi_path ?? false,
    tlsServerName: inb.tls.server_name ?? '',
    alpn: inb.tls.alpn ?? [],
    minVersion: TLS_VERSIONS.find((v) => v === inb.tls.min_version) ?? '',
    maxVersion: TLS_VERSIONS.find((v) => v === inb.tls.max_version) ?? '',
    cipherSuites: inb.tls.cipher_suites ?? [],
    snellVersion: inb.options.snell_version === 6 ? 6 : 5,
    psk: inb.options.psk ?? '',
    snellObfs: inb.options.obfs_mode === 'http' ? 'http' : 'none',
    snellShaping: SNELL_SHAPINGS.find((s) => s === inb.options.shaping) ?? 'default',
  }
}

/** 空串不发送：服务端把缺省的字段补成合理的默认值。 */
const orUndefined = (s: string) => s.trim() || undefined

export function toInput(d: Draft, info: ProtocolInfo): InboundInput {
  const input: InboundInput = {
    name: d.name.trim(),
    protocol: d.protocol,
    port: d.port ?? 0,
    listener: {},
    tls: { mode: d.tlsMode },
    transport: {},
    options: {},
  }

  input.node_address = orUndefined(d.nodeAddress)
  input.listener.address = orUndefined(d.listenAddress)
  if (info.network === 'tcp') {
    input.listener.tcp_fast_open = d.tcpFastOpen || undefined
    input.listener.tcp_multi_path = d.mptcp || undefined
  }

  if (d.tlsMode === 'tls') {
    // 两种来源互斥，只带选中的那一种（服务端对同时给出的会拒绝）。
    if (d.certSource === 'panel') {
      input.tls.cert_id = d.certId ?? 0
    } else {
      input.tls.certificate_path = d.certificatePath.trim()
      input.tls.key_path = d.keyPath.trim()
    }
    const tune = info.tls_tuning
    if (tune.sni) input.tls.server_name = orUndefined(d.tlsServerName)
    if (tune.alpn && d.alpn.length) input.tls.alpn = d.alpn
    if (tune.versions) {
      input.tls.min_version = d.minVersion || undefined
      input.tls.max_version = d.maxVersion || undefined
      // 最低版本是 1.3 时套件不起作用（服务端会清掉），不发。
      if (d.cipherSuites.length && d.minVersion !== '1.3') input.tls.cipher_suites = d.cipherSuites
    }
  } else if (d.tlsMode === 'reality') {
    input.tls.reality = {
      handshake_server: d.handshakeServer.trim(),
      handshake_port: d.handshakePort ?? 0,
      short_id: d.shortId.trim(),
      private_key: d.privateKey.trim(),
      public_key: '', // 由私钥推出，服务端忽略这里的值
    }
  }

  if (info.transports.length > 0 && d.transport) {
    input.transport.type = d.transport
    if (usesPathHost(d.transport)) {
      input.transport.path = orUndefined(d.wsPath)
      input.transport.host = orUndefined(d.wsHost)
    } else if (d.transport === 'grpc') {
      input.transport.service_name = orUndefined(d.grpcService)
    }
  }

  if (info.multiplex) {
    input.options.multiplex = d.multiplex || undefined
    input.options.multiplex_padding = (d.multiplex && d.multiplexPadding) || undefined // 脱离多路复用没有意义
  }

  if (d.protocol === 'trojan') {
    // 回落只在纯 TCP 上有效，服务端同样会清掉其他传输上的；服务器留空表示不回落。
    const server = d.fallbackServer.trim()
    if (d.transport === 'tcp' && server) input.options.fallback = { server, port: d.fallbackPort ?? 0 }
  } else if (d.protocol === 'anytls') {
    input.options.padding_scheme = orUndefined(d.paddingScheme.trim())
  } else if (d.protocol === 'hysteria2') {
    input.options.obfs_password = orUndefined(d.obfsPassword)
    input.options.port_range = orUndefined(d.portRange)
    input.options.up_mbps = d.upMbps || undefined
    input.options.down_mbps = d.downMbps || undefined
    input.options.ignore_client_bandwidth = d.ignoreClientBandwidth || undefined
    input.options.masquerade = masqueradeInput(d)
  } else if (d.protocol === 'tuic') {
    input.options.congestion_control = orUndefined(d.congestionControl)
    input.options.zero_rtt = d.zeroRtt || undefined
    input.options.auth_timeout = d.authTimeout || undefined
  } else if (d.protocol === 'snell') {
    input.options.snell_version = d.snellVersion
    input.options.psk = orUndefined(d.psk)
    // 混淆只在版本 5、整形只在版本 6：只发当前版本用得上的那个，服务端也会清掉另一个。
    if (d.snellVersion === 5) input.options.obfs_mode = d.snellObfs
    else input.options.shaping = d.snellShaping
  }
  return input
}

/** 只发所选类型用得上的字段；没选类型就是不伪装。 */
function masqueradeInput(d: Draft): Masquerade | undefined {
  switch (d.masqueradeType) {
    case 'proxy':
      return { type: 'proxy', url: d.masqueradeUrl.trim(), rewrite_host: d.masqueradeRewriteHost || undefined }
    case 'file':
      return { type: 'file', directory: d.masqueradeDirectory.trim() }
    case 'string':
      return { type: 'string', status_code: d.masqueradeStatus ?? undefined, headers: parseHeaders(d.masqueradeHeaders), content: d.masqueradeContent || undefined }
    default:
      return undefined
  }
}

/** 证书表单里该证书是否已选好、填好。 */
export function certReady(d: Pick<Draft, 'certSource' | 'certId' | 'certificatePath' | 'keyPath'>): boolean {
  return d.certSource === 'panel' ? d.certId !== null : d.certificatePath.trim() !== '' && d.keyPath.trim() !== ''
}

/**
 * 列表里一行入站的摘要，如 "VLESS · 端口 23456 · Reality"、"Trojan · 端口 23457 · TLS 证书 · a.example.com"。
 * 绑定面板证书的带上证书域名（certs 里没有就显示 id）。
 */
export function summarize(inb: Inbound, certs: Pick<Cert, 'id' | 'domain'>[] = []): string {
  const parts = [PROTOCOL_LABELS[inb.protocol], t('inbounds.port', { port: inb.port }), securityText(inb, certs)]
  if (inb.transport.type && inb.transport.type !== 'tcp') parts.push(TRANSPORT_LABELS[inb.transport.type])
  return parts.join(' · ')
}

/** 手机列表摘要里的安全方式：TLS 模式，证书模式下带上绑定的证书域名（找不到时写证书编号）。 */
export function securityText(inb: Inbound, certs: Pick<Cert, 'id' | 'domain'>[] = []): string {
  const certId = inb.tls.cert_id
  if (inb.tls.mode !== 'tls' || !certId) return tlsLabel(inb.tls.mode)
  return `${tlsLabel(inb.tls.mode)} · ${certs.find((c) => c.id === certId)?.domain ?? t('inbounds.certId', { id: certId })}`
}

/** 客户端连接的节点地址，与后端 NodeHost 的前两级一致：设置里的节点地址，否则面板基础域名；都没有为空串。 */
export function nodeHost(s: Pick<Settings, 'node_address' | 'domain'>): string {
  return s.node_address.trim() || s.domain.trim()
}

/** 一个入站在分享链接与订阅里用的地址：它自己的节点地址，没填就用全局的（global，见 nodeHost）。 */
export function inboundHost(inb: Pick<Inbound, 'node_address'>, global: string): string {
  return inb.node_address?.trim() || global
}

/** 删除失败的说明：409 是还被路由规则引用着，服务端的原话里列出了这些规则。 */
export function deleteInboundErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('inbounds.deleteInUse', { message: err.message })
  return errorText(err)
}
