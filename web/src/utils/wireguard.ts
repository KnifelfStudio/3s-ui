import type { OutboundOptions } from '../api/outbounds'
import { t } from '../i18n'
import { splitList } from './outbounds'

/**
 * wg-quick 配置（wgcf、Warp 各种生成工具、自建 WireGuard 服务导出的 .conf）导入成 WireGuard 出站的参数。
 * 这里只认结构：一个 [Interface]、一个 [Peer]，键不分大小写，# 起是注释。值的格式（密钥、地址段、MTU 范围）
 * 由服务端的 Normalize 校验，这里不重复一份规则；端口与 MTU 要先转成数字，所以在这里检查是不是整数。
 */
export type WgImport = { ok: true; options: OutboundOptions; ignored: string[] } | { ok: false; error: string }

/** 与出站无关、可以放心丢掉的键：本机网卡、DNS 与脚本（出站不建网卡，DNS 走面板的 DNS 设置），保活由 sing-box 管。 */
const IGNORED = new Set(['dns', 'listenport', 'table', 'fwmark', 'preup', 'postup', 'predown', 'postdown', 'saveconfig', 'persistentkeepalive'])

/** 能出现多次的键：wg-quick 把多行累加起来。 */
const LISTS = new Set(['address', 'allowedips'])

const KNOWN: Record<'interface' | 'peer', Set<string>> = {
  interface: new Set(['privatekey', 'address', 'mtu']),
  peer: new Set(['publickey', 'endpoint', 'allowedips', 'reserved']),
}

export function parseWgQuick(text: string): WgImport {
  const sections = { interface: new Map<string, string>(), peer: new Map<string, string>() }
  const seen = { interface: 0, peer: 0 }
  const ignored: string[] = []
  let current: 'interface' | 'peer' | null = null

  const lines = text.split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const at = (error: string) => fail(t('wg.atLine', { n: i + 1, error }))
    const line = lines[i].replace(/#.*$/, '').trim()
    if (!line) continue
    const header = /^\[(.*)\]$/.exec(line)
    if (header) {
      const name = header[1].trim().toLowerCase()
      if (name !== 'interface' && name !== 'peer') return at(t('wg.unknownSection', { section: header[1] }))
      if (++seen[name] > 1) return at(t(name === 'peer' ? 'wg.onePeer' : 'wg.oneInterface'))
      current = name
      continue
    }
    const eq = line.indexOf('=')
    if (eq < 0) return at(t('wg.keyValue'))
    const rawKey = line.slice(0, eq).trim()
    const key = rawKey.toLowerCase()
    const value = line.slice(eq + 1).trim()
    if (!current) return at(t('wg.outside', { key: rawKey }))
    if (key === 'presharedkey') return at(t('wg.psk'))
    if (IGNORED.has(key)) {
      if (!ignored.includes(rawKey)) ignored.push(rawKey)
      continue
    }
    if (!KNOWN[current].has(key)) return at(t('wg.unknownKey', { section: current === 'peer' ? 'Peer' : 'Interface', key: rawKey }))
    const map = sections[current]
    if (map.has(key) && !LISTS.has(key)) return at(t('wg.duplicate', { key: rawKey }))
    map.set(key, map.has(key) ? `${map.get(key)}, ${value}` : value)
  }

  if (!seen.interface) return fail(t('wg.missingSection', { section: 'Interface' }))
  if (!seen.peer) return fail(t('wg.missingSection', { section: 'Peer' }))
  const iface = sections.interface
  const peer = sections.peer
  for (const [map, key, name] of [
    [iface, 'privatekey', 'PrivateKey'],
    [iface, 'address', 'Address'],
    [peer, 'publickey', 'PublicKey'],
    [peer, 'endpoint', 'Endpoint'],
  ] as const) {
    if (!map.get(key)) return fail(t('wg.missingKey', { key: name }))
  }

  const endpoint = splitEndpoint(peer.get('endpoint')!)
  if (!endpoint) return fail(t('wg.endpoint'))
  const options: OutboundOptions = {
    server: endpoint.host,
    port: endpoint.port,
    address: splitList(iface.get('address')!),
    private_key: iface.get('privatekey')!,
    peer_public_key: peer.get('publickey')!,
  }
  const allowed = splitList(peer.get('allowedips') ?? '')
  if (allowed.length) options.allowed_ips = allowed
  const mtu = iface.get('mtu')
  if (mtu) {
    if (!/^\d+$/.test(mtu)) return fail(t('wg.mtu'))
    options.mtu = Number(mtu)
  }
  const reserved = peer.get('reserved')
  if (reserved) options.reserved = reserved
  return { ok: true, options, ignored }
}

const fail = (error: string): WgImport => ({ ok: false, error })

/** host:port 或 [v6]:port；端口必须是 1-65535 的整数。 */
function splitEndpoint(v: string): { host: string; port: number } | null {
  const m = /^\[([^\]]+)\]:(\d+)$/.exec(v) ?? /^([^:[\]\s]+):(\d+)$/.exec(v)
  if (!m) return null
  const port = Number(m[2])
  return port >= 1 && port <= 65535 ? { host: m[1], port } : null
}
