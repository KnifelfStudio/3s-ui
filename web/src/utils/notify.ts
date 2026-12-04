import { ApiError } from '../api/client'
import type { NotifyChannel, NotifyKind, NotifyRule, NotifySettings, NotifyUpdate } from '../api/notify'
import { errorText } from '../api/errors'
import { t } from '../i18n'

/** 与后端 internal/notify 的冷却上限一致。 */
export const COOLDOWN_RANGE = [1, 1440] as const

/** 与后端一致：一个类型至多 5 个阈值。 */
const MAX_THRESHOLDS = 5

/** 通知卡片的表单。values 只装当前通道的字段；秘密字段只在这里短暂存在，保存成功即清空。阈值是输入框里的文字。 */
export interface NotifyForm {
  enabled: boolean
  channel: string
  values: Record<string, string>
  events: Record<string, { enabled: boolean; threshold: string }>
  cooldown: number
  recovery: boolean
}

/** 通道字段的初值：正在用的通道回显已保存的普通字段，秘密字段总是空。 */
export function initialValues(channel: NotifyChannel, saved: NotifySettings): Record<string, string> {
  const same = saved.configured && saved.channel === channel.id
  return Object.fromEntries(channel.fields.map((f) => [f.id, f.secret || !same ? '' : (saved.config[f.id] ?? '')]))
}

export function formFrom(saved: NotifySettings): NotifyForm {
  const channel = saved.channels.find((c) => c.id === saved.channel) ?? saved.channels[0]
  return {
    enabled: saved.enabled,
    channel: channel?.id ?? '',
    values: channel ? initialValues(channel, saved) : {},
    events: Object.fromEntries(
      saved.kinds.map((k) => [k.id, { enabled: saved.events[k.id]?.enabled ?? true, threshold: (saved.events[k.id]?.threshold ?? []).join(', ') }]),
    ),
    cooldown: saved.cooldown_minutes,
    recovery: saved.recovery,
  }
}

/** 解析阈值输入（逗号、空格或顿号分隔的整数）。错误是给人看的文字，空串表示没问题。 */
export function parseThreshold(text: string, kind: NotifyKind): { values: number[]; error: string } {
  const th = kind.threshold
  if (!th) return { values: [], error: '' }
  const parts = text.split(/[\s,，、]+/).filter(Boolean)
  if (parts.length === 0) return { values: [], error: t('common.required') }
  const values = parts.map(Number)
  if (values.some((n) => !Number.isInteger(n) || n < th.min || n > th.max)) return { values, error: t('notify.range', { min: th.min, max: th.max }) }
  if (!th.multi && values.length !== 1) return { values, error: t('notify.single') }
  if (values.length > MAX_THRESHOLDS) return { values, error: t('notify.tooMany', { n: MAX_THRESHOLDS }) }
  return { values, error: '' }
}

export interface NotifyProblems {
  /** 字段 id → 问题。 */
  fields: Record<string, string>
  /** 事件类型 id → 阈值的问题。 */
  events: Record<string, string>
  cooldown: string
}

/** 表单各处的问题；以后端的校验为准，这里只是提前提示。 */
export function notifyProblems(saved: NotifySettings, form: NotifyForm, channel: NotifyChannel): NotifyProblems {
  const same = saved.configured && saved.channel === channel.id
  const fields: Record<string, string> = {}
  for (const f of channel.fields) {
    const v = (form.values[f.id] ?? '').trim()
    if (f.required && !v && !(f.secret && same && saved.set[f.id])) fields[f.id] = t('common.required')
  }
  const events: Record<string, string> = {}
  for (const k of saved.kinds) {
    const e = form.events[k.id]
    if (!e?.enabled) continue // 关着的类型不校验阈值：保存时照原样带上已有的值
    const { error } = parseThreshold(e.threshold, k)
    if (error) events[k.id] = error
  }
  const [lo, hi] = COOLDOWN_RANGE
  const cooldown = Number.isInteger(form.cooldown) && form.cooldown >= lo && form.cooldown <= hi ? '' : t('notify.range', { min: lo, max: hi })
  return { fields, events, cooldown }
}

export function problemsClear(p: NotifyProblems): boolean {
  return !p.cooldown && Object.keys(p.fields).length === 0 && Object.keys(p.events).length === 0
}

/** 阈值：关着且输入不合格的类型沿用已保存的值，免得关掉一个类型还要先把它的阈值改对。 */
function ruleFor(form: NotifyForm, saved: NotifySettings, k: NotifyKind): NotifyRule {
  const e = form.events[k.id] ?? { enabled: true, threshold: '' }
  const parsed = parseThreshold(e.threshold, k)
  const threshold = k.threshold ? (parsed.error ? (saved.events[k.id]?.threshold ?? []) : parsed.values) : []
  return { enabled: e.enabled, threshold }
}

/** PUT 的 body：普通字段原样提交（空即清空），秘密字段只提交填了的（不带即保持）。 */
export function notifyBody(form: NotifyForm, saved: NotifySettings, channel: NotifyChannel): NotifyUpdate {
  const config: Record<string, string> = {}
  for (const f of channel.fields) {
    const v = (form.values[f.id] ?? '').trim()
    if (!f.secret || v) config[f.id] = v
  }
  const events = Object.fromEntries(saved.kinds.map((k) => [k.id, ruleFor(form, saved, k)]))
  return { enabled: form.enabled, channel: channel.id, config, events, cooldown_minutes: form.cooldown, recovery: form.recovery }
}

/**
 * 告警的去向有没有改：通道或它的字段有任何改动。只改开关、阈值、冷却不算。
 * 填了秘密字段一律算改动（前端不知道原值）。
 */
export function destinationChanged(saved: NotifySettings, form: NotifyForm, channel: NotifyChannel): boolean {
  if (!saved.configured || form.channel !== saved.channel) return true
  return channel.fields.some((f) => {
    const v = (form.values[f.id] ?? '').trim()
    return f.secret ? v !== '' : v !== (saved.config[f.id] ?? '')
  })
}

const sameRule = (a: NotifyRule | undefined, b: NotifyRule) => !!a && a.enabled === b.enabled && a.threshold.join() === b.threshold.join()

/** 表单与已保存的设置有没有不同（没有就不必保存）。 */
export function notifyDirty(saved: NotifySettings, form: NotifyForm, channel: NotifyChannel): boolean {
  if (destinationChanged(saved, form, channel)) return true
  if (form.enabled !== saved.enabled || form.cooldown !== saved.cooldown_minutes || form.recovery !== saved.recovery) return true
  return saved.kinds.some((k) => !sameRule(saved.events[k.id], ruleFor(form, saved, k)))
}

/** 卡片标题旁的状态。 */
export function notifyChip(s: NotifySettings): { label: string; color?: string } {
  if (!s.configured || !s.enabled) return { label: t('notify.chips.off') }
  if (s.status.last_error) return { label: t('notify.chips.failed'), color: 'error' }
  return { label: t('notify.chips.on'), color: 'success' }
}

/** 测试消息失败的说明：发送失败时带上通道的原话（如 Telegram 的 chat not found），是排查配置的关键。 */
export function testErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'rate_limited') return t('notify.testRateLimited')
  return errorText(err)
}
