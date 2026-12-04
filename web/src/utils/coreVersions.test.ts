// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import type { CoreRelease, VersionResult } from '../api/core'
import { canDelete, installBlocker, needsAcceptance, opProgressText, resultText, sourceText, splitVersionId, visibleReleases } from './coreVersions'

describe('splitVersionId', () => {
  it.each([
    ['1.14.4+0123abcd', { version: '1.14.4', build: '0123abcd' }],
    ['1.15.0-beta.3+ffffffff', { version: '1.15.0-beta.3', build: 'ffffffff' }],
    ['1.14.4', { version: '1.14.4', build: '' }],
    ['', { version: '', build: '' }],
  ])('%s', (id, want) => {
    expect(splitVersionId(id)).toEqual(want)
  })
})

describe('sourceText', () => {
  it.each([
    ['upload', '上传'],
    ['adopted', '原有核心'],
    ['github:SagerNet/sing-box', 'GitHub SagerNet/sing-box'],
    ['other', 'other'],
  ])('%s', (source, want) => {
    expect(sourceText(source)).toBe(want)
  })
})

const rel = (over: Partial<CoreRelease>): CoreRelease => ({
  version: '1.14.5',
  tag: 'v1.14.5',
  prerelease: false,
  published_at: '2026-01-01T00:00:00Z',
  asset: 'sing-box-1.14.5-linux-amd64.tar.gz',
  size: 1,
  has_digest: true,
  newer: true,
  installed: false,
  ...over,
})

describe('visibleReleases', () => {
  const list = [rel({ version: '1.15.0-beta.1', prerelease: true }), rel({}), rel({ version: '1.14.4' })]
  it('hides prereleases by default', () => {
    expect(visibleReleases(list, false).map((r) => r.version)).toEqual(['1.14.5', '1.14.4'])
  })
  it('shows them when asked', () => {
    expect(visibleReleases(list, true)).toHaveLength(3)
  })
})

describe('installBlocker', () => {
  it.each([
    [rel({}), ''],
    [rel({ asset: '' }), '没有适用于 linux/amd64 的资产'],
    [rel({ has_digest: false }), 'GitHub 没有给出 sha256，无法校验，请自己下载核对后上传'],
  ])('%o', (r, want) => {
    expect(installBlocker(r, 'linux', 'amd64')).toBe(want)
  })
})

describe('opProgressText', () => {
  it.each([
    [{ kind: 'install', target: '1.14.5', stage: 'downloading' }, '正在下载 1.14.5…'],
    [{ kind: 'upload', target: '', stage: 'verifying' }, '正在校验上传的核心…'],
    [{ kind: 'rollback', target: '1.14.4', stage: 'switching' }, '正在切换到 1.14.4（按新核心生成配置、检查并重启，失败会自动回到原来的版本）…'],
  ] as const)('%o', (op, want) => {
    expect(opProgressText({ ...op, started_at: '' })).toBe(want)
  })
})

describe('resultText', () => {
  const base: VersionResult = { kind: 'install', target: '1.14.5', id: '1.14.5+0123abcd', ok: true, code: '', message: '', started_at: '', finished_at: '' }
  it.each([
    [base, '安装成功，当前核心是 1.14.5。'],
    [{ ...base, kind: 'rollback', id: '1.14.4+0123abcd' }, '已回滚到 1.14.4。'],
    [{ ...base, kind: 'upload', target: '', ok: false, id: '', code: 'invalid_input', message: 'no sing-box in the package' }, '上传失败：输入无效：no sing-box in the package'],
    [{ ...base, ok: false, code: 'core_start_failed', message: 'exit 1' }, '安装 1.14.5 失败：核心没能正常启动：exit 1'],
    [
      { ...base, ok: false, code: 'core_no_stats', message: 'x' },
      '1.14.5 已安装，但它没有编译 with_v2ray_api，所以没有切换过去。要换上它（流量统计将不可用），在已安装列表里点「切换」并勾选接受。',
    ],
  ] as const)('%o', (r, want) => {
    expect(resultText(r)).toBe(want)
  })
})

describe('needsAcceptance / canDelete', () => {
  it('asks for acceptance only without stats', () => {
    expect(needsAcceptance({ v2ray_api: false })).toBe(true)
    expect(needsAcceptance({ v2ray_api: true })).toBe(false)
  })
  it.each([
    ['a', 'a', 'b', false],
    ['b', 'a', 'b', false],
    ['c', 'a', 'b', true],
    ['c', '', '', true],
  ])('%s (current %s, previous %s)', (id, cur, prev, want) => {
    expect(canDelete(id, cur, prev)).toBe(want)
  })
})

describe('English', () => {
  it('progress and result', () => {
    setLocale('en')
    expect(opProgressText({ kind: 'install', target: '1.14.5', stage: 'downloading', started_at: '' })).toBe('Downloading 1.14.5…')
    expect(opProgressText({ kind: 'upload', target: '', stage: 'verifying', started_at: '' })).toBe('Verifying the uploaded core…')
    expect(sourceText('upload')).toBe('Uploaded')
    setLocale('zh-CN')
  })
})
