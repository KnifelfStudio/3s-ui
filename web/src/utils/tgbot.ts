import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import type { TgBot } from '../api/tgbot'
import { t } from '../i18n'

/** 卡片的表单：开关与白名单（升序、去重）。 */
export interface TgBotForm {
  enabled: boolean
  ids: number[]
}

export const formFrom = (s: TgBot): TgBotForm => ({ enabled: s.enabled, ids: [...s.allowed_chat_ids] })

/**
 * 解析输入的 Chat ID。只收正整数（私聊的 chat id 就是对方的用户 id；群组、频道是负数，不支持），
 * 不超过 JS 的最大安全整数（与后端一致，再大就会被改写成别的数）。error 是给人看的文字，空串表示没问题。
 */
export function parseChatId(text: string): { id: number; error: string } {
  const v = text.trim()
  if (!v) return { id: 0, error: '' }
  if (v.startsWith('-')) return { id: 0, error: t('tgbot.negativeId') }
  if (!/^\d{1,16}$/.test(v)) return { id: 0, error: t('tgbot.notNumber') }
  const id = Number(v)
  if (id < 1 || !Number.isSafeInteger(id)) return { id: 0, error: t('tgbot.invalidId') }
  return { id, error: '' }
}

/** 加进白名单：去重并保持升序。 */
export const addId = (ids: number[], id: number) => (ids.includes(id) ? ids : [...ids, id].sort((a, b) => a - b))

const sameIds = (a: number[], b: number[]) => a.length === b.length && a.every((x, i) => x === b[i])

/** 有没有改动。 */
export const tgbotDirty = (saved: TgBot, form: TgBotForm) => form.enabled !== saved.enabled || !sameIds(form.ids, saved.allowed_chat_ids)

/** 表单的问题（以后端为准，这里提前提示）。空串表示没问题。 */
export function tgbotProblem(saved: TgBot, form: TgBotForm): string {
  if (form.ids.length > saved.max_allowed) return t('tgbot.tooMany', { max: saved.max_allowed })
  if (form.enabled && form.ids.length === 0) return t('tgbot.needId')
  if (form.enabled && !saved.token_ready) return t('tgbot.tokenMissing')
  return ''
}

/** 能不能保存：有改动，或者开着却没在正常轮询（原样保存即重试一次，如 Token 被拒后在 Telegram 那边恢复了）。 */
export const tgbotCanSave = (saved: TgBot, form: TgBotForm) =>
  !tgbotProblem(saved, form) && (tgbotDirty(saved, form) || (saved.enabled && (saved.status.state === 'error' || saved.status.state === 'rejected')))

/** 标题旁的状态与说明。 */
export function tgbotStatus(s: TgBot): { label: string; color?: string; detail: string } {
  const reason = s.status.last_error
  switch (s.enabled ? s.status.state : 'off') {
    case 'running':
      return { label: t('tgbot.states.running'), color: 'success', detail: '' }
    case 'starting':
      return { label: t('tgbot.states.starting'), color: 'info', detail: '' }
    case 'error':
      return { label: t('tgbot.states.error'), color: 'error', detail: t('tgbot.retrying', { reason: reason || t('tgbot.seeLog') }) }
    case 'rejected':
      return { label: t('tgbot.states.rejected'), color: 'error', detail: t('tgbot.rejectedDetail', { reason: reason || '401' }) }
    default:
      return { label: t('tgbot.states.off'), detail: '' }
  }
}

/** 保存失败的说明：notify_not_configured 在这里指 Bot 复用的 Token 还没有。 */
export function tgbotErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'notify_not_configured') return t('tgbot.tokenMissing')
  return errorText(err)
}
