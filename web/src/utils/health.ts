import type { HealthReport, InboundHealth, PortState } from '../api/health'
import { t } from '../i18n'
import { backendText } from './backendText'

/** 状态 chip 的文字与颜色（语义色名，由 StatusTag 经 utils/tone.ts 映射成颜色）。 */
export function stateChip(s: PortState): { text: string; color: string } {
  switch (s) {
    case 'ok':
      return { text: t('health.states.ok'), color: 'success' }
    case 'not_listening':
    case 'occupied_by_other':
      return { text: t(`health.states.${s}`), color: 'error' }
    default:
      return { text: t('health.states.unknown'), color: 'default' }
  }
}

/** 不是 ok 时的原因。后端写的是中文，别的语言按状态取译文（locales/<语言>/backend.ts 的 health.*）。 */
export const healthDetail = (i: Pick<InboundHealth, 'state' | 'detail'>): string => i.detail && backendText(`health.${i.state}`, i.detail)

/** 确实有问题（没监听、被占用）；无法检测不算，没有检查结果（undefined）也不算。 */
export const isProblem = (i: Pick<InboundHealth, 'state'> | undefined): boolean => i?.state === 'not_listening' || i?.state === 'occupied_by_other'

/** 确实有问题的入站。 */
export function problems(report: HealthReport | null): InboundHealth[] {
  return (report?.inbounds ?? []).filter(isProblem)
}

/** 按入站 id 取检查结果，页面逐行显示用。 */
export function healthById(report: HealthReport | null): ReadonlyMap<number, InboundHealth> {
  return new Map((report?.inbounds ?? []).map((i) => [i.inbound_id, i]))
}

/** 此刻没有检查结果的说明。 */
export function reasonText(reason: HealthReport['reason']): string {
  switch (reason) {
    case 'pending':
    case 'not_installed':
    case 'not_running':
    case 'starting':
      return t(`health.reasons.${reason}`)
    default:
      return ''
  }
}

/** 顶部汇总的一句话：几个入站、几个有问题、几个没法判断。 */
export function summaryText(report: HealthReport): string {
  const total = report.inbounds.length
  if (total === 0) return t('health.none')
  const bad = problems(report).length
  const unknown = report.inbounds.filter((i) => i.state === 'unknown').length
  if (bad > 0) return t('health.bad', { total, bad })
  if (unknown > 0) return t('health.someUnknown', { ok: total - unknown, unknown })
  return t('health.allOk', { total })
}

/**
 * 从另一台机器验证外部可达性的命令。TCP 用 nc -zv；UDP 没有握手，nc -zuv 只能发现被明确拒绝的情况
 * （端口被防火墙静默丢弃时仍显示成功），所以页面另有说明，以真实客户端连通为准。host 为空时用占位。
 */
export function externalCheckCommand(host: string, i: Pick<InboundHealth, 'network' | 'port'>): string {
  return `nc -z${i.network === 'udp' ? 'u' : ''}v ${host || t('health.hostPlaceholder')} ${i.port}`
}
