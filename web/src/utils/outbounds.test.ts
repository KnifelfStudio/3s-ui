// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import type { Outbound, OutboundTypeInfo } from '../api/outbounds'
import { setLocale } from '../i18n'
import { emptyDraft, fromOutbound, missingRequired, outboundAddress, outboundRows, outboundUsedBy, refCandidates, secretsKept, switchType, toInput, type OutboundRefs } from './outbounds'

// 与后端 route.Describe 同形的一小份定义。
const socks: OutboundTypeInfo = {
  type: 'socks',
  name: 'SOCKS5',
  fields: [
    { id: 'server', label: '服务器', kind: 'text', required: true, advanced: false },
    { id: 'port', label: '端口', kind: 'number', required: true, advanced: false },
    { id: 'username', label: '用户名', kind: 'text', required: false, advanced: false },
    { id: 'password', label: '密码', kind: 'password', required: false, advanced: false },
    { id: 'detour', label: '前置出站', kind: 'outbound', required: false, advanced: true },
  ],
}
const ss: OutboundTypeInfo = {
  type: 'shadowsocks',
  name: 'Shadowsocks',
  fields: [
    { id: 'server', label: '服务器', kind: 'text', required: true, advanced: false },
    { id: 'port', label: '端口', kind: 'number', required: true, advanced: false },
    { id: 'method', label: '加密方式', kind: 'select', required: true, advanced: false, options: ['2022-blake3-aes-128-gcm', 'aes-128-gcm'] },
    { id: 'password', label: '密码', kind: 'password', required: true, advanced: false },
  ],
}
const selector: OutboundTypeInfo = {
  type: 'selector',
  name: '手动选择',
  fields: [
    { id: 'members', label: '成员', kind: 'outbounds', required: true, advanced: false },
    { id: 'default', label: '缺省选中', kind: 'member', required: false, advanced: false },
  ],
}
const urltest: OutboundTypeInfo = {
  type: 'urltest',
  name: '自动选择',
  fields: [
    { id: 'members', label: '成员', kind: 'outbounds', required: true, advanced: false },
    { id: 'interval', label: '间隔', kind: 'number', required: false, advanced: true },
  ],
}
const wireguard: OutboundTypeInfo = {
  type: 'wireguard',
  name: 'WireGuard',
  fields: [
    { id: 'server', label: '对端地址', kind: 'text', required: true, advanced: false },
    { id: 'address', label: '本端地址', kind: 'list', required: true, advanced: false },
    { id: 'private_key', label: '私钥', kind: 'secret', required: true, advanced: false },
    { id: 'allowed_ips', label: '允许的地址段', kind: 'list', required: false, advanced: true },
  ],
}
const types = [socks, ss, selector, urltest, wireguard]

const ob = (id: number, tag: string, type: Outbound['type'], options: Outbound['options']): Outbound => ({ id, tag, type, options, created_at: '' })

describe('草稿与提交', () => {
  it('新建的草稿：下拉取第一个、成员是空数组', () => {
    expect(emptyDraft(ss).values).toEqual({ server: '', port: '', method: '2022-blake3-aes-128-gcm', password: '' })
    expect(emptyDraft(selector).values).toEqual({ members: [], default: '' })
  })

  it('编辑时原样读出、原样交回（数字转回数字）', () => {
    const o = ob(1, 'up', 'socks', { server: 'a.com', port: 1080, username: 'u', password: 'p', detour: 'x' })
    expect(toInput(fromOutbound(o, socks), socks)).toEqual({ tag: 'up', type: 'socks', options: o.options })
  })

  it.each([
    // 空值不带，服务端补默认值；文本去首尾空白，密码原样。
    [{ server: ' a.com ', port: '1080', username: '', password: ' p ', detour: '' }, { server: 'a.com', port: 1080, password: ' p ' }],
    // 数字框里不是数字的照样交出去，让服务端说清楚哪里不对。
    [{ server: 'a.com', port: 'abc' }, { server: 'a.com', port: NaN }],
  ])('toInput %j', (values, want) => {
    expect(toInput({ tag: ' up ', type: 'socks', values }, socks)).toEqual({ tag: 'up', type: 'socks', options: want })
  })

  it('只带这种类型的字段', () => {
    expect(toInput({ tag: 'g', type: 'selector', values: { members: ['a'], server: 'x' } }, selector).options).toEqual({ members: ['a'] })
  })

  it('换类型保留通用字段，下拉不在新选项里就回到缺省', () => {
    const d = { tag: 't', type: 'socks' as const, values: { server: 'a.com', port: '1', password: 'p', username: 'u', detour: 'x' } }
    expect(switchType(d, ss).values).toEqual({ server: 'a.com', port: '1', method: '2022-blake3-aes-128-gcm', password: 'p' })
    const g = { tag: 'g', type: 'selector' as const, values: { members: ['a', 'b'], default: 'b' } }
    expect(switchType(g, urltest).values).toEqual({ members: ['a', 'b'], interval: '' })
    const bad = { tag: 's', type: 'shadowsocks' as const, values: { method: 'rc4' } }
    expect(switchType(bad, ss).values.method).toBe('2022-blake3-aes-128-gcm')
  })

  it('必填项', () => {
    expect(missingRequired(emptyDraft(socks), socks)).toEqual(['服务器', '端口'])
    // 下拉有缺省值，不算没填；密码是必填。
    expect(missingRequired({ tag: 's', type: 'shadowsocks', values: { server: 'a', port: '1', method: '', password: '' } }, ss)).toEqual(['密码'])
    expect(missingRequired(emptyDraft(selector), selector)).toEqual(['成员'])
  })
})

describe('WireGuard 的列表与只写字段', () => {
  const o = ob(1, 'wg', 'wireguard', { server: 'a.com', address: ['10.0.0.2/32', 'fd00::2/128'], public_key: 'pub', allowed_ips: ['0.0.0.0/0'] })

  it('列表读成逗号隔开的文本、交回时拆开；私钥读不到，留空不带', () => {
    const d = fromOutbound(o, wireguard)
    expect(d.values).toEqual({ server: 'a.com', address: '10.0.0.2/32, fd00::2/128', private_key: '', allowed_ips: '0.0.0.0/0' })
    expect(toInput(d, wireguard).options).toEqual({ server: 'a.com', address: ['10.0.0.2/32', 'fd00::2/128'], allowed_ips: ['0.0.0.0/0'] })
    d.values.address = ' 10.0.0.3/32,fd00::3/128\n'
    d.values.private_key = ' new-key '
    expect(toInput(d, wireguard).options).toMatchObject({ address: ['10.0.0.3/32', 'fd00::3/128'], private_key: 'new-key' })
  })

  it('编辑同一类型时私钥已设置，不算没填；新建或换成 WireGuard 时要填', () => {
    const d = fromOutbound(o, wireguard)
    expect(secretsKept(d, o)).toBe(true)
    expect(missingRequired(d, wireguard, secretsKept(d, o))).toEqual([])
    expect(missingRequired(emptyDraft(wireguard), wireguard, secretsKept(emptyDraft(wireguard), null))).toEqual(['对端地址', '本端地址', '私钥'])
    const fromSocks = switchType(fromOutbound(ob(2, 'up', 'socks', { server: 'a.com', port: 1 }), socks), wireguard)
    expect(secretsKept(fromSocks, { type: 'socks' })).toBe(false)
    expect(missingRequired(fromSocks, wireguard, false)).toEqual(['本端地址', '私钥'])
  })
})

describe('引用', () => {
  const list = [
    ob(1, 'up', 'socks', { server: 'a.com', port: 1 }),
    ob(2, 'chain', 'socks', { server: 'b.com', port: 1, detour: 'up' }),
    ob(3, 'g', 'selector', { members: ['chain', 'direct'] }),
  ]

  it('候选不含正在编辑的出站，含内置的 direct', () => {
    expect(refCandidates(socks.fields[4], emptyDraft(socks), list, ['direct'], 2)).toEqual(['direct', 'up', 'g'])
    expect(refCandidates(selector.fields[0], emptyDraft(selector), list, ['direct'], null)).toEqual(['direct', 'up', 'chain', 'g'])
  })

  it('缺省选中只能是已选的成员', () => {
    const d = { tag: 'x', type: 'selector' as const, values: { members: ['up', 'direct'] } }
    expect(refCandidates(selector.fields[1], d, list, ['direct'], null)).toEqual(['up', 'direct'])
  })

  const refs: OutboundRefs = {
    outbounds: list,
    rules: [
      { name: 'ai', enabled: true, action: 'route', outbound: 'g' },
      { name: '', enabled: false, action: 'route', outbound: 'up' },
      { name: 'ads', enabled: true, action: 'reject', outbound: undefined },
    ],
    final: 'direct',
    dnsServers: [{ tag: 'cf', options: { server: '1.1.1.1', detour: 'up' } }],
  }

  it.each([
    ['up', ['出站 chain 的前置出站', '第 2 条路由规则（已停用）', 'DNS 服务器 cf 的经由出站']],
    ['chain', ['分组 g 的成员']],
    ['direct', ['分组 g 的成员', '兜底出站']],
    ['g', ['第 1 条路由规则「ai」']],
    ['nobody', []],
  ])('谁引用 %s', (tag, want) => {
    expect(outboundUsedBy(tag, refs)).toEqual(want)
  })

  it('in English', () => {
    setLocale('en')
    try {
      expect(outboundUsedBy('up', refs)).toEqual(['detour of outbound chain', 'route rule 2 (disabled)', 'via outbound of DNS server cf'])
      expect(outboundUsedBy('g', refs)).toEqual(['route rule 1 "ai"'])
      expect(outboundAddress(ob(1, 'g', 'selector', { members: ['a', 'direct'] }))).toBe('members a, direct')
    } finally {
      setLocale('zh-CN')
    }
  })
})

describe('列表的行', () => {
  it.each([
    [ob(1, 'up', 'socks', { server: 'a.com', port: 1080, detour: 'x' }), 'a.com:1080 · 经 x'],
    [ob(1, 'v6', 'socks', { server: '2001:db8::1', port: 1 }), '[2001:db8::1]:1'],
    [ob(1, 'g', 'selector', { members: ['a', 'direct'] }), '成员 a、direct'],
    [ob(1, 'd', 'direct', { inet4_bind_address: '10.0.0.2' }), '出口 10.0.0.2'],
    [ob(1, 'plain', 'direct', {}), ''],
  ])('地址一栏 %#', (o, want) => {
    expect(outboundAddress(o)).toBe(want)
  })

  it('内置的在前、锁住（没有对象），自建的带类型名与地址，被谁引用交给调用方算', () => {
    const list = [ob(1, 'up', 'socks', { server: 'a.com', port: 1080 }), ob(2, 'g', 'selector', { members: ['up'] }), ob(3, 'raw', 'direct', {})]
    const rows = outboundRows(['direct'], list, types, (tag) => (tag === 'up' ? ['分组 g 的成员'] : []))
    expect(rows.map((r) => r.key)).toEqual(['builtin-direct', '1', '2', '3'])
    expect(rows[0]).toEqual({ key: 'builtin-direct', tag: 'direct', typeName: '内置', address: '直连，不能修改或删除', usedBy: [] })
    expect(rows[1]).toEqual({ key: '1', tag: 'up', typeName: 'SOCKS5', address: 'a.com:1080', usedBy: ['分组 g 的成员'], item: list[0] })
    expect(rows[2]).toMatchObject({ typeName: '手动选择', address: '成员 up', usedBy: [] })
    // 类型不在定义里（定义没取到或将来新增）时退回类型 id；没有地址是空串
    expect(rows[3]).toMatchObject({ typeName: 'direct', address: '' })
  })
})
