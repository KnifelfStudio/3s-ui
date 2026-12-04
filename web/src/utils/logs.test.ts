// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { LogEntry } from '../api/logs'
import { appendCapped, createSSEParser, formatLogTime, logText, nearBottom, retryDelay, streamErrorText, type LogLine } from './logs'

describe('createSSEParser', () => {
  it('parses complete events and ignores comments', () => {
    const p = createSSEParser()
    expect(p.push('id: a-1\ndata: {"x":1}\n\n: ping\n\nevent: missed\ndata: {"count":3}\n\n')).toEqual([
      { id: 'a-1', event: '', data: '{"x":1}' },
      { id: undefined, event: 'missed', data: '{"count":3}' },
    ])
  })

  it('keeps partial events across chunks, including a split line ending', () => {
    const p = createSSEParser()
    expect(p.push('id: a-2\nda')).toEqual([])
    expect(p.push('ta: hello\r')).toEqual([])
    expect(p.push('\n\r\n')).toEqual([{ id: 'a-2', event: '', data: 'hello' }])
  })

  it('emits id-only events (filtered lines) and joins multi-line data', () => {
    const p = createSSEParser()
    expect(p.push('id: a-9\n\ndata: one\ndata: two\n\n')).toEqual([
      { id: 'a-9', event: '', data: '' },
      { id: undefined, event: '', data: 'one\ntwo' },
    ])
  })

  it('treats "field:value" without a space and a bare field name', () => {
    const p = createSSEParser()
    expect(p.push('data:x\ndata\n\n')).toEqual([{ id: undefined, event: '', data: 'x\n' }])
  })

  it('does not emit blank events for heartbeats only', () => {
    expect(createSSEParser().push(': ping\n\n: ping\n\n')).toEqual([])
  })
})

describe('appendCapped', () => {
  it.each([
    [[1, 2], [3], 5, [1, 2, 3]],
    [[1, 2, 3], [4, 5], 3, [3, 4, 5]],
    [[], [1, 2, 3, 4], 2, [3, 4]],
    [[1], [], 1, [1]],
  ])('%j + %j cap %i', (list, items, cap, want) => {
    expect(appendCapped(list, items, cap)).toEqual(want)
  })

  it('does not mutate the original list', () => {
    const list = [1, 2]
    appendCapped(list, [3], 2)
    expect(list).toEqual([1, 2])
  })
})

describe('retryDelay', () => {
  it.each([
    [0, 1000],
    [1, 2000],
    [3, 8000],
    [4, 16000],
    [5, 30000],
    [20, 30000],
    [-1, 1000],
  ])('attempt %i → %i ms', (attempt, ms) => {
    expect(retryDelay(attempt)).toBe(ms)
  })
})

describe('nearBottom', () => {
  it.each([
    [900, 1000, 100, true],
    [880, 1000, 100, true],
    [870, 1000, 100, false],
    [0, 100, 100, true], // 内容不满一屏
    [0, 1000, 100, false],
  ])('scrollTop %i height %i client %i', (top, height, client, want) => {
    expect(nearBottom(top, height, client)).toBe(want)
  })
})

describe('logText', () => {
  const entry = (level: LogEntry['level'], text: string): LogEntry => ({
    id: 'x-1',
    seq: 1,
    time: new Date(2026, 0, 2, 3, 4, 5, 67).toISOString(),
    level,
    text,
  })
  it('formats lines and notices', () => {
    const lines: LogLine[] = [
      { key: 'a', entry: entry('info', 'started') },
      { key: 'b', missed: 12 },
      { key: 'c', entry: entry('error', 'boom <b>') },
    ]
    expect(logText(lines)).toBe('03:04:05.067 INFO  started\n-- 跳过了 12 行 --\n03:04:05.067 ERROR boom <b>')
  })
  it('formats the time in local time with milliseconds', () => {
    expect(formatLogTime(new Date(2026, 0, 1, 23, 59, 9, 5).toISOString())).toBe('23:59:09.005')
  })
})

describe('streamErrorText', () => {
  it.each([
    [new ApiError(429, 'too_many_streams', ''), '同时打开的日志页太多了，关掉其他标签页里的日志页后会自动重连'],
    [new ApiError(0, 'network', ''), '与面板的连接断开了，正在重连'],
    [new ApiError(503, 'unavailable', ''), '日志流出错（503 unavailable），正在重连'],
    [new TypeError('aborted'), '与面板的连接断开了，正在重连'],
  ])('%s', (err, want) => {
    expect(streamErrorText(err)).toBe(want)
  })
})
