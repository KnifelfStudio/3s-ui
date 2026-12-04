import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import type { Cert, CertSettings, CertSource, CertStatus, Challenge, DnsField, DnsProvider, NewCert } from '../api/certs'
import { t, tOr } from '../i18n'
import { formatDateTime } from './time'
import { toneTextClass } from './tone'

const STATUS_COLORS: Record<CertStatus, string> = { pending: 'secondary', issuing: 'secondary', issued: 'success', failed: 'error' }

/** 状态 chip 的文字与 M3 颜色角色。 */
export const statusChip = (s: CertStatus) => ({ label: tOr(`certs.statuses.${s}`, s), color: STATUS_COLORS[s] ?? 'secondary' })

/** 首次签发进行中（pending/issuing）。 */
const issuing = (c: Pick<Cert, 'status'>) => c.status === 'pending' || c.status === 'issuing'

/** 有证书还在等后端处理（签发中或手动续签中）时才需要轮询；failed 由后端慢速重试，不值得盯。 */
export const needsPolling = (certs: Pick<Cert, 'status' | 'renewing'>[]) => certs.some((c) => issuing(c) || c.renewing)

export const sourceLabel = (s: CertSource) => tOr(`certs.sources.${s}`, s)

/**
 * 能不能手动续签：只有 ACME 证书（上传的用替换），已签发的强制续签一次，首次申请失败的立即重试；
 * 签发或续签进行中不能再点（后端会 409）。
 */
export const canRenew = (c: Pick<Cert, 'source' | 'status' | 'renewing'>) =>
  c.source === 'acme' && (c.status === 'issued' || c.status === 'failed') && !c.renewing

/**
 * 手动续签的结果，用来在出结果时提示一次：before 是点续签之前的证书，after 是轮询到的最新状态。
 * 还在进行中（续签中，或失败重试后的签发中）、或者还没有新的结果时为 null：轮询偶尔会拿到发起续签之前的快照，
 * 不能把它当成"结束了"。
 */
export function renewOutcome(
  before: Pick<Cert, 'last_result_at'>,
  after: Pick<Cert, 'status' | 'renewing' | 'last_result' | 'last_result_at' | 'last_error' | 'not_after'>,
): { ok: boolean; text: string } | null {
  if (after.renewing || issuing(after)) return null
  if (after.last_result_at === before.last_result_at) return null
  if (after.last_result === 'ok') return { ok: true, text: t('certs.renewed', { time: formatDateTime(after.not_after ?? '') }) }
  return { ok: false, text: t('certs.renewFailed', { error: after.last_error }) }
}

/** 申请证书的前提：后端要求有邮箱并已同意条款，没满足时 POST 会返回 acme_not_configured。与后端 Settings.Ready 一致。 */
export const acmeReady = (s: Pick<CertSettings, 'email' | 'agreed'>) => s.email.trim() !== '' && s.agreed

const DAY_MS = 86_400_000

/** 距到期还有几天（向下取整）；已过期为负数。 */
export const daysLeft = (notAfter: string, now: number = Date.now()) => Math.floor((Date.parse(notAfter) - now) / DAY_MS)

/** 提前多少天提醒到期：ACME 证书在剩 30 天左右自动续签，到这时还没续上、或上传的证书该换了。 */
export const EXPIRY_WARN_DAYS = 30

/** 到期的紧迫程度：已过期、30 天内、还早；没签发过为 none。 */
export function expiryLevel(notAfter: string | null, now: number = Date.now()): 'expired' | 'soon' | 'ok' | 'none' {
  if (!notAfter) return 'none'
  if (Date.parse(notAfter) <= now) return 'expired'
  return daysLeft(notAfter, now) <= EXPIRY_WARN_DAYS ? 'soon' : 'ok'
}

/** expiryLevel 对应的文字色（取自 utils/tone 的 error / warning），还早或没签发时为空串。 */
export const EXPIRY_CLASS: Record<ReturnType<typeof expiryLevel>, string> = { expired: toneTextClass('error'), soon: toneTextClass('warning'), ok: '', none: '' }

/** 到期时间加剩余天数，如 "2026/03/01 08:00（还剩 30 天）"；没签发过返回 "—"。 */
export function expiryText(notAfter: string | null, now: number = Date.now()): string {
  if (!notAfter) return '—'
  const days = daysLeft(notAfter, now)
  const rest = Date.parse(notAfter) <= now ? t('certs.expired') : days === 0 ? t('certs.expiresToday') : t('certs.daysLeft', { n: days }, days)
  return t('certs.expiry', { time: formatDateTime(notAfter), rest })
}

/** 需要提醒用户的问题：首次申请失败，或已有证书的续签失败（证书还能用，但到期前不解决就会失效）。 */
export function certProblem(c: Pick<Cert, 'status' | 'last_error'>): { kind: 'failed' | 'renewal'; text: string } | null {
  if (!c.last_error) return null
  if (c.status === 'failed') return { kind: 'failed', text: c.last_error }
  if (c.status === 'issued') return { kind: 'renewal', text: c.last_error }
  return null
}

/** 最近一次结果的一行说明：上传的证书是上传/替换的时间，ACME 证书是签发/续签的成败；没有过结果为空串。 */
export function lastResultText(c: Pick<Cert, 'source' | 'last_result' | 'last_result_at' | 'created_at'>): string {
  if (!c.last_result) return ''
  const at = formatDateTime(c.last_result_at ?? c.created_at)
  if (c.source === 'custom') return t('certs.lastUpload', { time: at })
  return t('certs.lastIssue', { result: c.last_result === 'ok' ? t('common.success') : t('common.failed'), time: at })
}

/** 申请证书失败的提示。通用映射之外，这里知道用户填的域名：重复要点名。泛域名配 HTTP-01 的拒绝不会出现（表单已锁定 DNS-01）。 */
export function createErrorText(err: unknown, domain: string): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('certs.domainTaken', { domain })
  return errorText(err)
}

/** 上传或替换证书失败的提示。校验错误照后端的原话显示（它说明了哪里不对，从不带私钥内容）。 */
export function uploadErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('certs.uploadTaken')
  if (err instanceof ApiError && err.code === 'invalid_input') return t('certs.invalidCert', { message: err.message })
  return errorText(err)
}

/** 手动续签失败的提示（请求本身被拒绝；续签的结果另见 renewOutcome）。 */
export function renewErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('certs.renewBusy')
  return errorText(err)
}

/**
 * 粘贴或选择的 PEM 的粗检，只为在提交前提示明显的错误（贴反了、不是 PEM、私钥带口令）；真正的校验在后端。
 * 内容为空或看起来没问题时为空串。
 */
export function pemHint(text: string, kind: 'certificate' | 'key'): string {
  const pem = text.trim()
  if (!pem) return ''
  if (!/-----BEGIN [A-Z0-9 ]+-----/.test(pem) || !/-----END [A-Z0-9 ]+-----/.test(pem)) return t('certs.pemNotPem')
  const hasCert = pem.includes('-----BEGIN CERTIFICATE-----')
  const hasKey = /-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(pem)
  if (kind === 'certificate') {
    if (hasKey) return t('certs.pemKeyInCert')
    if (!hasCert) return t('certs.pemNoCert')
    return ''
  }
  if (pem.includes('ENCRYPTED')) return t('certs.pemEncrypted')
  if (!hasKey) return hasCert ? t('certs.pemCertInKey') : t('certs.pemNoKey')
  return ''
}

/** 泛域名：最左一段是 *，与后端 IsWildcard 一致。 */
export const isWildcard = (domain: string) => domain.trim().startsWith('*.')

/** 实际采用的验证方式：泛域名只能 DNS-01（CA 要求证明控制整个域名的 DNS），其余按用户的选择。 */
export const effectiveChallenge = (domain: string, chosen: Challenge): Challenge => (isWildcard(domain) ? 'dns-01' : chosen)

/** DNS-01 缺省用哪家：第一家已配置的（与后端缺省一致），都没配置就取第一家，表单据此提示先去配置。 */
export const defaultProvider = (providers: Pick<DnsProvider, 'id' | 'configured'>[]) =>
  (providers.find((p) => p.configured) ?? providers[0])?.id ?? ''

/** POST /certs 的 body：http-01 不能带 provider（后端会拒绝），dns-01 没有可选的提供商时交给后端取缺省。 */
export function newCertBody(domain: string, chosen: Challenge, provider: string): NewCert {
  const d = domain.trim()
  const challenge = effectiveChallenge(d, chosen)
  return challenge === 'dns-01' && provider ? { domain: d, challenge, provider } : { domain: d, challenge }
}

/** 证书列表里的验证方式，如 "DNS-01 · Cloudflare"；提供商已不在注册表里时显示 id。 */
export function challengeText(c: Pick<Cert, 'challenge' | 'provider'>, providers: Pick<DnsProvider, 'id' | 'name'>[]): string {
  if (c.challenge !== 'dns-01') return 'HTTP-01'
  const name = providers.find((p) => p.id === c.provider)?.name ?? c.provider
  return name ? `DNS-01 · ${name}` : 'DNS-01'
}

/** 凭据的提交体：只带填了的字段。空值表示保持原值，不发送，免得被当成要清空。 */
export function credentialsBody(values: Record<string, string>): Record<string, string> {
  return Object.fromEntries(
    Object.entries(values)
      .map(([k, v]) => [k, v.trim()])
      .filter(([, v]) => v !== ''),
  )
}

/** 能不能保存：至少填了一项，且每个必填项要么已设置、要么这次填了（首次保存缺必填项后端会拒绝）。 */
export function credentialsReady(fields: Pick<DnsField, 'id' | 'required' | 'set'>[], values: Record<string, string>): boolean {
  const body = credentialsBody(values)
  return Object.keys(body).length > 0 && fields.every((f) => !f.required || f.set || f.id in body)
}

/** 清除凭据失败的提示：还有 DNS-01 证书引用它时后端拒绝（否则续签会悄悄失败）。 */
export function clearProviderErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') return t('certs.providerInUse')
  return errorText(err)
}

/** 各提供商的 Token 权限说明（certs.hints.<id>）。没有条目的提供商只是不显示说明，表单本身由后端的字段定义驱动。 */
export const providerHint = (id: string) => tOr(`certs.hints.${id}`, '')

/**
 * 删除证书失败的提示：还有入站绑定着它、或面板自身的 HTTPS 在用它时后端拒绝（否则入站会悄悄失去证书、面板下次启动只剩 HTTP），
 * message 里写明是哪些入站或面板 HTTPS。
 */
export function deleteCertErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict')
    return t('certs.certInUse', { message: err.message })
  return errorText(err)
}

/** 入站表单里可选的面板证书：已签发的，加上正在编辑的入站当前绑定的那张（它可能已不可用，要让用户看到它是哪张）。 */
export const bindableCerts = (certs: Cert[], currentId: number | null) => certs.filter((c) => c.status === 'issued' || c.id === currentId)

const normHost = (h: string) => h.trim().toLowerCase().replace(/\.$/, '')

/** 证书域名能否覆盖主机名，与 TLS 客户端的校验一致：相同，或泛域名 *.a.com 覆盖恰好多一级的 x.a.com（不含 a.com 本身与 y.x.a.com）。 */
export function certCovers(domain: string, host: string): boolean {
  const d = normHost(domain)
  const h = normHost(host)
  if (!d.startsWith('*.')) return d === h
  const dot = h.indexOf('.')
  return dot > 0 && h.slice(dot + 1) === d.slice(2)
}

/**
 * 节点地址与证书域名的关系。客户端连节点地址，并用它作 SNI 校验证书（分享链接与订阅同一规则），所以二者要对得上；
 * 节点地址是 IP 时链接里不写 SNI，客户端无法按域名校验。不知道节点地址时为 unknown。只用于提示，不阻止保存。
 */
export type CertMatch = 'ok' | 'mismatch' | 'ip' | 'unknown'

export function certMatch(names: string[], host: string): CertMatch {
  const h = normHost(host)
  if (!h) return 'unknown'
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(h) || h.includes(':')) return 'ip'
  return names.some((d) => certCovers(d, h)) ? 'ok' : 'mismatch'
}

/** certMatch 的提示文字（看证书覆盖的全部域名）；没什么要提醒的时候为空串。 */
export function certMatchHint(c: Pick<Cert, 'domain' | 'names'>, host: string): string {
  const domain = c.domain
  switch (certMatch(c.names, host)) {
    case 'mismatch':
      return t('certs.mismatch', { domain, host })
    case 'ip':
      return t('certs.ipHost', { domain, host })
    default:
      return ''
  }
}
