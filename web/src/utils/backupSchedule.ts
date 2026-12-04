import { ApiError } from '../api/client'
import type { BackupSchedule, BackupScheduleUpdate, BackupTarget } from '../api/backup'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import { passphraseProblems } from './backup'

/** 与后端 internal/backup 的 Min/MaxEveryHours、Min/MaxKeep 一致。 */
export const EVERY_HOURS_RANGE = [1, 168] as const
export const KEEP_RANGE = [1, 365] as const

/** 定时备份卡片的表单。values 只装当前目标的字段；秘密字段与口令只在这里短暂存在，保存成功即清空。 */
export interface ScheduleForm {
  enabled: boolean
  every_hours: number
  keep: number
  target: string
  values: Record<string, string>
  passphrase: string
  confirm: string
  clearPassphrase: boolean
}

/** 目标字段的初值：正在用的目标回显已保存的普通字段，换成别的目标从空白开始；有选项的字段缺省第一个；秘密字段总是空。 */
export function initialValues(target: BackupTarget, saved: BackupSchedule): Record<string, string> {
  const same = saved.configured && saved.target === target.id
  return Object.fromEntries(target.fields.map((f) => [f.id, f.secret ? '' : (same ? saved.config[f.id] : '') || f.options[0] || '']))
}

export function formFrom(saved: BackupSchedule): ScheduleForm {
  const target = saved.targets.find((t) => t.id === saved.target) ?? saved.targets[0]
  return {
    enabled: saved.enabled,
    every_hours: saved.every_hours,
    keep: saved.keep,
    target: target?.id ?? '',
    values: target ? initialValues(target, saved) : {},
    passphrase: '',
    confirm: '',
    clearPassphrase: false,
  }
}

/** PUT 的 body：普通字段原样提交（空即清空），秘密字段只提交填了的（不带即保持），口令同理。 */
export function scheduleBody(form: ScheduleForm, target: BackupTarget): BackupScheduleUpdate {
  const config: Record<string, string> = {}
  for (const f of target.fields) {
    const v = (form.values[f.id] ?? '').trim()
    if (!f.secret || v) config[f.id] = v
  }
  const body: BackupScheduleUpdate = { enabled: form.enabled, every_hours: form.every_hours, keep: form.keep, target: target.id, config }
  if (form.passphrase) body.passphrase = form.passphrase
  else if (form.clearPassphrase) body.clear_passphrase = true
  return body
}

/**
 * 备份的去向与口令有没有改：目标、它的字段、秘密、口令有任何改动。只改启停、频率、份数不算。
 * 填了秘密字段一律算改动（前端不知道原值）。
 */
export function destinationChanged(saved: BackupSchedule, form: ScheduleForm, target: BackupTarget): boolean {
  if (!saved.configured || form.target !== saved.target || form.passphrase !== '' || form.clearPassphrase) return true
  return target.fields.some((f) => {
    const v = (form.values[f.id] ?? '').trim()
    return f.secret ? v !== '' : v !== (saved.config[f.id] ?? '')
  })
}

/** 表单与已保存的计划有没有不同（没有就不必保存）。 */
export function scheduleDirty(saved: BackupSchedule, form: ScheduleForm, target: BackupTarget): boolean {
  return (
    destinationChanged(saved, form, target) || form.enabled !== saved.enabled || form.every_hours !== saved.every_hours || form.keep !== saved.keep
  )
}

export interface ScheduleProblems {
  every: string
  keep: string
  /** 字段 id → 问题。 */
  fields: Record<string, string>
  passphrase: string
  confirm: string
  /** 远端目标没有口令。 */
  encryption: string
}

const inRange = (n: number, [lo, hi]: readonly [number, number]) => Number.isInteger(n) && n >= lo && n <= hi
const rangeText = ([min, max]: readonly [number, number]) => t('notify.range', { min, max })

/** 表单各处的问题，空串表示没问题；以后端的校验为准，这里只是提前提示。 */
export function scheduleProblems(saved: BackupSchedule, form: ScheduleForm, target: BackupTarget): ScheduleProblems {
  const same = saved.configured && saved.target === target.id
  const fields: Record<string, string> = {}
  for (const f of target.fields) {
    const v = (form.values[f.id] ?? '').trim()
    if (f.required && !v && !(f.secret && same && saved.set[f.id])) fields[f.id] = t('common.required')
  }
  const pass = passphraseProblems(form.passphrase, form.confirm)
  const hasPassphrase = form.passphrase !== '' || (saved.passphrase_set && !form.clearPassphrase)
  return {
    every: inRange(form.every_hours, EVERY_HOURS_RANGE) ? '' : rangeText(EVERY_HOURS_RANGE),
    keep: inRange(form.keep, KEEP_RANGE) ? '' : rangeText(KEEP_RANGE),
    fields,
    passphrase: pass.passphrase,
    confirm: pass.confirm,
    encryption: target.remote && !hasPassphrase ? t('backupSchedule.needEncryption', { target: target.name }) : '',
  }
}

export function problemsClear(p: ScheduleProblems): boolean {
  return !p.every && !p.keep && !p.passphrase && !p.confirm && !p.encryption && Object.keys(p.fields).length === 0
}

/** 卡片标题旁的状态。 */
export function scheduleChip(s: BackupSchedule): { label: string; color?: string } {
  if (s.running) return { label: t('backupSchedule.chips.running'), color: 'info' }
  if (!s.configured || !s.enabled) return { label: t('backupSchedule.chips.off') }
  if (s.status.last_error) return { label: t('backupSchedule.chips.failed'), color: 'error' }
  return { label: t('backupSchedule.chips.on'), color: 'success' }
}

/** 立即备份失败的说明。conflict 在这里是已有一次在进行。 */
export function runErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('backupSchedule.runBusy')
  return errorText(err)
}
