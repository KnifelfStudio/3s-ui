import type { PanelLink } from '../utils/panelLinks'
import { request } from './client'

export type DiagStatus = 'ok' | 'warn' | 'fail' | 'skip'

export interface DiagFinding {
  check: 'dns' | 'cert' | 'cdn' | 'listen' | 'connect' | 'https'
  status: DiagStatus
  /** 原因码，文案在 locales 的 diag.codes.<code>。 */
  code: string
  params: Record<string, string>
  link: PanelLink | null
}

export interface DiagSubject {
  kind: 'panel' | 'inbound'
  /** 入站 id；面板是 0。 */
  id: number
  name: string
  findings: DiagFinding[]
}

export interface DiagReport {
  ran_at: string
  subjects: DiagSubject[]
}

/** 运行一次体检（最长约 45 秒）。 */
export const runDiagnostics = () => request<DiagReport>('POST', 'diagnostics', {})
