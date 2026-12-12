// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { Inbound, ProtocolInfo } from '../api/inbounds'
import {
  certReady,
  deleteInboundErrorText,
  emptyDraft,
  formatHeaders,
  fromInbound,
  hasProtocolOptions,
  inboundHost,
  needsUsers,
  nodeHost,
  parseHeaders,
  realityBlocks,
  summarize,
  toInput,
  usesPathHost,
  type Draft,
} from './inbounds'

const trojan: ProtocolInfo = {
  protocol: 'trojan',
  tls_modes: ['tls', 'none'],
  transports: ['tcp', 'ws', 'grpc'],
  user_routing: true,
  network: 'tcp',
  tls_tuning: { sni: true, alpn: true, versions: true },
  multiplex: true,
}

const inbound = (tls: Inbound['tls']): Inbound => ({
  id: 7,
  name: 't',
  protocol: 'trojan',
  port: 23456,
  enabled: true,
  listener: {},
  tls,
  transport: { type: 'tcp' },
  options: {},
  created_at: '2026-01-01T00:00:00Z',
})

// 面板证书与手填路径互斥：提交时只带选中的那一种（服务端对同时给出的会拒绝）。
describe('toInput 的证书来源', () => {
  const draft = (over: Partial<Draft>): Draft => ({ ...emptyDraft(trojan), name: 't', certificatePath: '/c.pem', keyPath: '/k.pem', certId: 3, ...over })
  it.each([
    [{ certSource: 'panel' }, { mode: 'tls', cert_id: 3 }],
    [{ certSource: 'manual' }, { mode: 'tls', certificate_path: '/c.pem', key_path: '/k.pem' }],
    [{ certSource: 'panel', tlsMode: 'none' }, { mode: 'none' }],
  ] as const)('%j', (over, want) => {
    expect(toInput(draft(over), trojan).tls).toEqual(want)
  })
})

describe('fromInbound 的证书来源', () => {
  it.each([
    [{ mode: 'tls', cert_id: 3 }, 'panel', 3],
    [{ mode: 'tls', certificate_path: '/c.pem', key_path: '/k.pem' }, 'manual', null],
    [{ mode: 'none' }, 'panel', null], // 之后改成 TLS 时默认推荐面板证书
  ] as const)('%j', (tls, source, id) => {
    const d = fromInbound(inbound(tls))
    expect([d.certSource, d.certId]).toEqual([source, id])
  })
})

describe('certReady', () => {
  it.each([
    [{ certSource: 'panel', certId: null, certificatePath: '/c', keyPath: '/k' }, false],
    [{ certSource: 'panel', certId: 1, certificatePath: '', keyPath: '' }, true],
    [{ certSource: 'manual', certId: 1, certificatePath: '/c', keyPath: ' ' }, false],
    [{ certSource: 'manual', certId: null, certificatePath: '/c', keyPath: '/k' }, true],
  ] as const)('%j', (d, want) => {
    expect(certReady(d)).toBe(want)
  })
})

describe('summarize', () => {
  it.each([
    [{ mode: 'tls', cert_id: 3 }, [{ id: 3, domain: 'a.example.com' }], 'Trojan · 端口 23456 · TLS 证书 · a.example.com'],
    [{ mode: 'tls', cert_id: 4 }, [], 'Trojan · 端口 23456 · TLS 证书 · 证书 #4'],
    [{ mode: 'tls', certificate_path: '/c', key_path: '/k' }, [], 'Trojan · 端口 23456 · TLS 证书'],
  ] as const)('%j', (tls, certs, want) => {
    expect(summarize(inbound(tls), [...certs])).toBe(want)
  })
})

describe('nodeHost', () => {
  it.each([
    [{ node_address: ' node.example.com ', domain: 'panel.example.com' }, 'node.example.com'],
    [{ node_address: '', domain: ' panel.example.com ' }, 'panel.example.com'],
    [{ node_address: '', domain: '' }, ''],
  ])('%j', (s, want) => {
    expect(nodeHost(s)).toBe(want)
  })
})

describe('入站自己的节点地址', () => {
  it.each([
    ['去掉空白后提交', ' node.example.com ', 'node.example.com'],
    ['留空不提交', '', undefined],
    ['只有空白不提交', '  ', undefined],
  ])('toInput %s', (_name, nodeAddress, want) => {
    const input = toInput({ ...emptyDraft(trojan), name: 'n', nodeAddress } as Draft, trojan)
    expect(input.node_address).toBe(want)
  })

  it('fromInbound 读回，没有时是空串', () => {
    expect(fromInbound({ ...inbound({ mode: 'none' }), node_address: 'cdn.example.com' }).nodeAddress).toBe('cdn.example.com')
    expect(fromInbound(inbound({ mode: 'none' })).nodeAddress).toBe('')
  })

  it.each([
    [{ node_address: ' cdn.example.com ' }, 'node.example.com', 'cdn.example.com'],
    [{ node_address: '' }, 'node.example.com', 'node.example.com'],
    [{}, 'node.example.com', 'node.example.com'],
    [{}, '', ''],
  ])('inboundHost %j', (inb, global, want) => {
    expect(inboundHost(inb, global)).toBe(want)
  })
})

describe('deleteInboundErrorText', () => {
  it('points at the route rules page on 409 and passes other errors through', () => {
    const text = deleteInboundErrorText(new ApiError(409, 'conflict', 'inbound "a" is used by route rule 1'))
    expect(text).toContain('路由规则')
    expect(text).toContain('route rule 1')
    expect(deleteInboundErrorText(new ApiError(404, 'inbound_not_found', ''))).toBe('这个入站不存在或已被删除')
  })
})

// Snell：版本 5 只发混淆、版本 6 只发整形（服务端也会清掉另一个）；PSK 留空不发，由服务端生成。
describe('Snell 的表单转换', () => {
  const snell: ProtocolInfo = { protocol: 'snell', tls_modes: ['none'], transports: [], user_routing: false, network: 'tcp', multiplex: false, tls_tuning: { sni: false, alpn: false, versions: false } }
  const draft = (over: Partial<Draft>): Draft => ({ ...emptyDraft(snell), name: 's', ...over })
  it.each([
    [{}, { snell_version: 5, obfs_mode: 'none' }],
    [{ snellObfs: 'http', psk: ' my-server-psk-01 ' }, { snell_version: 5, psk: 'my-server-psk-01', obfs_mode: 'http' }],
    [{ snellVersion: 6, snellObfs: 'http' }, { snell_version: 6, shaping: 'default' }],
    [{ snellVersion: 6, snellShaping: 'unshaped' }, { snell_version: 6, shaping: 'unshaped' }],
  ] as const)('toInput %j', (over, want) => {
    const input = toInput(draft(over), snell)
    expect(input.options).toEqual(want)
    expect(input.tls).toEqual({ mode: 'none' })
    expect(input.transport).toEqual({})
  })

  it('fromInbound 读回版本、PSK、混淆与整形，认不出的值取默认', () => {
    const base: Inbound = { id: 1, name: 's', protocol: 'snell', port: 23456, enabled: true, listener: {}, tls: { mode: 'none' }, transport: {}, options: {}, created_at: '2026-01-01T00:00:00Z' }
    const d = fromInbound({ ...base, options: { snell_version: 6, psk: 'k', shaping: 'unsafe-raw' } })
    expect([d.snellVersion, d.psk, d.snellShaping, d.snellObfs]).toEqual([6, 'k', 'unsafe-raw', 'none'])
    const odd = fromInbound({ ...base, options: { snell_version: 4, obfs_mode: 'tls', shaping: 'fast' } })
    expect([odd.snellVersion, odd.snellObfs, odd.snellShaping]).toEqual([5, 'none', 'default'])
  })
})

describe('按协议的页签与用户要求', () => {
  it.each([
    ['vless', false, false],
    ['trojan', true, false],
    ['anytls', true, false],
    ['hysteria2', true, false],
    ['tuic', true, false],
    ['naive', false, true],
    ['snell', true, true],
  ] as const)('%s：协议参数页 %s，需要用户 %s', (protocol, options, users) => {
    expect([hasProtocolOptions(protocol), needsUsers(protocol)]).toEqual([options, users])
  })
})

// 证书 TLS 的调节项：这种协议调不了的不发，最低版本 1.3 时套件不发。
describe('toInput 的 TLS 调节', () => {
  const tcpTuning = trojan
  const quic: ProtocolInfo = { ...trojan, protocol: 'tuic', transports: [], network: 'udp', tls_tuning: { sni: true, alpn: true, versions: false } }
  const hysteria: ProtocolInfo = { ...quic, protocol: 'hysteria2', tls_tuning: { sni: true, alpn: false, versions: false } }
  const tuned: Partial<Draft> = {
    name: 't',
    tlsMode: 'tls',
    certId: 3,
    tlsServerName: ' front.example.com ',
    alpn: ['h2', 'http/1.1'],
    minVersion: '1.2',
    maxVersion: '1.3',
    cipherSuites: ['TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256'],
  }
  it.each([
    ['tcp 协议全部发出', tcpTuning, {}, { server_name: 'front.example.com', alpn: ['h2', 'http/1.1'], min_version: '1.2', max_version: '1.3', cipher_suites: ['TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256'] }],
    ['最低 1.3 时不发套件', tcpTuning, { minVersion: '1.3' }, { server_name: 'front.example.com', alpn: ['h2', 'http/1.1'], min_version: '1.3', max_version: '1.3' }],
    ['QUIC 协议只有 SNI 与 ALPN', quic, {}, { server_name: 'front.example.com', alpn: ['h2', 'http/1.1'] }],
    ['Hysteria2 只有 SNI', hysteria, {}, { server_name: 'front.example.com' }],
    ['全是缺省什么也不发', tcpTuning, { tlsServerName: '', alpn: [], minVersion: '', maxVersion: '', cipherSuites: [] }, {}],
  ] as const)('%s', (_name, info, over, want) => {
    const tls = toInput({ ...emptyDraft(info), ...tuned, ...over } as Draft, info).tls
    const { mode, cert_id, ...tuning } = tls
    expect([mode, cert_id]).toEqual(['tls', 3])
    expect(JSON.parse(JSON.stringify(tuning))).toEqual(want) // 去掉 undefined 的键
  })

  it('不是证书模式时一个调节项也不发', () => {
    const tls = toInput({ ...emptyDraft(trojan), ...tuned, tlsMode: 'none' } as Draft, trojan).tls
    expect(tls).toEqual({ mode: 'none' })
  })

  it('fromInbound 读回，认不出的版本取缺省', () => {
    const d = fromInbound(inbound({ mode: 'tls', cert_id: 3, server_name: 'a.example.com', alpn: ['h2'], min_version: '1.0', max_version: '1.3', cipher_suites: ['X'] }))
    expect([d.tlsServerName, d.alpn, d.minVersion, d.maxVersion, d.cipherSuites]).toEqual(['a.example.com', ['h2'], '', '1.3', ['X']])
  })
})

describe('监听地址与 socket 选项', () => {
  const quic: ProtocolInfo = { ...trojan, protocol: 'hysteria2', transports: [], network: 'udp' }
  it.each([
    ['留空什么也不发', trojan, {}, {}],
    ['地址与 TCP 选项', trojan, { listenAddress: ' 127.0.0.1 ', tcpFastOpen: true, mptcp: true }, { address: '127.0.0.1', tcp_fast_open: true, tcp_multi_path: true }],
    ['UDP 协议不发 TCP 选项', quic, { listenAddress: '::1', tcpFastOpen: true, mptcp: true }, { address: '::1' }],
  ] as const)('%s', (_name, info, over, want) => {
    const input = toInput({ ...emptyDraft(info), name: 'n', ...over } as Draft, info)
    expect(JSON.parse(JSON.stringify(input.listener))).toEqual(want)
  })

  it('fromInbound 读回', () => {
    const d = fromInbound({ ...inbound({ mode: 'none' }), listener: { address: '10.0.0.1', tcp_fast_open: true, tcp_multi_path: true } })
    expect([d.listenAddress, d.tcpFastOpen, d.mptcp]).toEqual(['10.0.0.1', true, true])
  })
})

describe('Hysteria2 的带宽与伪装', () => {
  const hy: ProtocolInfo = { protocol: 'hysteria2', tls_modes: ['tls'], transports: [], user_routing: true, network: 'udp', multiplex: false, tls_tuning: { sni: true, alpn: false, versions: false } }
  const draft = (over: Partial<Draft>): Draft => ({ ...emptyDraft(hy), name: 'h', tlsMode: 'tls', certId: 1, ...over })
  const options = (over: Partial<Draft>) => JSON.parse(JSON.stringify(toInput(draft(over), hy).options))

  it.each([
    ['不伪装', {}, {}],
    ['带宽', { upMbps: 100, downMbps: 200 }, { up_mbps: 100, down_mbps: 200 }],
    ['忽略客户端带宽', { ignoreClientBandwidth: true }, { ignore_client_bandwidth: true }],
    ['反向代理只带自己的字段', { masqueradeType: 'proxy', masqueradeUrl: ' https://a.example ', masqueradeRewriteHost: true, masqueradeDirectory: '/srv', masqueradeContent: 'x' }, { masquerade: { type: 'proxy', url: 'https://a.example', rewrite_host: true } }],
    ['文件服务', { masqueradeType: 'file', masqueradeDirectory: ' /srv/www ', masqueradeUrl: 'https://a.example' }, { masquerade: { type: 'file', directory: '/srv/www' } }],
    ['固定应答', { masqueradeType: 'string', masqueradeStatus: 503, masqueradeHeaders: 'Content-Type: text/plain\n\nX-A: b: c', masqueradeContent: 'down' }, { masquerade: { type: 'string', status_code: 503, headers: { 'Content-Type': 'text/plain', 'X-A': 'b: c' }, content: 'down' } }],
    ['固定应答缺省', { masqueradeType: 'string' }, { masquerade: { type: 'string' } }],
  ] as const)('toInput %s', (_name, over, want) => {
    expect(options(over)).toEqual(want)
  })

  it('fromInbound 读回伪装的各字段', () => {
    const d = fromInbound({
      ...inbound({ mode: 'tls', cert_id: 1 }),
      protocol: 'hysteria2',
      options: { up_mbps: 50, masquerade: { type: 'string', status_code: 404, headers: { 'X-A': 'b' }, content: 'gone' } },
    })
    expect([d.upMbps, d.downMbps, d.masqueradeType, d.masqueradeStatus, d.masqueradeHeaders, d.masqueradeContent]).toEqual([50, null, 'string', 404, 'X-A: b', 'gone'])
  })
})

describe('TUIC 的认证超时', () => {
  const tuic: ProtocolInfo = { protocol: 'tuic', tls_modes: ['tls'], transports: [], user_routing: true, network: 'udp', multiplex: false, tls_tuning: { sni: true, alpn: true, versions: false } }
  it.each([
    [null, undefined],
    [10, 10],
  ])('%s 秒', (secs, want) => {
    expect(toInput({ ...emptyDraft(tuic), name: 'u', authTimeout: secs }, tuic).options.auth_timeout).toBe(want)
  })
  it('fromInbound：0 与缺省都是留空', () => {
    expect(fromInbound({ ...inbound({ mode: 'tls' }), protocol: 'tuic', options: { auth_timeout: 0 } }).authTimeout).toBeNull()
    expect(fromInbound({ ...inbound({ mode: 'tls' }), protocol: 'tuic', options: { auth_timeout: 8 } }).authTimeout).toBe(8)
  })
})

describe('应答头文本', () => {
  it.each([
    ['', undefined],
    ['  \n ', undefined],
    ['A: 1', { A: '1' }],
    ['A: 1\nB:2\n\nC: x: y', { A: '1', B: '2', C: 'x: y' }],
    ['no colon', { 'no colon': '' }],
  ])('parseHeaders %j', (text, want) => {
    expect(parseHeaders(text)).toEqual(want)
  })
  it('formatHeaders 与 parseHeaders 互逆', () => {
    const h = { 'Content-Type': 'text/html', 'X-A': 'b' }
    expect(parseHeaders(formatHeaders(h))).toEqual(h)
    expect(formatHeaders(undefined)).toBe('')
  })
})

// WebSocket 与 HTTPUpgrade 共用路径与 Host 两个字段；两者都不能承载在 Reality 上（服务端同样拒绝）。
describe('ws 与 httpupgrade 的传输参数', () => {
  const draft = (over: Partial<Draft>): Draft => ({ ...emptyDraft(trojan), name: 't', certId: 3, wsPath: ' /up ', wsHost: 'cdn.example.com', grpcService: 'svc', ...over })
  it.each([
    ['ws', { type: 'ws', path: '/up', host: 'cdn.example.com' }],
    ['httpupgrade', { type: 'httpupgrade', path: '/up', host: 'cdn.example.com' }],
    ['grpc', { type: 'grpc', service_name: 'svc' }],
  ] as const)('%s 只发自己的参数', (transport, want) => {
    const info = { ...trojan, transports: ['tcp', 'ws', 'httpupgrade', 'grpc'] } as ProtocolInfo
    const tr = toInput(draft({ transport, tlsMode: 'tls' }), info).transport
    expect(JSON.parse(JSON.stringify(tr))).toEqual(want)
  })

  it('编辑已有的 httpupgrade 入站时把路径与 Host 还原进草稿', () => {
    const inb: Inbound = { ...inbound({ mode: 'tls', cert_id: 3 }), transport: { type: 'httpupgrade', path: '/up', host: 'cdn.example.com' } }
    expect(fromInbound(inb)).toMatchObject({ transport: 'httpupgrade', wsPath: '/up', wsHost: 'cdn.example.com' })
  })

  it.each([
    ['ws', true, true],
    ['httpupgrade', true, true],
    ['grpc', false, false],
    ['tcp', false, false],
  ] as const)('%s：用路径与 Host %s，被 Reality 挡住 %s', (tr, pathHost, blocked) => {
    expect([usesPathHost(tr), realityBlocks(tr)]).toEqual([pathHost, blocked])
  })
})

// 多路复用：只有协议支持（info.multiplex）才发；padding 脱离多路复用没有意义，不发。
describe('多路复用的表单转换', () => {
  const draft = (over: Partial<Draft>): Draft => ({ ...emptyDraft(trojan), name: 't', certId: 3, ...over })
  it.each([
    [{}, {}],
    [{ multiplex: true }, { multiplex: true }],
    [{ multiplex: true, multiplexPadding: true }, { multiplex: true, multiplex_padding: true }],
    [{ multiplex: false, multiplexPadding: true }, {}],
  ] as const)('toInput %j', (over, want) => {
    expect(JSON.parse(JSON.stringify(toInput(draft(over), trojan).options))).toEqual(want)
  })

  it('不支持多路复用的协议什么也不发', () => {
    const quic: ProtocolInfo = { ...trojan, protocol: 'tuic', transports: [], network: 'udp', multiplex: false }
    expect(toInput({ ...emptyDraft(quic), name: 't', certId: 3, multiplex: true, multiplexPadding: true }, quic).options).not.toHaveProperty('multiplex')
  })

  it('fromInbound 读回两个开关', () => {
    const inb: Inbound = { ...inbound({ mode: 'tls', cert_id: 3 }), options: { multiplex: true, multiplex_padding: true } }
    expect(fromInbound(inb)).toMatchObject({ multiplex: true, multiplexPadding: true })
  })
})

// Trojan 回落：只在纯 TCP 传输下发（服务端也会清掉其他传输上的），服务器留空表示不回落。
describe('Trojan 回落的表单转换', () => {
  const draft = (over: Partial<Draft>): Draft => ({ ...emptyDraft(trojan), name: 't', certId: 3, ...over })
  it.each([
    ['tcp 且填了', { transport: 'tcp', fallbackServer: ' 127.0.0.1 ', fallbackPort: 8080 }, { fallback: { server: '127.0.0.1', port: 8080 } }],
    ['服务器留空', { transport: 'tcp', fallbackServer: '', fallbackPort: 8080 }, {}],
    ['ws 上不发', { transport: 'ws', fallbackServer: '127.0.0.1', fallbackPort: 8080 }, {}],
  ] as const)('%s', (_name, over, want) => {
    const info = { ...trojan, transports: ['tcp', 'ws'] } as ProtocolInfo
    expect(JSON.parse(JSON.stringify(toInput(draft(over), info).options))).toEqual(want)
  })

  it('端口没填时仍发出（交给服务端报"回落需要端口"，不在前端猜缺省）', () => {
    const o = toInput(draft({ transport: 'tcp', fallbackServer: '127.0.0.1', fallbackPort: null }), trojan).options
    expect(JSON.parse(JSON.stringify(o))).toEqual({ fallback: { server: '127.0.0.1', port: 0 } })
  })

  it('fromInbound 读回服务器与端口', () => {
    const inb: Inbound = { ...inbound({ mode: 'tls', cert_id: 3 }), options: { fallback: { server: '127.0.0.1', port: 8080 } } }
    expect(fromInbound(inb)).toMatchObject({ fallbackServer: '127.0.0.1', fallbackPort: 8080 })
  })
})

// AnyTLS 的 padding scheme：留空用内置方案，不发；格式与数值由服务端校验。
describe('AnyTLS 的 padding scheme 表单转换', () => {
  const anytls: ProtocolInfo = { ...trojan, protocol: 'anytls', transports: [], multiplex: false }
  const scheme = 'stop=2\n0=30-30\n1=100-400'
  it.each([
    ['填了', scheme, { padding_scheme: scheme }],
    ['首尾空白去掉', `\n${scheme}\n  `, { padding_scheme: scheme }],
    ['留空不发', '  \n', {}],
  ] as const)('toInput %s', (_name, paddingScheme, want) => {
    const o = toInput({ ...emptyDraft(anytls), name: 'a', certId: 3, paddingScheme }, anytls).options
    expect(JSON.parse(JSON.stringify(o))).toEqual(want)
  })

  it('fromInbound 读回', () => {
    const inb: Inbound = { ...inbound({ mode: 'tls', cert_id: 3 }), protocol: 'anytls', options: { padding_scheme: scheme } }
    expect(fromInbound(inb).paddingScheme).toBe(scheme)
  })
})
