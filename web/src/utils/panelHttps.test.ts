// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import { httpsStatus, panelUrl, restartTarget, validPort, waitUntil } from './panelHttps'

describe('panelUrl', () => {
  it.each([
    ['panel.example.com', 9527, '/p/', true, 'https://panel.example.com:9527/p/'],
    [' panel.example.com ', 9527, '/p/', false, 'http://panel.example.com:9527/p/'],
    ['panel.example.com', 443, '/p/', true, 'https://panel.example.com/p/'],
    ['panel.example.com', 80, '/p/', false, 'http://panel.example.com/p/'],
    ['panel.example.com', 80, '/p/', true, 'https://panel.example.com:80/p/'],
    ['2001:db8::1', 9527, '/p/', false, 'http://[2001:db8::1]:9527/p/'],
  ])('%s:%d https=%s', (domain, port, base, https, want) => {
    expect(panelUrl(domain, port, base, https)).toBe(want)
  })
})

describe('httpsStatus', () => {
  it.each([
    [{ state: 'off', cert_domain: '', error: '' }, '未设置域名', ''],
    [{ state: 'no_cert', cert_domain: '', error: '' }, '没有证书', ''],
    [{ state: 'on', cert_domain: 'a.example.com', error: '' }, 'HTTPS 已启用', ''],
    [{ state: 'on', cert_domain: 'a.example.com', error: 'open c.crt: no such file' }, 'HTTPS 已启用，证书读取失败', '新证书读不出来，仍在使用上一份：open c.crt: no such file'],
    [{ state: 'error', cert_domain: 'a.example.com', error: 'bad pair' }, 'HTTPS 未能启用', '面板目前只有明文可用：bad pair'],
    [{ state: 'error', cert_domain: 'a.example.com', error: '' }, 'HTTPS 未能启用', '面板目前只有明文可用：原因未知，见面板日志'],
  ] as const)('%o', (s, label, detail) => {
    const got = httpsStatus(s)
    expect(got.label).toBe(label)
    expect(got.detail).toBe(detail)
  })
})

describe('validPort', () => {
  it.each([
    [9527, true],
    [1, true],
    [65535, true],
    [0, false],
    [65536, false],
    [1.5, false],
    [null, false],
  ])('%s', (p, want) => {
    expect(validPort(p)).toBe(want)
  })
})

describe('restartTarget', () => {
  const same = { port: 9527, active_port: 9527, port_locked: false }
  const http = { protocol: 'http:', hostname: '203.0.113.7', port: '9527' }
  const https = (port: string, hostname = 'panel.example.com') => ({ protocol: 'https:', hostname, port })
  it.each([
    ['nothing pending', same, http, null],
    ['port changed, keeps the protocol', { ...same, port: 9000 }, http, 'http://203.0.113.7:9000/p/'],
    ['port changed over HTTPS', { ...same, port: 9000 }, https('9527'), 'https://panel.example.com:9000/p/'],
    ['port changed to the standard one', { ...same, port: 443 }, https('9527'), 'https://panel.example.com/p/'],
    ['port changed to 80 over HTTP', { ...same, port: 80 }, http, 'http://203.0.113.7/p/'],
    ['a locked port is not changed by the setting', { ...same, port: 9000, port_locked: true }, http, null],
    ['no settings', null, http, null],
  ] as const)('%s', (_, s, loc, want) => {
    expect(restartTarget(s, loc, '/p/')).toBe(want)
  })

  it.each([
    ['path only, stays on the page origin', same, http, 'http://203.0.113.7:9527/q/'],
    ['path only, default port', null, https(''), 'https://panel.example.com/q/'],
    ['path and port together', { ...same, port: 9000 }, http, 'http://203.0.113.7:9000/q/'],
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
  it('uses English labels', () => {
    setLocale('en')
    try {
      expect(httpsStatus({ state: 'error', cert_domain: '', error: '' }).detail).toBe('The panel is plain HTTP only now: unknown reason, see the panel log')
    } finally {
      setLocale('zh-CN')
    }
  })
})
