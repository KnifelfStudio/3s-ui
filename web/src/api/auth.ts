import { request } from './client'

export interface Account {
  username: string
  /** 账号还是默认凭据（admin/admin）：要先改掉用户名和密码，其余接口此时都是 403。 */
  must_change: boolean
}

export interface AccountUpdate {
  /** 留空表示不改用户名。 */
  username?: string
  /** 留空表示不改密码。 */
  new_password?: string
}

/** 登录页在登录之前要知道的选项（不需要登录）。 */
export interface LoginOptions {
  /** 开启了人机验证时是 Turnstile 的站点密钥；空串表示没开启。 */
  turnstile_site_key: string
}

export const getLoginOptions = () => request<LoginOptions>('GET', 'auth/options')

/**
 * 开启两步验证后，只带密码会得到 totp_required；补上 code 再提交一次。
 * 开启了人机验证时要带 Turnstile 令牌；它只能用一次，所以每次尝试（包括补验证码那一次）都要换新的。
 */
export const login = (username: string, password: string, code?: string, turnstileToken?: string) =>
  request<Account>('POST', 'auth/login', { username, password, code }, turnstileToken ? { headers: { 'X-Turnstile-Token': turnstileToken } } : {})

export const logout = () => request<void>('POST', 'auth/logout')

/** 同时用作会话探测：未登录时返回 401，这是预期的答案，不当作会话失效事件。 */
export const getAccount = () => request<Account>('GET', 'account', undefined, { expectUnauthorized: true })

export const updateAccount = (update: AccountUpdate) => request<Account>('PUT', 'account', update)
