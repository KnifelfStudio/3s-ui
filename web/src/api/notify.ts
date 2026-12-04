import { request } from './client'

/** 通道的一项配置，表单按它渲染。秘密字段的值绝不经 API 返回，只有 NotifySettings.set 里的"已设置"。 */
export interface NotifyField {
  id: string
  label: string
  /** 只写不读：保存时留空表示保持原值。其余字段照常回显。 */
  secret: boolean
  required: boolean
  /** 占位示例。 */
  hint: string
}

/** 后端注册表里的一种通道（目前只有 Telegram），新增通道不用改前端。 */
export interface NotifyChannel {
  id: string
  name: string
  /** 凭据从哪里来的说明。 */
  help: string
  fields: NotifyField[]
}

export interface NotifyThreshold {
  label: string
  unit: string
  min: number
  max: number
  /** 可以填几个（逗号分隔），如证书提前 14、7、3 天。 */
  multi: boolean
}

/** 一类事件，前端按它渲染开关与阈值，新增事件类型不用改前端。 */
export interface NotifyKind {
  id: string
  name: string
  description: string
  threshold: NotifyThreshold | null
}

export interface NotifyRule {
  enabled: boolean
  /** 没有阈值的类型为空数组。 */
  threshold: number[]
}

/** 自面板启动以来的发送情况（只在内存里）。 */
export interface NotifyStatus {
  last_sent_at: string | null
  /** 最近一次发送失败的原因；之后成功一次就清空。 */
  last_error: string
  last_error_at: string | null
  sent: number
  /** 冷却期内被合并掉的告警。 */
  suppressed: number
  /** 积压太多时丢掉的最旧事件。 */
  dropped: number
}

export interface NotifySettings {
  enabled: boolean
  channel: string
  /** 当前通道的普通字段。 */
  config: Record<string, string>
  /** 当前通道的秘密字段是否已设置。 */
  set: Record<string, boolean>
  /** 保存过设置（才能发测试消息）。 */
  configured: boolean
  events: Record<string, NotifyRule>
  cooldown_minutes: number
  recovery: boolean
  status: NotifyStatus
  channels: NotifyChannel[]
  kinds: NotifyKind[]
}

/** PUT 的 body：整体替换。 */
export interface NotifyUpdate {
  enabled: boolean
  channel: string
  config: Record<string, string>
  events: Record<string, NotifyRule>
  cooldown_minutes: number
  recovery: boolean
}

export const getNotify = () => request<NotifySettings>('GET', 'notify')
export const updateNotify = (body: NotifyUpdate) => request<NotifySettings>('PUT', 'notify', body)
/** 用已保存的通道同步发一条测试消息；失败 502 notify_failed，一分钟内只能一次（429）。 */
export const testNotify = () => request<NotifySettings>('POST', 'notify/test')
