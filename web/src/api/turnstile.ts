import { request } from './client'

export interface TurnstileStatus {
  site_key: string
  /** 两个密钥都配了，登录要过人机验证。秘密密钥只写不读，这里没有它。 */
  enabled: boolean
  /** 开启之前还缺的条件，都满足时为空：panel_https（面板没在用证书对外提供 HTTPS）、public_url（没设置面板基础域名，或它是 IP）。 */
  missing: Array<'panel_https' | 'public_url'>
}

export const getTurnstile = () => request<TurnstileStatus>('GET', 'account/turnstile')

/** secret 留空表示沿用已保存的秘密密钥。保存前后端会先向 Cloudflare 核对秘密密钥。 */
export const saveTurnstile = (siteKey: string, secret: string) =>
  request<TurnstileStatus>('PUT', 'account/turnstile', { site_key: siteKey, secret })

export const clearTurnstile = () => request<void>('DELETE', 'account/turnstile')
