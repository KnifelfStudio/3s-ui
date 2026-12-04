import { request } from './client'

/**
 * active 正常；expiring 即将到期（仍可用）；exhausted 本周期流量用尽、expired 已到期，这两种由服务端自动暂停，
 * 重置日到了或调高配额、续期后自动恢复；disabled 管理员停用。
 */
export type UserState = 'active' | 'expiring' | 'exhausted' | 'expired' | 'disabled'

export interface User {
  id: number
  name: string
  enabled: boolean
  /** 每个周期的流量配额（字节），0 表示不限。 */
  quota_bytes: number
  /** ISO 时间，null 表示永不过期。 */
  expires_at: string | null
  /** 每月几号重置流量，0 表示不重置。 */
  reset_day: number
  /** 已绑定的入站。凭据由服务端生成，接口不返回。 */
  inbound_ids: number[]
  created_at: string
  /** 本周期已用流量（字节，上行 + 下行）。 */
  used_bytes: number
  state: UserState
}

/** 对单个入站手填的凭据；空串或不带表示没填。VLESS、VMess、TUIC 用 uuid，Trojan、Hysteria2、TUIC、AnyTLS、Naive 用 password。 */
export interface CredentialInput {
  inbound_id: number
  uuid?: string
  password?: string
}

/**
 * 创建/编辑时提交的内容：编辑是整体替换；启用状态单独用 setUserEnabled 改。
 * 凭据默认自动生成；`default_password` 是所有用密码的入站共用的密码（编辑时只给新绑定的），`credentials` 对单个入站指定
 * （编辑时对已绑定的入站表示替换，没列出的不变）。接口从不回显凭据。
 */
export type UserInput = Pick<User, 'name' | 'quota_bytes' | 'expires_at' | 'reset_day' | 'inbound_ids'> & {
  default_password?: string
  credentials?: CredentialInput[]
}

export const listUsers = () => request<User[]>('GET', 'users')
export const createUser = (input: UserInput) => request<User>('POST', 'users', input)
export const updateUser = (id: number, input: UserInput) => request<User>('PUT', `users/${id}`, input)
export const setUserEnabled = (id: number, enabled: boolean) => request<User>('PATCH', `users/${id}`, { enabled })
export const deleteUser = (id: number) => request<void>('DELETE', `users/${id}`)
/** 换一个新的订阅令牌，旧地址立即失效。不返回新地址：要看它得经 fetchShareLinks。 */
export const resetSubscription = (id: number) => request<void>('POST', `users/${id}/subscription/reset`)
