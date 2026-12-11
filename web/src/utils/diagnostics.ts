import type { DiagFinding, DiagStatus, DiagSubject } from '../api/diagnostics'

// 从差到好。跳过排在通过之后：一组里只要有查过且通过的，就不该显示成"没查"。
const RANK: DiagStatus[] = ['fail', 'warn', 'ok', 'skip']

export const worstStatus = (findings: DiagFinding[]): DiagStatus =>
  RANK.find((status) => findings.some((f) => f.status === status)) ?? 'skip'

/** 有问题的对象排前面，同一状态保持原顺序。 */
export const sortSubjects = (subjects: DiagSubject[]): DiagSubject[] =>
  [...subjects].sort((a, b) => RANK.indexOf(worstStatus(a.findings)) - RANK.indexOf(worstStatus(b.findings)))
