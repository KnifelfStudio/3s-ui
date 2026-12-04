import { request } from './client'

/** pending 已登记，issuing 首次申请中，issued 有可用证书，failed 首次申请失败（后端会按退避策略继续重试）。 */
export type CertStatus = 'pending' | 'issuing' | 'issued' | 'failed'

/** 验证方式。泛域名只能 dns-01。 */
export type Challenge = 'http-01' | 'dns-01'

/** acme 由面板申请与续签；custom 是上传的，面板不续签，到期前要替换。 */
export type CertSource = 'acme' | 'custom'

export interface Cert {
  id: number
  /** 泛域名写成 *.example.com，与 example.com 是两张不同的证书。全部证书里唯一。 */
  domain: string
  source: CertSource
  /** 证书覆盖的全部域名，domain 在其中；ACME 证书只有 domain 一个。 */
  names: string[]
  /** 上传的证书为空串。 */
  challenge: Challenge | ''
  /** dns-01 用的 DNS 提供商 id，http-01 与上传的证书为空串。 */
  provider: string
  status: CertStatus
  /** 到期时间（ISO），还没签发过为 null。 */
  not_after: string | null
  /** 签发成功后才有的绝对路径，没有时为空串。私钥内容不经过 API。 */
  cert_file: string
  key_file: string
  /** 最近一次签发/续签的结果：ok、error，没有过结果为空串。 */
  last_result: '' | 'ok' | 'error'
  /** 失败原因。issued 且非空表示续签失败（旧证书仍可用）。 */
  last_error: string
  last_result_at: string | null
  created_at: string
  /** 手动续签进行中；结束后变回 false，结果写在 last_result / last_error。 */
  renewing: boolean
}

/** 上传或替换证书的 body：PEM 原文。私钥只写不读，响应里只有它落盘的路径。 */
export interface CertUpload {
  /** 证书链，叶子在前。 */
  certificate: string
  private_key: string
}

export interface CertAuthority {
  id: string
  name: string
  terms_url: string
}

/** ACME 设置。整体替换：保存时要回传完整的内容。 */
export interface CertSettings {
  email: string
  ca: string
  /** 已同意所选 CA 的服务条款；没同意不能申请。 */
  agreed: boolean
  /** HTTP-01 验证在本机监听的端口，缺省 80。 */
  http_port: number
}

/** GET 另带可选的 CA 列表。 */
export interface CertSettingsView extends CertSettings {
  cas: CertAuthority[]
}

/** POST /certs 的 body。provider 只用于 dns-01（http-01 带上会被拒绝），省略时后端取第一家已配置的。 */
export interface NewCert {
  domain: string
  challenge: Challenge
  provider?: string
}

/** DNS 提供商的一项凭据。值绝不经 API 返回，set 只表示已设置。 */
export interface DnsField {
  id: string
  label: string
  /** 用密码框输入。 */
  secret: boolean
  required: boolean
  set: boolean
}

/** 后端注册表里的一家 DNS 提供商，表单按 fields 渲染。 */
export interface DnsProvider {
  id: string
  name: string
  /** 必填凭据都已保存，可以用于 dns-01。 */
  configured: boolean
  fields: DnsField[]
}

export const listCerts = () => request<Cert[]>('GET', 'certs')
export const createCert = (c: NewCert) => request<Cert>('POST', 'certs', c)
export const deleteCert = (id: number) => request<void>('DELETE', `certs/${id}`)
/** 域名取自证书；201 返回状态已是 issued 的证书。 */
export const uploadCert = (body: CertUpload) => request<Cert>('POST', 'certs/upload', body)
/** 只能替换上传的证书，新证书要覆盖原来的域名。 */
export const replaceCert = (id: number, body: CertUpload) => request<Cert>('PUT', `certs/${id}`, body)
/** 只能续签 ACME 证书；202，续签在后台进行（renewing 为 true，首次申请失败的则回到 pending）。 */
export const renewCert = (id: number) => request<Cert>('POST', `certs/${id}/renew`)
export const getCertSettings = () => request<CertSettingsView>('GET', 'cert-settings')
export const updateCertSettings = (settings: CertSettings) => request<CertSettingsView>('PUT', 'cert-settings', settings)
export const listDnsProviders = () => request<DnsProvider[]>('GET', 'dns-providers')
/** 空串或不带的字段保持原值，非空才更换。返回该提供商的新状态（不含凭据）。 */
export const setDnsProvider = (id: string, credentials: Record<string, string>) =>
  request<DnsProvider>('PUT', `dns-providers/${encodeURIComponent(id)}`, { credentials })
export const deleteDnsProvider = (id: string) => request<void>('DELETE', `dns-providers/${encodeURIComponent(id)}`)
