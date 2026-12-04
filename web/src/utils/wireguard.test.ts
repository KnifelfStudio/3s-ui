// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import { setLocale } from '../i18n'
import { parseWgQuick } from './wireguard'

// wgcf generate 产出的样子（密钥是假的）。
const wgcf = `[Interface]
PrivateKey = CIx8DPBbVxHJx5TFsQikiK1uQTRQKCn/M2yGXrZjB3I=
Address = 172.16.0.2/32
Address = 2606:4700:110:8a36::2/128
DNS = 1.1.1.1
MTU = 1280

[Peer]
PublicKey = bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=
AllowedIPs = 0.0.0.0/0
AllowedIPs = ::/0
Endpoint = engage.cloudflareclient.com:2408
`

describe('parseWgQuick', () => {
  it('wgcf 的配置', () => {
    expect(parseWgQuick(wgcf)).toEqual({
      ok: true,
      options: {
        server: 'engage.cloudflareclient.com',
        port: 2408,
        address: ['172.16.0.2/32', '2606:4700:110:8a36::2/128'],
        private_key: 'CIx8DPBbVxHJx5TFsQikiK1uQTRQKCn/M2yGXrZjB3I=',
        peer_public_key: 'bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=',
        allowed_ips: ['0.0.0.0/0', '::/0'],
        mtu: 1280,
      },
      ignored: ['DNS'],
    })
  })

  it('键不分大小写、行尾注释、CRLF、逗号隔开的地址、IPv6 端点、Reserved 原样交给服务端', () => {
    const text = '[interface]\r\nprivatekey = k # 私钥\r\naddress = 10.0.0.2/32, fd00::2/128\r\n[PEER]\r\npublickey=p\r\nendpoint = [2606:4700:d0::a29f:c005]:500\r\nReserved = [1, 2, 3]\r\nPersistentKeepalive = 25\r\n'
    expect(parseWgQuick(text)).toEqual({
      ok: true,
      options: { server: '2606:4700:d0::a29f:c005', port: 500, address: ['10.0.0.2/32', 'fd00::2/128'], private_key: 'k', peer_public_key: 'p', reserved: '[1, 2, 3]' },
      ignored: ['PersistentKeepalive'],
    })
  })

  const peer = '[Peer]\nPublicKey = p\nEndpoint = a.com:2408\n'
  const iface = '[Interface]\nPrivateKey = k\nAddress = 10.0.0.2/32\n'
  it.each([
    ['', '缺少 [Interface]'],
    [iface, '缺少 [Peer]'],
    ['[Interface]\nAddress = 10.0.0.2/32\n' + peer, '缺少 PrivateKey'],
    ['[Interface]\nPrivateKey = k\n' + peer, '缺少 Address'],
    [iface + '[Peer]\nEndpoint = a.com:1\n', '缺少 PublicKey'],
    [iface + '[Peer]\nPublicKey = p\n', '缺少 Endpoint'],
    ['PrivateKey = k\n' + iface + peer, '第 1 行：PrivateKey 不在'],
    [iface + peer + peer, '第 7 行：只支持一个 [Peer]'],
    [iface + iface + peer, '第 4 行：[Interface] 只能有一个'],
    ['[Wat]\n', '第 1 行：不认识的段落 [Wat]'],
    [iface + 'PrivateKey = k2\n' + peer, '第 4 行：PrivateKey 重复了'],
    [iface + 'Bogus = 1\n' + peer, '第 4 行：[Interface] 里不认识 Bogus'],
    [iface + peer + 'Address = 10.0.0.3/32\n', '[Peer] 里不认识 Address'],
    [iface + peer + 'PresharedKey = x\n', '不支持 PresharedKey'],
    [iface + 'just text\n' + peer, '第 4 行：应当是「键 = 值」'],
    [iface + '[Peer]\nPublicKey = p\nEndpoint = a.com\n', 'Endpoint 应当是'],
    [iface + '[Peer]\nPublicKey = p\nEndpoint = a.com:70000\n', 'Endpoint 应当是'],
    [iface + '[Peer]\nPublicKey = p\nEndpoint = 2606::1:2408\n', 'Endpoint 应当是'],
    [iface + 'MTU = 1280.5\n' + peer, 'MTU 应当是整数'],
  ])('拒绝 %#', (text, error) => {
    const got = parseWgQuick(text)
    expect(got.ok).toBe(false)
    if (!got.ok) expect(got.error).toContain(error)
  })

  it('英文的错误带行号', () => {
    setLocale('en')
    try {
      const got = parseWgQuick('[Wat]\n')
      expect(got.ok ? '' : got.error).toBe('Line 1: unknown section [Wat]; only [Interface] and [Peer] are supported')
      const missing = parseWgQuick('')
      expect(missing.ok ? '' : missing.error).toBe('missing [Interface]')
    } finally {
      setLocale('zh-CN')
    }
  })

  it('错误里没有私钥', () => {
    const got = parseWgQuick('[Interface]\nPrivateKey = secret-value\nPrivateKey = secret-value\n')
    expect(got.ok).toBe(false)
    if (!got.ok) expect(got.error).not.toContain('secret-value')
  })
})

describe('Warp 注册失败的说明', () => {
  it.each(['warp_unreachable', 'warp_rejected', 'warp_bad_response'])('%s 带上原话并指向手动导入', (code) => {
    const text = errorText(new ApiError(502, code, '429 Too Many Requests'))
    expect(text).toContain('429 Too Many Requests')
    expect(text).toContain('手动导入配置')
  })
})
