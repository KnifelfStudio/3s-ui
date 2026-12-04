import { t, tOr } from '../i18n'
import { reasonText } from '../utils/panelUpdate'
import { ApiError } from './client'

/**
 * 把错误转成给用户看的文案（按当前语言）。后端的 message 是英文、面向开发者，界面按 code 取 errors.<code>；
 * 原话是关键信息的那些（配置被拒的原因、通道的报错……）由文案里的 {message} 带上。
 */
export function errorText(err: unknown): string {
  if (!(err instanceof ApiError)) return t('apiError.unknown')
  switch (err.code) {
    case 'rate_limited': {
      const minutes = Math.max(1, Math.ceil((err.retryAfter ?? 60) / 60))
      return t('errors.rate_limited', { minutes }, minutes)
    }
    case 'invalid_input': {
      // 出站之间（前置出站、分组成员）或 DNS 服务器之间（域名解析）成环：原话末尾就是环本身（a -> b -> a）。
      const loop = /loop: (.+)$/.exec(err.message)
      if (loop) return t('apiError.loop', { loop: loop[1] })
      break
    }
    case 'conflict':
      return conflictText(err.message)
    case 'panel_update_unsupported':
      return t('errors.panel_update_unsupported', { reason: reasonText(err.message) })
  }
  return tOr(`errors.${err.code}`, t('apiError.requestFailed', { status: err.status, code: err.code }), { message: err.message })
}

/**
 * 409 的说明。message 是英文原话，里面有冲突的名称或端口，信息量够，直接带上；
 * 出站与 DNS 服务器（route 包）的两种常见冲突单独说清楚：标签重名，以及还被引用着不能删、不能改名（原话里列出了引用者）。
 */
function conflictText(message: string): string {
  const taken = /^an? (?:outbound|DNS server) tagged "(.+)" already exists$/.exec(message)
  if (taken) return t('apiError.tagTaken', { tag: taken[1] })
  const used = /^(?:outbound|DNS server) "(.+)" is used by (.+); remove those references first$/.exec(message)
  if (used) return t('apiError.inUse', { name: used[1], refs: used[2] })
  return t('errors.conflict', { message })
}
