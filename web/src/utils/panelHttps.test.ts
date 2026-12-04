// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import { panelHttpsCanSave, panelHttpsChanged, panelHttpsStatus, panelHttpsUrl, restartTarget, waitUntil } from './panelHttps'

describe('panelHttpsUrl', () => {
  it.each([
    ['panel.example.com', 23456, '/k3j2abcd/', { url: 'https://panel.example.com:23456/k3j2abcd/', exact: true }],
    [' panel.example.com ', 1, '/p/', { url: 'https://panel.example.com:1/p/', exact: true }],
    ['panel.example.com', 443, '/p/', { url: 'https://panel.example.com/p/', exact: true }],
    ['*.example.com', 23456, '/k3j2abcd/', { url: 'https://<主机名>.example.com:23456/k3j2abcd/', exact: false }],
  ])('%s', (domain, port, base, want) => {
    expect(panelHttpsUrl(domain, port, base)).toEqual(want)
  })
})

describe('panelHttpsStatus', () => {
  it.each([
    [{ state: 'off', error: '' }, '未启用', ''],
    [{ state: 'on', error: '' }, '已启用', ''],
    [{ state: 'on', error: 'open c.crt: no such file' }, '已启用，证书读取失败', '新证书读不出来，仍在使用上一份：open c.crt: no such file'],
    [{ state: 'error', error: 'port busy' }, '未能启用', '面板目前只有 HTTP：port busy'],
    [{ state: 'error', error: '' }, '未能启用', '面板目前只有 HTTP：原因未知，见面板日志'],
  ] as const)('%o', (s, label, detail) => {
    const got = panelHttpsStatus(s)
    expect(got.label).toBe(label)
    expect(got.detail).toBe(detail)
  })
})

describe('panelHttpsChanged / panelHttpsCanSave', () => {
  it.each([
    // saved, 选的证书, 端口, 有改动, 能保存
    [{ cert_id: 0, port: 443 }, 0, 443, false, false],
    [{ cert_id: 0, port: 443 }, 0, 8443, false, false], // 关着时端口不算
    [{ cert_id: 0, port: 443 }, 3, 443, true, true],
    [{ cert_id: 3, port: 443 }, 3, 443, false, false],
    [{ cert_id: 3, port: 443 }, 3, 8443, true, true],
    [{ cert_id: 3, port: 443 }, 3, null, true, false],
    [{ cert_id: 3, port: 443 }, 3, 70000, true, false],
    [{ cert_id: 3, port: 443 }, 0, null, true, true],
    [{ cert_id: 3, port: 443 }, 4, 443, true, true],
  ] as const)('%o → %d:%s', (saved, certId, port, changed, canSave) => {
    expect(panelHttpsChanged(saved, certId, port)).toBe(changed)
    expect(panelHttpsCanSave(saved, certId, port)).toBe(canSave)
  })
})

describe('restartTarget', () => {
  const base = { cert_id: 3, port: 443, domain: 'panel.example.com', active_port: 443, http_port: 9527, restart_required: true, state: 'off' } as const
  const http = { protocol: 'http:', hostname: '203.0.113.7', port: '9527' }
  const https = (port: string, hostname = 'panel.example.com') => ({ protocol: 'https:', hostname, port })
  it.each([
    ['nothing pending', { ...base, restart_required: false }, http, null],
    ['turned on from HTTP', base, http, 'https://panel.example.com/p/'],
    ['custom port', { ...base, port: 8443 }, http, 'https://panel.example.com:8443/p/'],
    ['port changed while on it', { ...base, port: 8443, state: 'on' }, https(''), 'https://panel.example.com:8443/p/'],
    ['wildcard uses the current host', { ...base, domain: '*.example.com' }, https('', 'a.example.com'), 'https://a.example.com/p/'],
    ['wildcard cannot cover the host', { ...base, domain: '*.example.com' }, http, null],
    ['wildcard covers one level only', { ...base, domain: '*.example.com' }, https('', 'a.b.example.com'), null],
    ['turned off while on it', { ...base, cert_id: 0, domain: '', state: 'on' }, https(''), 'http://panel.example.com:9527/p/'],
    ['turned off while on it, custom port', { ...base, cert_id: 0, domain: '', state: 'on', active_port: 8443 }, https('8443'), 'http://panel.example.com:9527/p/'],
    ['turned off from HTTP', { ...base, cert_id: 0, domain: '', state: 'on' }, http, null],
    ['turned off behind a proxy on another port', { ...base, cert_id: 0, domain: '', state: 'on', active_port: 8443 }, https(''), null],
  ] as const)('%s', (_, s, loc, want) => {
    expect(restartTarget(s, loc, '/p/')).toBe(want)
  })

  it.each([
    ['path only, stays on the page origin', { ...base, restart_required: false }, http, 'http://203.0.113.7:9527/q/'],
    ['path only, default port', null, https(''), 'https://panel.example.com/q/'],
    ['path and HTTPS together', base, http, 'https://panel.example.com/q/'],
    ['path and HTTPS off together', { ...base, cert_id: 0, domain: '', state: 'on' }, https(''), 'http://panel.example.com:9527/q/'],
  ] as const)('panel path changed: %s', (_, s, loc, want) => {
    expect(restartTarget(s, loc, '/p/', '/q/')).toBe(want)
  })
})

describe('waitUntil', () => {
  // 假时钟：sleep 只推进时间。
  const clock = () => {
    let t = 0
    return { now: () => t, sleep: async (ms: number) => void (t += ms) }
  }
  const opts = { delayMs: 1000, intervalMs: 1000, timeoutMs: 5000 }

  it('waits first, then returns once the probe succeeds; a throwing probe counts as not yet', async () => {
    const c = clock()
    const seen: number[] = []
    const probe = async () => {
      seen.push(c.now())
      if (seen.length === 1) throw new Error('connection refused')
      return seen.length === 3
    }
    expect(await waitUntil(probe, opts, c.sleep, c.now)).toBe(true)
    expect(seen).toEqual([1000, 2000, 3000])
  })

  it('gives up after the timeout', async () => {
    const c = clock()
    expect(await waitUntil(async () => false, opts, c.sleep, c.now)).toBe(false)
    expect(c.now()).toBe(5000)
  })
})

describe('in English', () => {
  it('uses an English placeholder and labels', () => {
    setLocale('en')
    try {
      expect(panelHttpsUrl('*.example.com', 1, '/p/')).toEqual({ url: 'https://<hostname>.example.com:1/p/', exact: false })
      expect(panelHttpsStatus({ state: 'error', error: '' }).detail).toBe('The panel only has HTTP now: unknown reason, see the panel log')
    } finally {
      setLocale('zh-CN')
    }
  })
})
