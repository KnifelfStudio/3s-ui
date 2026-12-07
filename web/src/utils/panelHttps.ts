import type { Settings } from '../api/settings'
import { t } from '../i18n'

/** 端口是缺省的（https 443、http 80）时地址里不写。 */
const portSuffix = (port: number, standard: number) => (port === standard ? '' : `:${port}`)

export const validPort = (p: number | null): p is number => p !== null && Number.isInteger(p) && p >= 1 && p <= 65535

/** IPv6 字面量放进地址要加方括号。 */
const hostText = (domain: string) => (domain.includes(':') ? `[${domain}]` : domain)

/** 面板的访问地址：基础域名加端口加面板路径。面板在用证书时是 https，否则是 http（同一个端口两者都能连，证书没有时只有明文）。 */
export function panelUrl(domain: string, port: number, basePath: string, https: boolean): string {
  return `${https ? 'https' : 'http'}://${hostText(domain.trim())}${portSuffix(port, https ? 443 : 80)}${basePath}`
}

/** HTTPS 状态的文字与颜色。 */
export function httpsStatus(s: Settings['https']): { label: string; color: string; detail: string } {
  switch (s.state) {
    case 'on':
      return s.error
        ? { label: t('settings.https.states.onError'), color: 'warning', detail: t('settings.https.onErrorDetail', { error: s.error }) }
        : { label: t('settings.https.states.on'), color: 'success', detail: '' }
    case 'error':
      return { label: t('settings.https.states.error'), color: 'error', detail: t('settings.https.errorDetail', { error: s.error || t('settings.https.unknownReason') }) }
    case 'no_cert':
      return { label: t('settings.https.states.noCert'), color: 'warning', detail: '' }
    default:
      return { label: t('settings.https.states.off'), color: 'secondary', detail: '' }
  }
}

/** 当前页面的地址里用到的几项（window.location 满足）。 */
export type PageLocation = Pick<Location, 'protocol' | 'hostname' | 'port'>

/**
 * 重启面板之后页面该去的地址；null 表示留在当前地址。端口与面板路径是保存之后重启才生效的：
 * 端口变了（没被 -listen 锁定）就换到同一主机的新端口，协议不变（同一个端口明文与 HTTPS 都能连）；
 * nextBase 是重启后的面板路径（/<路径>/）：与当前的 basePath 不同时，留在原地也要换到新路径，旧路径重启后就 404 了。
 * s 为 null（设置没读到）时只看路径。
 */
export function restartTarget(
  s: Pick<Settings, 'port' | 'active_port' | 'port_locked'> | null,
  loc: PageLocation,
  basePath: string,
  nextBase = basePath,
): string | null {
  const port = s && !s.port_locked && s.port !== s.active_port ? s.port : null
  if (port === null && nextBase === basePath) return null
  const suffix = port !== null ? portSuffix(port, loc.protocol === 'https:' ? 443 : 80) : loc.port ? `:${loc.port}` : ''
  return `${loc.protocol}//${loc.hostname}${suffix}${nextBase}`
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
