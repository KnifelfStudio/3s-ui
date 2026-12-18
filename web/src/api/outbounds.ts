import { request } from './client'

export type OutboundType = 'socks' | 'http' | 'shadowsocks' | 'wireguard' | 'tor' | 'selector' | 'urltest' | 'direct'

/** 各类型的参数；哪种类型有哪些字段由 OutboundTypeInfo.fields 决定，表单按它渲染。 */
export interface OutboundOptions {
  server?: string
  port?: number
  username?: string
  /** 令牌读到的是空串；登录会话读到原值（编辑要原样交回）。 */
  password?: string
  method?: string
  tls?: boolean
  detour?: string
  bind_interface?: string
  inet4_bind_address?: string
  inet6_bind_address?: string
  members?: string[]
  default?: string
  url?: string
  interval?: number
  tolerance?: number
  /** WireGuard（5.4）。私钥只写不读：任何读取都没有它，只有由它算出的 public_key（有即"已设置"）；编辑时不填即保持原值。 */
  address?: string[]
  private_key?: string
  public_key?: string
  peer_public_key?: string
  allowed_ips?: string[]
  mtu?: number
  reserved?: string
}

export interface Outbound {
  id: number
  /** 也是 sing-box 里的标签，分组成员与前置出站按它引用。 */
  tag: string
  type: OutboundType
  options: OutboundOptions
  created_at: string
}

export type OutboundInput = Pick<Outbound, 'tag' | 'type' | 'options'>

/**
 * 字段在表单里的样子：outbound 是另一个出站的 tag（可空），outbounds 是若干个，member 是本出站成员里的一个，
 * select 从 options 里选（留空取第一个），list 是若干个文本值（逗号或空白隔开），secret 只写不读（编辑时留空即保持原值）。
 */
export type FieldKind = 'text' | 'password' | 'number' | 'bool' | 'select' | 'outbound' | 'outbounds' | 'member' | 'list' | 'secret'

export interface OutboundField {
  /** OutboundOptions 的键。 */
  id: keyof OutboundOptions
  label: string
  kind: FieldKind
  required: boolean
  /** 收进「高级」选项卡。 */
  advanced: boolean
  hint?: string
  options?: string[]
}

export interface OutboundTypeInfo {
  type: OutboundType
  name: string
  fields: OutboundField[]
}

/** 后端的字段定义：规则只写在后端一处。builtin 是可以被引用、但不在列表里的内置出站（direct）。 */
export interface OutboundCatalog {
  builtin: string[]
  types: OutboundTypeInfo[]
}

export const getOutboundCatalog = () => request<OutboundCatalog>('GET', 'outbounds/types')
export const listOutbounds = () => request<Outbound[]>('GET', 'outbounds')
export const createOutbound = (input: OutboundInput) => request<Outbound>('POST', 'outbounds', input)
export const updateOutbound = (id: number, input: OutboundInput) => request<Outbound>('PUT', `outbounds/${id}`, input)
export const deleteOutbound = (id: number) => request<void>('DELETE', `outbounds/${id}`)
/** 一键注册 Warp：服务器在本机生成密钥对、向 Cloudflare 注册，建一个 WireGuard 出站。acceptTerms 是管理员同意 Cloudflare 的条款。 */
export const registerWarp = (tag: string, acceptTerms: boolean) =>
  request<Outbound>('POST', 'outbounds/warp', { tag, accept_terms: acceptTerms })
