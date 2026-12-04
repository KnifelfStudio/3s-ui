import type { BackupSchedule } from '../api/backup'
import type { NotifySettings } from '../api/notify'
import { currentLocale } from '../i18n'
import { backendOverlays } from '../locales'

/**
 * 服务端给的一段界面文字（出站与 DNS 服务器的字段定义、路由条件、通知类型与通道、备份目标、预设模板名）。
 * 这些目录由后端声明，前端照它渲染，新增类型不改前端；后端不改（6.6），文字是中文。
 * 中文界面用原文，其他语言按 key 在 locales/<语言>/backend.ts 里找译文，找不到退回原文（新增的类型暂时显示中文，不会空白）。
 * 读了 currentLocale()，所以在 computed 与模板里调用时随语言切换刷新。
 */
export function backendText(key: string, text: string): string {
  return backendOverlays[currentLocale()]?.[key] ?? text
}

interface FieldLike {
  id: string
  label: string
  hint?: string
}

/** 一组字段（或条件）的标签与提示；key 是 `<scope>.<id>.label`/`.hint`。 */
export function localizeFields<F extends FieldLike>(scope: string, fields: F[]): F[] {
  return fields.map((f) => ({
    ...f,
    label: backendText(`${scope}.${f.id}.label`, f.label),
    hint: f.hint && backendText(`${scope}.${f.id}.hint`, f.hint),
  }))
}

interface TypeLike {
  type: string
  name: string
  fields: FieldLike[]
}

/** 按类型的字段定义（出站、DNS 服务器）：类型名是 `<scope>.type.<type>`，字段在 `<scope>.<type>` 之下。 */
export function localizeTypes<T extends TypeLike>(scope: string, types: T[]): T[] {
  return types.map((t) => ({
    ...t,
    name: backendText(`${scope}.type.${t.type}`, t.name),
    fields: localizeFields(`${scope}.${t.type}`, t.fields),
  }))
}

/** 通知设置里的通道（名称、说明、字段）与事件类型（名称、说明、阈值的标签与单位）。 */
export const localizeNotify = (s: NotifySettings): NotifySettings => ({
  ...s,
  channels: s.channels.map((c) => {
    const scope = `notify.channel.${c.id}`
    return { ...c, name: backendText(`${scope}.name`, c.name), help: backendText(`${scope}.help`, c.help), fields: localizeFields(scope, c.fields) }
  }),
  kinds: s.kinds.map((k) => {
    const scope = `notify.kind.${k.id}`
    return {
      ...k,
      name: backendText(`${scope}.name`, k.name),
      description: backendText(`${scope}.description`, k.description),
      threshold: k.threshold && {
        ...k.threshold,
        label: backendText(`${scope}.threshold.label`, k.threshold.label),
        unit: backendText(`${scope}.threshold.unit`, k.threshold.unit),
      },
    }
  }),
})

/** 定时备份的目标（名称与字段）。 */
export const localizeBackupSchedule = (s: BackupSchedule): BackupSchedule => ({
  ...s,
  targets: s.targets.map((tg) => {
    const scope = `backup.target.${tg.id}`
    return { ...tg, name: backendText(`${scope}.name`, tg.name), fields: localizeFields(scope, tg.fields) }
  }),
})
