import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import type { Protocol } from '../api/inbounds'
import type { CredentialInput, User, UserInput, UserState } from '../api/users'
import { currentLocale, t } from '../i18n'
import { formatBytes, GIB } from './bytes'

/** 表单里编辑的状态：配额以 GB 填写、到期以日期（YYYY-MM-DD，本地时区）填写，与提交的结构互相转换。 */
export interface UserDraft {
  name: string
  inboundIds: number[]
  /** null 表示不限。 */
  quotaGb: number | null
  /** 空串表示永不过期。 */
  expiresOn: string
  /** 0 表示不重置。 */
  resetDay: number
  /** 统一密码，空串表示各入站随机生成。 */
  defaultPassword: string
  /** 对单个入站手填的凭据（入站 id → 值）；空串是没填。接口不回显现有凭据，所以编辑时也从空白开始。 */
  credentials: Record<number, { uuid?: string; password?: string }>
}

/** 新建用户默认绑定所有入站：只填名字就得到一个马上能用的用户。 */
export function emptyUserDraft(allInboundIds: number[]): UserDraft {
  return { name: '', inboundIds: [...allInboundIds], quotaGb: null, expiresOn: '', resetDay: 0, defaultPassword: '', credentials: {} }
}

/** 各协议的用户用什么登录，与后端 user.credentialKinds 一致：VLESS、VMess 只有 UUID，TUIC 两者都有，其余只有密码。 */
export const CREDENTIAL_FIELDS: Record<Protocol, { uuid: boolean; password: boolean }> = {
  vless: { uuid: true, password: false },
  vmess: { uuid: true, password: false },
  trojan: { uuid: false, password: true },
  hysteria2: { uuid: false, password: true },
  tuic: { uuid: true, password: true },
  anytls: { uuid: false, password: true },
  naive: { uuid: false, password: true },
  snell: { uuid: false, password: true }, // 密码就是 Snell 的 userkey
}

// 与后端的格式一致（user.passwordRe、uuidRe）：手填的密码要原样进分享链接与各种配置，字符集收在 URL 的非保留字符里。
export const isValidPassword = (s: string) => /^[A-Za-z0-9._~-]{8,64}$/.test(s)
export const isValidUuid = (s: string) => /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(s)

/** 只取已勾选入站上手填了的凭据（去首尾空白，全空的丢掉）。 */
export function typedCredentials(d: UserDraft): CredentialInput[] {
  const out: CredentialInput[] = []
  for (const id of d.inboundIds) {
    const uuid = d.credentials[id]?.uuid?.trim() ?? ''
    const password = d.credentials[id]?.password?.trim() ?? ''
    if (uuid || password) out.push({ inbound_id: id, ...(uuid && { uuid }), ...(password && { password }) })
  }
  return out
}

/** 手填的值里有格式不对的：不能保存（服务端同样会拒绝，这里让按钮提前灰掉并在输入框上标出）。 */
export const credentialsValid = (d: UserDraft) =>
  (d.defaultPassword.trim() === '' || isValidPassword(d.defaultPassword.trim())) &&
  typedCredentials(d).every((c) => (!c.uuid || isValidUuid(c.uuid)) && (!c.password || isValidPassword(c.password)))

const pad = (n: number) => String(n).padStart(2, '0')

/** 本地日期 YYYY-MM-DD，正是 <input type="date"> 使用的格式。 */
function toDateValue(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

export function fromUser(u: User): UserDraft {
  return {
    name: u.name,
    inboundIds: [...u.inbound_ids],
    quotaGb: u.quota_bytes > 0 ? u.quota_bytes / GIB : null,
    expiresOn: u.expires_at ? toDateValue(new Date(u.expires_at)) : '',
    resetDay: u.reset_day,
    defaultPassword: '',
    credentials: {},
  }
}

/** 到期日的当天结束（本地 23:59:59）才算到期：选了"1 月 2 日"，用户当天一整天都还能用。 */
function endOfDay(dateValue: string): string {
  const [y, m, d] = dateValue.split('-').map(Number)
  return new Date(y, m - 1, d, 23, 59, 59).toISOString()
}

export function toUserInput(d: UserDraft): UserInput {
  const credentials = typedCredentials(d)
  const defaultPassword = d.defaultPassword.trim()
  return {
    name: d.name.trim(),
    // 留空（null）才是不限；负数原样交给服务端拒绝，不能悄悄当成不限。
    quota_bytes: d.quotaGb ? Math.round(d.quotaGb * GIB) : 0,
    expires_at: d.expiresOn ? endOfDay(d.expiresOn) : null,
    reset_day: d.resetDay,
    inbound_ids: [...d.inboundIds],
    ...(defaultPassword && { default_password: defaultPassword }),
    ...(credentials.length && { credentials }),
  }
}

// 需要标出来的状态与它的 M3 颜色角色，文字在 users.states.<状态>。正常和管理员停用（开关已经表达）不加标记。
const BADGE_COLORS: Partial<Record<UserState, string>> = { expiring: 'warning', exhausted: 'error', expired: 'error' }

// 展开的入站行里每个用户都标出状态（含正常与停用），颜色见 utils/tone.ts；文字与用户页统计带同一份。
const STATE_TONES: Record<UserState, string> = { active: 'success', expiring: 'warning', exhausted: 'error', expired: 'error', disabled: 'default' }

export const stateTag = (state: UserState): { text: string; color: string } => ({ text: t(`users.stats.${state}`), color: STATE_TONES[state] })

export function stateBadge(state: UserState): { text: string; color: string } | null {
  const color = BADGE_COLORS[state]
  return color ? { text: t(`users.states.${state}`), color } : null
}

// 表格各列与窄屏下的一行说明共用这几段文字。
export const usageText = (u: Pick<User, 'quota_bytes' | 'used_bytes'>) =>
  u.quota_bytes > 0 ? t('users.used', { used: formatBytes(u.used_bytes), quota: formatBytes(u.quota_bytes) }) : t('users.usedUnlimited', { used: formatBytes(u.used_bytes) })
/** 没有配额就没有重置，返回空串。 */
export const resetText = (u: Pick<User, 'quota_bytes' | 'reset_day'>) => (u.quota_bytes > 0 && u.reset_day > 0 ? t('users.resetDay', { day: u.reset_day }) : '')
export const expiryText = (u: Pick<User, 'expires_at'>) => (u.expires_at ? t('users.expiresOn', { date: new Date(u.expires_at).toLocaleDateString(currentLocale()) }) : t('users.neverExpires'))
export const inboundsText = (u: User) => {
  const n = u.inbound_ids.length
  return n ? t('users.inboundCount', { n }, n) : t('users.noInbounds')
}

/** 窄屏下列表里一行的说明，如 "已用 1.2 GB / 5 GB · 每月 15 日重置 · 2027/01/02 到期 · 3 个入站"。 */
export const summarizeUser = (u: User): string => [usageText(u), resetText(u), expiryText(u), inboundsText(u)].filter(Boolean).join(' · ')

/** 删除失败的说明：409 是还被路由规则的用户条件引用着（5.5），服务端的原话里列出了这些规则。 */
export function deleteUserErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('users.deleteInUse', { message: err.message })
  return errorText(err)
}
