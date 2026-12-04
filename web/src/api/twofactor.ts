import { request } from './client'

export interface TwoFactorStatus {
  enabled: boolean
}

export interface TwoFactorSetup {
  /** base32 密钥，供手动输入。 */
  secret: string
  /** otpauth:// 链接，二维码的内容。 */
  uri: string
}

export const getTwoFactorStatus = () => request<TwoFactorStatus>('GET', 'account/2fa')

/** 开启的第一步：生成待确认的密钥。确认之前登录不受影响。 */
export const setupTwoFactor = () => request<TwoFactorSetup>('POST', 'account/2fa/setup')

/** 开启的第二步：用验证器里的验证码确认。 */
export const enableTwoFactor = (code: string) => request<void>('POST', 'account/2fa/enable', { code })

export const disableTwoFactor = () => request<void>('POST', 'account/2fa/disable')
