import { describe, expect, it } from 'vitest'
import { filterTagRows, usageText, type TagRow } from './routing'

describe('usageText', () => {
  it.each([
    [['兜底出站'], '用于：兜底出站'],
    [['第 1 条路由规则', '兜底出站'], '用于：第 1 条路由规则、兜底出站'],
    [[], '没有被引用'],
  ])('%j', (list, want) => {
    expect(usageText(list, '没有被引用')).toBe(want)
  })
})

describe('filterTagRows', () => {
  const rows: TagRow[] = [
    { key: 'builtin-direct', tag: 'direct', typeName: '内置', address: '直连，不能修改或删除', usedBy: [] },
    { key: '1', tag: 'hk-warp', typeName: 'WireGuard', address: 'engage.cloudflareclient.com:2408', usedBy: [] },
    { key: '2', tag: 'office', typeName: 'SOCKS5', address: '10.0.0.2:1080 · 经 hk-warp', usedBy: ['兜底出站'] },
  ]
  const tags = (query: string) => filterTagRows(rows, query).map((r) => r.tag)

  it.each([
    ['empty query keeps everything', '', ['direct', 'hk-warp', 'office']],
    ['whitespace only keeps everything', '  \t', ['direct', 'hk-warp', 'office']],
    ['tag', 'direct', ['direct']],
    ['case-insensitive', 'HK', ['hk-warp', 'office']],
    ['type name', 'socks', ['office']],
    ['address host', 'cloudflare', ['hk-warp']],
    ['address port', '2408', ['hk-warp']],
    ['address text, including the chained outbound', '经 hk', ['office']],
    ['built-in note', '不能修改', ['direct']],
    ['surrounding spaces are ignored', ' socks ', ['office']],
    ['no match', 'zzz', []],
  ])('%s', (_name, query, want) => {
    expect(tags(query)).toEqual(want)
  })

  it('keeps the original order and does not touch the input', () => {
    const before = [...rows]
    expect(tags('e')).toEqual(['direct', 'hk-warp', 'office'])
    expect(rows).toEqual(before)
  })
})
