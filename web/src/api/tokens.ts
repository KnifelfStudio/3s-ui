import { request } from './client'

export interface ApiToken {
  id: number
  /** Token 末 4 位，只用于在列表里辨认。 */
  hint: string
  note: string
  created_at: string
  /** null 表示从未使用。 */
  last_used_at: string | null
}

/** 创建的响应：明文 token 只在这里出现一次。 */
export interface CreatedApiToken extends ApiToken {
  token: string
}

export const listTokens = () => request<ApiToken[]>('GET', 'tokens')

export const createToken = (note: string) => request<CreatedApiToken>('POST', 'tokens', { note })

export const revokeToken = (id: number) => request<void>('DELETE', `tokens/${id}`)
