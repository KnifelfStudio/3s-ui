import { describe, expect, it } from 'vitest'
import type { HealthReport, InboundHealth } from '../api/health'
import { setLocale } from '../i18n'
import { externalCheckCommand, healthById, healthDetail, problems, reasonText, stateChip, summaryText } from './health'

function inb(id: number, state: InboundHealth['state'], over: Partial<InboundHealth> = {}): InboundHealth {
  return { inbound_id: id, name: `in${id}`, protocol: 'vless', port: 8000 + id, network: 'tcp', state, detail: '', ...over }
}
function report(...inbounds: InboundHealth[]): HealthReport {
  return { available: true, reason: '', checked_at: '2026-11-22T12:00:00Z', inbounds }
}

describe('stateChip', () => {
  it.each([
    ['ok', '端口正常', 'success'],
    ['not_listening', '未监听', 'error'],
    ['occupied_by_other', '端口被占用', 'error'],
    ['unknown', '无法检测', 'default'],
  ] as const)('%s', (s, text, color) => {
    expect(stateChip(s)).toEqual({ text, color })
  })
})

describe('problems / healthById', () => {
  const r = report(inb(1, 'ok'), inb(2, 'not_listening'), inb(3, 'unknown'), inb(4, 'occupied_by_other'))
  it('只有没监听与被占用算问题，无法检测不算', () => {
    expect(problems(r).map((i) => i.inbound_id)).toEqual([2, 4])
    expect(problems(null)).toEqual([])
  })
  it('按入站 id 索引', () => {
    expect(healthById(r).get(3)?.state).toBe('unknown')
    expect(healthById(null).size).toBe(0)
  })
})

describe('summaryText', () => {
  it.each([
    [report(), '没有需要检查的入站。'],
    [report(inb(1, 'ok'), inb(2, 'ok')), '2 个入站端口都在监听。'],
    [report(inb(1, 'ok'), inb(2, 'not_listening')), '2 个入站中有 1 个端口没有被 sing-box 监听。'],
    [report(inb(1, 'ok'), inb(2, 'unknown')), '1 个入站端口正常，1 个无法检测。'],
    [report(inb(1, 'unknown'), inb(2, 'occupied_by_other')), '2 个入站中有 1 个端口没有被 sing-box 监听。'],
  ])('%#', (r, want) => {
    expect(summaryText(r)).toBe(want)
  })
})

describe('reasonText', () => {
  it('每个原因都有说明，没有原因没有说明', () => {
    for (const r of ['pending', 'not_installed', 'not_running', 'starting'] as const) expect(reasonText(r)).not.toBe('')
    expect(reasonText('')).toBe('')
  })
})

describe('externalCheckCommand', () => {
  it.each([
    ['vpn.example.com', { network: 'tcp', port: 8443 }, 'nc -zv vpn.example.com 8443'],
    ['vpn.example.com', { network: 'udp', port: 8444 }, 'nc -zuv vpn.example.com 8444'],
    ['', { network: 'tcp', port: 8443 }, 'nc -zv <节点地址> 8443'],
  ] as const)('%s %j', (host, i, want) => {
    expect(externalCheckCommand(host, i)).toBe(want)
  })
})

describe('healthDetail', () => {
  // 原因是后端写的中文：中文界面原样显示，英文界面按状态换成译文。
  it('translates the backend reason by state', () => {
    const taken = inb(1, 'occupied_by_other', { detail: 'TCP 端口 8001 被别的程序占着' })
    expect(healthDetail(taken)).toBe(taken.detail)
    setLocale('en')
    for (const state of ['not_listening', 'occupied_by_other', 'unknown'] as const) {
      expect(healthDetail(inb(1, state, { detail: '中文原因' }))).toMatch(/^[\x20-\x7e]+$/)
    }
    expect(healthDetail(inb(1, 'ok'))).toBe('')
    setLocale('zh-CN')
  })
})
