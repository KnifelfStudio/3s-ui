// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import type { Cert } from '../api/certs'
import { ApiError } from '../api/client'
import {
  acmeReady,
  bindableCerts,
  canRenew,
  certCovers,
  certMatch,
  certMatchHint,
  certProblem,
  challengeText,
  clearProviderErrorText,
  createErrorText,
  credentialsBody,
  credentialsReady,
  daysLeft,
  defaultProvider,
  deleteCertErrorText,
  effectiveChallenge,
  EXPIRY_CLASS,
  expiryLevel,
  expiryText,
  isWildcard,
  lastResultText,
  needsPolling,
  newCertBody,
  pemHint,
  renewErrorText,
  renewOutcome,
  uploadErrorText,
} from './certs'
import { toneTextClass } from './tone'

const cert = (over: Partial<Cert>): Cert => ({
  id: 1,
  domain: 'a.example.com',
  source: 'acme',
  names: ['a.example.com'],
  challenge: 'http-01',
  provider: '',
  status: 'issued',
  not_after: null,
  cert_file: '',
  key_file: '',
  last_result: '',
  last_error: '',
  last_result_at: null,
  created_at: '2026-01-01T00:00:00Z',
  renewing: false,
  ...over,
})

describe('needsPolling', () => {
  it.each([
    [[], false],
    [['issued', 'failed'], false],
    [['issued', 'pending'], true],
    [['issuing'], true],
  ] as const)('%j', (statuses, want) => {
    expect(needsPolling(statuses.map((status) => cert({ status })))).toBe(want)
  })

  it('手动续签进行中也要轮询，直到结果出来', () => {
    expect(needsPolling([cert({ status: 'issued', renewing: true })])).toBe(true)
  })
})

describe('canRenew', () => {
  it.each([
    [{ source: 'acme', status: 'issued', renewing: false }, true],
    [{ source: 'acme', status: 'failed', renewing: false }, true], // 首次申请失败：立即重试
    [{ source: 'acme', status: 'issued', renewing: true }, false],
    [{ source: 'acme', status: 'pending', renewing: false }, false],
    [{ source: 'acme', status: 'issuing', renewing: false }, false],
    [{ source: 'custom', status: 'issued', renewing: false }, false], // 上传的用替换
  ] as const)('%j → %s', (c, want) => {
    expect(canRenew(c)).toBe(want)
  })
})

describe('renewOutcome', () => {
  const before = cert({ last_result: 'ok', last_result_at: '2026-01-01T00:00:00Z' })
  it.each([
    ['续签中', cert({ renewing: true }), null],
    ['失败重试后在签发中', cert({ status: 'issuing' }), null],
    ['失败重试后在等待', cert({ status: 'pending' }), null],
    ['成功', cert({ last_result: 'ok', last_result_at: '2026-02-01T00:00:00Z', not_after: '2026-05-01T00:00:00Z' }), { ok: true, text: expect.stringContaining('已续签，新到期时间') }],
    ['失败', cert({ last_result: 'error', last_error: 'rate limited', last_result_at: '2026-02-01T00:00:00Z' }), { ok: false, text: '续签失败：rate limited' }],
    ['还没有新结果（发起之前的快照）', cert({ last_result: 'ok', last_result_at: '2026-01-01T00:00:00Z' }), null],
  ])('%s', (_, after, want) => {
    expect(renewOutcome(before, after)).toEqual(want)
  })
})

describe('lastResultText', () => {
  it.each([
    [{ source: 'acme', last_result: '' }, ''],
    [{ source: 'acme', last_result: 'ok' }, '最近一次签发或续签：成功'],
    [{ source: 'acme', last_result: 'error' }, '最近一次签发或续签：失败'],
    [{ source: 'custom', last_result: 'ok' }, '最近一次上传或替换：'],
  ] as const)('%j', (over, want) => {
    const text = lastResultText(cert({ ...over, last_result_at: '2026-02-01T00:00:00Z' }))
    if (want) expect(text).toContain(want)
    else expect(text).toBe('')
  })
})

describe('pemHint', () => {
  const certPem = '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----'
  const keyPem = '-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----'
  const ecKey = '-----BEGIN EC PARAMETERS-----\nBgg=\n-----END EC PARAMETERS-----\n-----BEGIN EC PRIVATE KEY-----\nMHc\n-----END EC PRIVATE KEY-----'
  const encrypted = '-----BEGIN ENCRYPTED PRIVATE KEY-----\nMIIF\n-----END ENCRYPTED PRIVATE KEY-----'
  it.each([
    ['', 'certificate', ''],
    [certPem, 'certificate', ''],
    [certPem + '\n' + certPem, 'certificate', ''],
    ['hello', 'certificate', '看起来不是 PEM'],
    ['-----BEGIN CERTIFICATE-----\nMIIB', 'certificate', '看起来不是 PEM'], // 没有结尾，多半是没复制全
    [keyPem, 'certificate', '混进了私钥'], // 贴反了
    ['-----BEGIN X509 CRL-----\nMIIB\n-----END X509 CRL-----', 'certificate', '没有找到证书'],
    [certPem + '\n' + keyPem, 'certificate', '混进了私钥'],
    ['', 'key', ''],
    [keyPem, 'key', ''],
    [ecKey, 'key', ''],
    ['-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----', 'key', ''],
    [encrypted, 'key', '带口令'],
    ['-----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\n\nabc\n-----END RSA PRIVATE KEY-----', 'key', '带口令'],
    [certPem, 'key', '看起来是证书'],
    ['junk', 'key', '看起来不是 PEM'],
  ] as const)('%j as %s', (text, kind, want) => {
    const got = pemHint(text, kind)
    if (want) expect(got).toContain(want)
    else expect(got).toBe('')
  })
})

describe('uploadErrorText / renewErrorText', () => {
  it.each([
    [uploadErrorText(new ApiError(409, 'conflict', 'exists')), '这个域名已经有证书了'],
    [uploadErrorText(new ApiError(400, 'invalid_input', 'the certificate expired at 2026-01-01T00:00:00Z')), '证书无效：the certificate expired at 2026-01-01T00:00:00Z'],
    [uploadErrorText(new ApiError(413, 'too_large', '')), '内容太大'],
    [renewErrorText(new ApiError(409, 'conflict', 'busy')), '正在签发或续签'],
    [renewErrorText(new ApiError(400, 'acme_not_configured', '')), 'ACME 设置'],
  ])('%s', (got, want) => {
    expect(got).toContain(want)
  })
})

describe('acmeReady', () => {
  it.each([
    [{ email: 'a@b.c', agreed: true }, true],
    [{ email: 'a@b.c', agreed: false }, false],
    [{ email: '  ', agreed: true }, false],
    [{ email: '', agreed: false }, false],
  ])('%j', (s, want) => {
    expect(acmeReady(s)).toBe(want)
  })
})

describe('daysLeft / expiryText', () => {
  const now = Date.parse('2026-03-01T00:00:00Z')
  it.each([
    ['2026-03-31T00:00:00Z', 30],
    ['2026-03-01T12:00:00Z', 0],
    ['2026-02-28T12:00:00Z', -1],
  ])('daysLeft %s', (iso, want) => {
    expect(daysLeft(iso, now)).toBe(want)
  })

  it.each([
    [null, 'none'],
    ['2026-02-28T00:00:00Z', 'expired'],
    ['2026-03-01T00:00:00Z', 'expired'], // 到期那一刻就算过期
    ['2026-03-01T00:00:01Z', 'soon'],
    ['2026-03-31T00:00:00Z', 'soon'], // 30 天内
    ['2026-04-01T00:00:00Z', 'ok'],
  ] as const)('expiryLevel %s → %s', (iso, want) => {
    expect(expiryLevel(iso, now)).toBe(want)
  })

  // 到期颜色走 utils/tone 的映射，不再是旧的 .text-error / .text-warning；还早或没签发时不着色。
  it.each([
    ['expired', toneTextClass('error')],
    ['soon', toneTextClass('warning')],
    ['ok', ''],
    ['none', ''],
  ] as const)('EXPIRY_CLASS %s', (level, want) => {
    expect(EXPIRY_CLASS[level]).toBe(want)
  })

  it('formats', () => {
    expect(expiryText(null, now)).toBe('—')
    expect(expiryText('2026-03-31T00:00:00Z', now)).toContain('还剩 30 天')
    expect(expiryText('2026-03-01T12:00:00Z', now)).toContain('今天到期')
    expect(expiryText('2026-02-20T00:00:00Z', now)).toContain('已过期')
  })
})

describe('certProblem', () => {
  it.each([
    [{ status: 'failed', last_error: 'boom' }, { kind: 'failed', text: 'boom' }],
    [{ status: 'issued', last_error: 'renew boom' }, { kind: 'renewal', text: 'renew boom' }],
    [{ status: 'issued', last_error: '' }, null],
    [{ status: 'failed', last_error: '' }, null],
    [{ status: 'issuing', last_error: 'old' }, null],
  ] as const)('%j', (c, want) => {
    expect(certProblem(c)).toEqual(want)
  })
})

describe('createErrorText', () => {
  it.each([
    [new ApiError(409, 'conflict', 'domain exists'), 'a.example.com', '域名 a.example.com 已经有证书了'],
    // 泛域名不再有专门的提示：表单已锁定 DNS-01，其余输入错误沿用后端原话。
    [new ApiError(400, 'invalid_input', 'bad wildcard'), '*.*.example.com', '输入无效：bad wildcard'],
    [new ApiError(400, 'invalid_input', 'bad domain'), 'localhost', '输入无效：bad domain'],
    [new ApiError(400, 'acme_not_configured', ''), 'a.example.com', '申请证书前，请先在「ACME 设置」里填写邮箱并勾选同意服务条款'],
    [new ApiError(400, 'dns_provider_not_configured', ''), '*.example.com', '用 DNS-01 申请前，请先在「DNS 提供商」里保存该提供商的凭据'],
  ])('%s', (err, domain, want) => {
    expect(createErrorText(err, domain)).toBe(want)
  })
})

describe('isWildcard / effectiveChallenge', () => {
  it.each([
    ['*.example.com', 'http-01', true, 'dns-01'],
    ['  *.example.com ', 'http-01', true, 'dns-01'],
    ['*', 'http-01', false, 'http-01'], // 还没输完；后端会拒绝残缺的泛域名
    ['a.*.example.com', 'http-01', false, 'http-01'],
    ['a.example.com', 'http-01', false, 'http-01'],
    ['a.example.com', 'dns-01', false, 'dns-01'],
    ['', 'dns-01', false, 'dns-01'],
  ] as const)('%j chosen %s', (domain, chosen, wildcard, want) => {
    expect(isWildcard(domain)).toBe(wildcard)
    expect(effectiveChallenge(domain, chosen)).toBe(want)
  })
})

describe('defaultProvider', () => {
  it.each([
    [[], ''],
    [[{ id: 'a', configured: false }], 'a'],
    [[{ id: 'a', configured: false }, { id: 'b', configured: true }], 'b'],
    [[{ id: 'a', configured: true }, { id: 'b', configured: true }], 'a'],
  ])('%j', (providers, want) => {
    expect(defaultProvider(providers)).toBe(want)
  })
})

describe('newCertBody', () => {
  it.each([
    [' a.example.com ', 'dns-01', 'cloudflare', { domain: 'a.example.com', challenge: 'dns-01', provider: 'cloudflare' }],
    ['a.example.com', 'http-01', 'cloudflare', { domain: 'a.example.com', challenge: 'http-01' }],
    ['*.example.com', 'http-01', 'cloudflare', { domain: '*.example.com', challenge: 'dns-01', provider: 'cloudflare' }],
    ['*.example.com', 'dns-01', '', { domain: '*.example.com', challenge: 'dns-01' }],
  ] as const)('%j %s %j', (domain, chosen, provider, want) => {
    expect(newCertBody(domain, chosen, provider)).toEqual(want)
  })
})

describe('challengeText', () => {
  const providers = [{ id: 'cloudflare', name: 'Cloudflare' }]
  it.each([
    [{ challenge: 'http-01', provider: '' }, 'HTTP-01'],
    [{ challenge: 'dns-01', provider: 'cloudflare' }, 'DNS-01 · Cloudflare'],
    [{ challenge: 'dns-01', provider: 'gone' }, 'DNS-01 · gone'],
    [{ challenge: 'dns-01', provider: '' }, 'DNS-01'],
  ] as const)('%j', (c, want) => {
    expect(challengeText(c, providers)).toBe(want)
  })
})

describe('credentialsBody / credentialsReady', () => {
  const token = (set: boolean) => [{ id: 'api_token', required: true, set }]
  const withOptional = (set: boolean) => [...token(set), { id: 'zone', required: false, set: false }]
  it.each([
    // 首次保存：必填项要填
    [token(false), {}, {}, false],
    [token(false), { api_token: '   ' }, {}, false],
    [token(false), { api_token: ' t1 ' }, { api_token: 't1' }, true],
    [withOptional(false), { zone: 'z' }, { zone: 'z' }, false],
    // 已设置：留空即保持原值，不发送；什么都没填就没有可保存的
    [token(true), { api_token: '' }, {}, false],
    [withOptional(true), { api_token: '', zone: 'z' }, { zone: 'z' }, true],
    [token(true), { api_token: 't2' }, { api_token: 't2' }, true],
  ])('%j %j', (fields, values, body, ready) => {
    expect(credentialsBody(values)).toEqual(body)
    expect(credentialsReady(fields, values)).toBe(ready)
  })
})

describe('clearProviderErrorText', () => {
  it.each([
    [new ApiError(409, 'conflict', '1 certificate(s) still use this DNS provider'), '还有证书在用这个提供商做 DNS-01 验证，请先删除这些证书再清除凭据'],
    [new ApiError(404, 'dns_provider_not_found', ''), '这个 DNS 提供商不存在'],
  ])('%s', (err, want) => {
    expect(clearProviderErrorText(err)).toBe(want)
  })
})

describe('certCovers', () => {
  it.each([
    ['a.example.com', 'a.example.com', true],
    ['a.example.com', 'A.Example.com.', true], // 大小写与绝对域名的写法不影响
    ['a.example.com', 'b.example.com', false],
    ['*.example.com', 'a.example.com', true],
    ['*.example.com', 'example.com', false], // 泛域名不含根域名本身
    ['*.example.com', 'a.b.example.com', false], // 只覆盖一级
    ['*.example.com', 'aexample.com', false],
    ['*.a.example.com', 'x.a.example.com', true],
    ['example.com', 'www.example.com', false],
  ])('%s covers %s: %s', (domain, host, want) => {
    expect(certCovers(domain, host)).toBe(want)
  })
})

describe('certMatch', () => {
  it.each([
    ['*.example.com', 'node.example.com', 'ok'],
    ['*.example.com', 'example.com', 'mismatch'],
    ['a.example.com', 'b.example.com', 'mismatch'],
    ['a.example.com', '203.0.113.7', 'ip'],
    ['a.example.com', '2001:db8::1', 'ip'],
    ['a.example.com', '[2001:db8::1]', 'ip'], // URL 里取出的主机带方括号
    ['a.example.com', '', 'unknown'],
    ['a.example.com', '  ', 'unknown'],
  ] as const)('%s vs %j → %s', (domain, host, want) => {
    expect(certMatch([domain], host)).toBe(want)
  })

  it('多域名的证书看全部域名', () => {
    expect(certMatch(['a.example.com', '*.b.example.com'], 'x.b.example.com')).toBe('ok')
    expect(certMatch(['a.example.com', '*.b.example.com'], 'c.example.com')).toBe('mismatch')
  })

  it('只在对不上时给出提示', () => {
    const c = (domain: string, names = [domain]) => ({ domain, names })
    expect(certMatchHint(c('*.example.com'), 'node.example.com')).toBe('')
    expect(certMatchHint(c('a.example.com'), '')).toBe('')
    expect(certMatchHint(c('a.example.com'), 'b.example.com')).toContain('不覆盖节点地址 b.example.com')
    expect(certMatchHint(c('a.example.com', ['a.example.com', 'b.example.com']), 'b.example.com')).toBe('')
    expect(certMatchHint(c('a.example.com'), '203.0.113.7')).toContain('节点地址是 IP')
  })
})

describe('bindableCerts', () => {
  const list = [cert({ id: 1, status: 'issued' }), cert({ id: 2, status: 'pending' }), cert({ id: 3, status: 'failed' })]
  it.each([
    [null, [1]],
    [1, [1]],
    [3, [1, 3]], // 正在编辑的入站绑定的那张即使已不可用也要列出来
  ] as const)('current %j → %j', (current, want) => {
    expect(bindableCerts(list, current).map((c) => c.id)).toEqual(want)
  })
})

describe('deleteCertErrorText', () => {
  it.each([
    [
      new ApiError(409, 'conflict', 'the certificate is used by inbound(s) ["main"]'),
      '这张证书正在使用，请先换成别的证书（入站在入站页，面板 HTTPS 在设置页）：the certificate is used by inbound(s) ["main"]',
    ],
    [new ApiError(404, 'cert_not_found', ''), '这个证书不存在或已被删除'],
  ])('%s', (err, want) => {
    expect(deleteCertErrorText(err)).toBe(want)
  })
})
