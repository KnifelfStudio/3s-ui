import { describe, expect, it } from 'vitest'
import type { DiagFinding, DiagStatus, DiagSubject } from '../api/diagnostics'
import { sortSubjects, worstStatus } from './diagnostics'

const of = (...statuses: DiagStatus[]): DiagFinding[] => statuses.map((status) => ({ check: 'dns', status, code: 'x', params: {}, link: null }))

describe('worstStatus', () => {
  it('ranks fail > warn > ok > skip', () => {
    expect(worstStatus(of('ok', 'fail', 'warn'))).toBe('fail')
    expect(worstStatus(of('skip', 'warn', 'ok'))).toBe('warn')
    expect(worstStatus(of('skip', 'ok'))).toBe('ok')
    expect(worstStatus(of('skip'))).toBe('skip')
    expect(worstStatus([])).toBe('skip')
  })
})

describe('sortSubjects', () => {
  it('puts the worst first and keeps the order within a status', () => {
    const subject = (id: number, status: DiagStatus): DiagSubject => ({ kind: 'inbound', id, name: '', findings: of(status) })
    const list = [subject(1, 'ok'), subject(2, 'fail'), subject(3, 'skip'), subject(4, 'fail')]
    expect(sortSubjects(list).map((s) => s.id)).toEqual([2, 4, 1, 3])
    expect(list.map((s) => s.id)).toEqual([1, 2, 3, 4])
  })
})
