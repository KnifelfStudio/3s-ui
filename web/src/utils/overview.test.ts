import { describe, expect, it } from 'vitest'
import { parseOpen } from './overview'

describe('parseOpen', () => {
  it.each([
    ['logs', 'logs'],
    ['backup', 'backup'],
    ['versions', 'versions'],
    ['update', 'update'],
    ['unknown', null],
    ['LOGS', null],
    ['', null],
    [undefined, null],
    [null, null],
    [['logs'], null], // ?open=logs&open=backup 之类重复的参数
    [['logs', 'backup'], null],
  ])('%j -> %j', (query, want) => {
    expect(parseOpen(query)).toBe(want)
  })
})
