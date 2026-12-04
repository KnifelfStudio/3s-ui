import type { PanelHttps } from '../api/panelHttps'
import { t } from '../i18n'
import { isWildcard } from './certs'

/** 端口是缺省的（https 443、http 80）时地址里不写。 */
const portSuffix = (port: number, standard: number) => (port === standard ? '' : `:${port}`)

/**
 * 面板的 HTTPS 访问地址：证书域名加 HTTPS 端口加面板路径。泛域名证书不知道用户会用哪个主机名，
 * 把 * 换成占位的「主机名」，此时 exact 为假，界面只作提示、不提供复制。
 */
export function panelHttpsUrl(domain: string, port: number, basePath: string): { url: string; exact: boolean } {
  const wild = isWildcard(domain)
  const host = wild ? t('panelHttps.hostPlaceholder') + domain.trim().slice(1) : domain.trim()
  return { url: `https://${host}${portSuffix(port, 443)}${basePath}`, exact: !wild }
}

/** 状态的文字与颜色。 */
export function panelHttpsStatus(s: Pick<PanelHttps, 'state' | 'error'>): { label: string; color: string; detail: string } {
  switch (s.state) {
    case 'on':
      return s.error
        ? { label: t('panelHttps.states.onError'), color: 'warning', detail: t('panelHttps.onErrorDetail', { error: s.error }) }
        : { label: t('panelHttps.states.on'), color: 'success', detail: '' }
    case 'error':
      return { label: t('panelHttps.states.error'), color: 'error', detail: t('panelHttps.errorDetail', { error: s.error || t('panelHttps.unknownReason') }) }
    default:
      return { label: t('panelHttps.states.off'), color: 'secondary', detail: '' }
  }
}

export const validPort = (p: number | null): p is number => p !== null && Number.isInteger(p) && p >= 1 && p <= 65535

/** 草稿与保存的设置不同。关着时端口不起作用，只改端口不算。 */
export const panelHttpsChanged = (saved: Pick<PanelHttps, 'cert_id' | 'port'>, certId: number, port: number | null) =>
  certId !== saved.cert_id || (certId !== 0 && port !== saved.port)

/** 能不能保存：有改动，且开启时端口合法。 */
export const panelHttpsCanSave = (saved: Pick<PanelHttps, 'cert_id' | 'port'>, certId: number, port: number | null) =>
  panelHttpsChanged(saved, certId, port) && (certId === 0 || validPort(port))

/** 当前页面的地址里用到的几项（window.location 满足）。 */
export type PageLocation = Pick<Location, 'protocol' | 'hostname' | 'port'>

/** 页面正经由面板自己的 HTTPS 端口打开（而不是 HTTP，或前置代理）。 */
export const viaPanelHttps = (s: Pick<PanelHttps, 'state' | 'active_port'>, loc: PageLocation) =>
  s.state === 'on' && loc.protocol === 'https:' && (loc.port || '443') === String(s.active_port)

/** 泛域名证书只覆盖一级：*.example.com 配 a.example.com，不配 a.b.example.com 与 example.com。 */
function coveredBy(hostname: string, domain: string): boolean {
  const suffix = domain.trim().slice(1).toLowerCase()
  const host = hostname.toLowerCase()
  return host.endsWith(suffix) && host.length > suffix.length && !host.slice(0, -suffix.length).includes('.')
}

/**
 * 重启面板之后页面该去的地址；null 表示留在当前地址。面板 HTTPS 的设置等着重启生效时换地址：
 * 开启或改了证书、端口，就去新的 HTTPS 地址（泛域名证书用当前主机名，它不在证书范围内就无从得知，留在原地）；
 * 关掉 HTTPS 时，正经由 HTTPS 端口访问的页面回到同一主机的 HTTP 端口。
 * nextBase 是重启后的面板路径（/<路径>/）：与当前的 basePath 不同时，留在原地也要换到新路径，旧路径重启后就 404 了。
 * s 为 null（面板 HTTPS 的设置没读到）时只看路径。
 */
export function restartTarget(
  s: Pick<PanelHttps, 'cert_id' | 'port' | 'domain' | 'active_port' | 'http_port' | 'restart_required' | 'state'> | null,
  loc: PageLocation,
  basePath: string,
  nextBase = basePath,
): string | null {
  if (s?.restart_required) {
    if (s.cert_id !== 0) {
      const host = isWildcard(s.domain) ? (coveredBy(loc.hostname, s.domain) ? loc.hostname : '') : s.domain.trim()
      if (host) return `https://${host}${portSuffix(s.port, 443)}${nextBase}`
    }
    if (viaPanelHttps(s, loc)) return `http://${loc.hostname}${portSuffix(s.http_port, 80)}${nextBase}`
  }
  return nextBase === basePath ? null : `${loc.protocol}//${loc.hostname}${loc.port ? `:${loc.port}` : ''}${nextBase}`
}

/**
 * 每隔 intervalMs 试一次 probe，成功就返回 true，超过 timeoutMs 返回 false。先等 delayMs：
 * 刚回 202 时旧进程可能还在收尾、仍会答复，不能当成新进程起来了。
 */
export async function waitUntil(
  probe: () => Promise<boolean>,
  { delayMs, intervalMs, timeoutMs }: { delayMs: number; intervalMs: number; timeoutMs: number },
  sleep: (ms: number) => Promise<void> = (ms) => new Promise((r) => setTimeout(r, ms)),
  now: () => number = Date.now,
): Promise<boolean> {
  const deadline = now() + timeoutMs
  await sleep(delayMs)
  for (;;) {
    if (await probe().catch(() => false)) return true
    if (now() >= deadline) return false
    await sleep(intervalMs)
  }
}
