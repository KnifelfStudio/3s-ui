import { describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import type { Connection, ConnectionsReport } from '../api/connections'
import {
  ageSeconds,
  connDetails,
  connFilterOptions,
  countNetworks,
  emptyConnFilter,
  emptyConnSeries,
  filterConnections,
  isFiltering,
  parseConnQuery,
  pushConnections,
  sourceText,
  summarizeByUser,
  summaryDetails,
  userLabel,
  type ConnFilter,
} from './connections'

function conn(over: Partial<Connection>): Connection {
  return {
    id: 'x',
    network: 'tcp',
    inbound_id: 1,
    user_id: 1,
    source_ip: '203.0.113.5',
    source_port: 5000,
    destination: 'example.com:443',
    outbound: 'direct',
    start: '2026-11-22T12:00:00Z',
    up_bytes: 0,
    down_bytes: 0,
    ...over,
  }
}

describe('summarizeByUser', () => {
  it('按用户合计，连接多的在前，认不出的排最后', () => {
    const got = summarizeByUser([
      conn({ user_id: 0, source_ip: '198.51.100.1' }),
      conn({ user_id: 2, up_bytes: 1, down_bytes: 10 }),
      conn({ user_id: 1 }),
      conn({ user_id: 2, up_bytes: 2, down_bytes: 20, source_ip: '2001:db8::1' }),
      conn({ user_id: 2, source_ip: '203.0.113.5' }),
      conn({ user_id: 0 }),
      conn({ user_id: 0 }),
    ])
    expect(got).toEqual([
      { userId: 2, count: 3, sources: ['203.0.113.5', '2001:db8::1'], up: 3, down: 30 },
      { userId: 1, count: 1, sources: ['203.0.113.5'], up: 0, down: 0 },
      { userId: 0, count: 3, sources: ['198.51.100.1', '203.0.113.5'], up: 0, down: 0 },
    ])
  })
  it('一样多时按用户 id', () => {
    expect(summarizeByUser([conn({ user_id: 5 }), conn({ user_id: 3 })]).map((s) => s.userId)).toEqual([3, 5])
  })
  it('没有连接', () => {
    expect(summarizeByUser([])).toEqual([])
  })
})

describe('ageSeconds', () => {
  it.each([
    ['2026-11-22T12:05:30Z', '2026-11-22T12:00:00Z', 330],
    // 时区写法不同也是同一时刻
    ['2026-11-22T20:00:10+08:00', '2026-11-22T12:00:00Z', 10],
    // 服务端的时钟与开始时间来自同一台机器，不该倒退；万一倒退也不显示负数
    ['2026-11-22T11:59:00Z', '2026-11-22T12:00:00Z', 0],
  ])('now %s start %s → %d', (now, start, want) => {
    expect(ageSeconds(now, start)).toBe(want)
  })
})

describe('userLabel', () => {
  const names = new Map([[1, 'alice']])
  it.each([
    [1, 'alice'],
    [0, '未识别'],
    [9, '#9'],
  ])('%d → %s', (id, want) => {
    expect(userLabel(id, names)).toBe(want)
  })
})

describe('sourceText', () => {
  it.each([
    ['203.0.113.5', 5000, '203.0.113.5:5000'],
    ['2001:db8::1', 443, '[2001:db8::1]:443'],
  ])('%s %d', (ip, port, want) => {
    expect(sourceText({ source_ip: ip, source_port: port })).toBe(want)
  })
})

describe('connDetails', () => {
  it('来源、入站、协议、出站、时长与流量', () => {
    const c = conn({ inbound_id: 3, network: 'udp', outbound: 'warp', up_bytes: 1024, down_bytes: 2048 })
    expect(connDetails(c, '2026-11-22T12:05:12Z', new Map([[3, 'hy2']]))).toBe('来自 203.0.113.5:5000 · hy2 · UDP · 经 warp · 5 分 12 秒 · ↑ 1 KB ↓ 2 KB')
  })
  it('入站名找不到时用 id', () => {
    expect(connDetails(conn({ inbound_id: 7 }), '2026-11-22T12:00:00Z', new Map())).toContain('入站 #7')
  })
})

describe('summaryDetails', () => {
  it('列出来源 IP', () => {
    expect(summaryDetails({ userId: 1, count: 2, sources: ['a', 'b'], up: 0, down: 1024 })).toBe('2 条连接 · 来自 a、b · ↑ 0 B ↓ 1 KB')
  })
  it('超过三个只列前三个', () => {
    expect(summaryDetails({ userId: 1, count: 4, sources: ['a', 'b', 'c', 'd'], up: 0, down: 0 })).toContain('来自 a、b、c 等 4 个 IP')
  })
})

describe('英文', () => {
  it('说明与汇总', () => {
    setLocale('en')
    try {
      const c = conn({ inbound_id: 7, network: 'udp', outbound: 'warp', up_bytes: 1024, down_bytes: 2048 })
      expect(connDetails(c, '2026-11-22T12:05:12Z', new Map())).toBe('from 203.0.113.5:5000 · inbound #7 · UDP · via warp · 5m 12s · ↑ 1 KB ↓ 2 KB')
      expect(userLabel(0, new Map())).toBe('Unknown')
      expect(summaryDetails({ userId: 1, count: 1, sources: ['a'], up: 0, down: 0 })).toBe('1 connection · from a · ↑ 0 B ↓ 0 B')
      expect(summaryDetails({ userId: 1, count: 4, sources: ['a', 'b', 'c', 'd'], up: 0, down: 0 })).toContain('from a, b, c and 4 IPs in total')
    } finally {
      setLocale('zh-CN')
    }
  })
})

describe('countNetworks', () => {
  it.each([
    ['没有连接', [], { tcp: 0, udp: 0 }],
    ['TCP 与 UDP 分开数', [conn({}), conn({ network: 'udp' }), conn({}), conn({ network: 'UDP' })], { tcp: 2, udp: 2 }],
    ['别的协议不计入', [conn({ network: 'icmp' }), conn({})], { tcp: 1, udp: 0 }],
  ])('%s', (_name, conns, want) => {
    expect(countNetworks(conns)).toEqual(want)
  })
})

describe('pushConnections', () => {
  const report = (over: Partial<ConnectionsReport>): ConnectionsReport => ({ available: true, reason: '', now: '', connections: [], ...over })

  it('可用时 TCP 与 UDP 各加一个点（0 条也是真实的 0）', () => {
    expect(pushConnections(emptyConnSeries(), report({}))).toEqual({ tcp: [0], udp: [0] })
    expect(pushConnections({ tcp: [1], udp: [2] }, report({ connections: [conn({}), conn({ network: 'udp' })] }))).toEqual({ tcp: [1, 1], udp: [2, 1] })
  })

  it.each(['unsupported', 'not_running'] as const)('核心不可用（%s）时不入曲线，不把"未知"画成 0', (reason) => {
    const before = { tcp: [3], udp: [4] }
    expect(pushConnections(before, report({ available: false, reason }))).toEqual(before)
  })
})

describe('parseConnQuery', () => {
  it.each([
    ['', []],
    ['   ', []],
    ['Google', [{ field: null, value: 'google', negate: false }]],
    ['user:alice dest:youtube', [{ field: 'user', value: 'alice', negate: false }, { field: 'dest', value: 'youtube', negate: false }]],
    // 别名与大小写
    ['IP:1.2.3 Out:warp net:UDP', [{ field: 'source', value: '1.2.3', negate: false }, { field: 'outbound', value: 'warp', negate: false }, { field: 'network', value: 'udp', negate: false }]],
    ['-out:direct -ads', [{ field: 'outbound', value: 'direct', negate: true }, { field: null, value: 'ads', negate: true }]],
    // 引号里可以有空格；缺右引号到末尾
    ['user:"bob smith" "a b', [{ field: 'user', value: 'bob smith', negate: false }, { field: null, value: 'a b', negate: false }]],
    // 认不出的字段名整段按文字找：IPv6 与带端口的主机名里本来就有冒号
    ['fe:80::1 localhost:443', [{ field: null, value: 'fe:80::1', negate: false }, { field: null, value: 'localhost:443', negate: false }]],
    ['-foo:bar', [{ field: null, value: 'foo:bar', negate: true }]],
    // 还没写完的条件忽略
    ['user: - dest:""', []],
  ])('%j', (q, want) => {
    expect(parseConnQuery(q)).toEqual(want)
  })
})

describe('filterConnections', () => {
  const names = { users: new Map([[1, 'alice'], [2, 'bob']]), inbounds: new Map([[1, 'vless-reality'], [2, 'hy2']]) }
  const conns = [
    conn({ id: 'a', user_id: 1, destination: 'www.google.com:443', outbound: 'direct' }),
    conn({ id: 'b', user_id: 2, inbound_id: 2, network: 'udp', source_ip: '2001:db8::1', destination: 'youtube.com:443', outbound: 'warp' }),
    conn({ id: 'c', user_id: 0, source_ip: '198.51.100.7', destination: '1.1.1.1:53', outbound: 'direct' }),
    conn({ id: 'd', user_id: 9, inbound_id: 3, destination: 'api.google.com:443', outbound: 'warp' }),
  ]
  const ids = (f: Partial<ConnFilter>) => filterConnections(conns, { ...emptyConnFilter(), ...f }, names).map((c) => c.id)

  it.each<[string, Partial<ConnFilter>, string[]]>([
    ['不筛', {}, ['a', 'b', 'c', 'd']],
    ['文字在全部字段里找、不分大小写', { query: 'GOOGLE' }, ['a', 'd']],
    ['按用户名', { query: 'user:bob' }, ['b']],
    ['认不出的用户按显示的「未识别」找', { query: 'user:未识别' }, ['c']],
    ['名字找不到的按 #id 找', { query: 'u:#9' }, ['d']],
    ['来源带端口、IPv6 带方括号', { query: 'ip:[2001:db8::1]:5000' }, ['b']],
    ['入站按名称，找不到名字的按「入站 #id」', { query: 'in:#3' }, ['d']],
    ['多个条件同时满足', { query: 'google out:warp' }, ['d']],
    ['排除', { query: '-out:direct' }, ['b', 'd']],
    ['没写完的条件不筛空表格', { query: 'dest:' }, ['a', 'b', 'c', 'd']],
    ['下拉框：入站', { inboundId: 2 }, ['b']],
    ['下拉框：协议不分大小写', { network: 'UDP' }, ['b']],
    ['下拉框：出站', { outbound: 'direct' }, ['a', 'c']],
    ['下拉框与搜索同时生效', { outbound: 'warp', query: 'youtube' }, ['b']],
    ['都不符合', { query: 'netflix' }, []],
  ])('%s', (_name, f, want) => {
    expect(ids(f)).toEqual(want)
  })
})

describe('isFiltering', () => {
  it.each<[Partial<ConnFilter>, boolean]>([
    [{}, false],
    [{ query: '  ' }, false],
    [{ query: 'user:' }, false],
    [{ query: 'a' }, true],
    [{ inboundId: 1 }, true],
    [{ network: 'tcp' }, true],
    [{ outbound: 'direct' }, true],
  ])('%j → %s', (f, want) => {
    expect(isFiltering({ ...emptyConnFilter(), ...f })).toBe(want)
  })
})

describe('connFilterOptions', () => {
  const names = new Map([[1, 'zeta'], [2, 'alpha']])
  it('只列出现过的值并排序，已选但已没有连接的值也留着', () => {
    const conns = [conn({ inbound_id: 1, network: 'TCP', outbound: 'warp' }), conn({ inbound_id: 2, network: 'udp', outbound: 'direct' }), conn({ inbound_id: 2 })]
    expect(connFilterOptions(conns, emptyConnFilter(), names)).toEqual({ inboundIds: [2, 1], networks: ['tcp', 'udp'], outbounds: ['direct', 'warp'] })
    expect(connFilterOptions([], { query: '', inboundId: 5, network: 'udp', outbound: 'out-10' }, names)).toEqual({ inboundIds: [5], networks: ['udp'], outbounds: ['out-10'] })
  })
})
