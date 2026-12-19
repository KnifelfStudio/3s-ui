import { describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import type { PanelUpdateResult, PanelVersion } from '../api/panel'
import { RESTART_TIMEOUT_MS, bannerVisible, loadDismissed, reasonText, resultText, saveDismissed, updateOutcome } from './panelUpdate'

const view = (over: Partial<PanelVersion>): PanelVersion => ({
  version: '1.0.0',
  deploy: 'systemd',
  repo: 'KnifelfStudio/cantabox',
  latest: { version: '1.1.0', tag: 'v1.1.0', published_at: '', asset: 'cantabox-linux-amd64.tar.gz', size: 1, has_digest: true },
  newer: true,
  can_update: true,
  reason: '',
  check_error: '',
  checked_at: '',
  op: null,
  last: null,
  ...over,
})

const result = (over: Partial<PanelUpdateResult>): PanelUpdateResult => ({ from: '1.0.0', to: '1.1.0', ok: true, code: '', message: '', at: 't2', ...over })

describe('bannerVisible', () => {
  it.each([
    ['newer', view({}), '', true],
    ['dismissed this version', view({}), '1.1.0', false],
    ['dismissed an older one', view({}), '1.0.5', true],
    ['up to date', view({ newer: false }), '', false],
    ['nothing known', view({ latest: null, newer: false }), '', false],
    ['not loaded', null, '', false],
  ])('%s', (_, v, dismissed, want) => {
    expect(bannerVisible(v, dismissed)).toBe(want)
  })
})

describe('dismissed storage', () => {
  it('round-trips', () => {
    const m = new Map<string, string>()
    const store = () => ({ getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) })
    expect(loadDismissed(store)).toBe('')
    saveDismissed('1.1.0', store)
    expect(loadDismissed(store)).toBe('1.1.0')
  })
  it('survives a storage that throws', () => {
    const broken = () => {
      throw new Error('denied')
    }
    expect(loadDismissed(broken)).toBe('')
    expect(() => saveDismissed('1.1.0', broken)).not.toThrow()
  })
})

describe('updateOutcome', () => {
  const track = { target: '1.1.0', prevAt: 't1', seenMs: 1000 }
  it.each([
    ['still downloading', view({ op: { target: '1.1.0', stage: 'downloading', started_at: '' } }), 1000 + RESTART_TIMEOUT_MS * 2, 'waiting'],
    ['restarting, no answer', null, 2000, 'waiting'],
    // 新版本已经在跑、版本号变了，但还没确认：可能还会被回滚。
    ['new version up, not confirmed', view({ version: '1.1.0', last: result({ at: 't1' }) }), 2000, 'waiting'],
    ['confirmed', view({ version: '1.1.0', last: result({}) }), 2000, 'ok'],
    ['rolled back', view({ last: result({ ok: false, code: 'rolled_back', message: 'exit status 1' }) }), 2000, 'failed'],
    ['failed before the swap', view({ last: result({ ok: false, code: 'update_failed' }) }), 2000, 'failed'],
    ['a result for another version', view({ last: result({ to: '1.0.9' }) }), 2000, 'waiting'],
    ['gone too long', null, 1001 + RESTART_TIMEOUT_MS, 'timeout'],
  ] as const)('%s', (_, v, now, want) => {
    expect(updateOutcome(track, v, now)).toBe(want)
  })
})

describe('texts', () => {
  it('result', () => {
    expect(resultText(result({}))).toBe('已从 1.0.0 更新到 1.1.0')
    expect(resultText(result({ ok: false, code: 'rolled_back', message: 'boom' }))).toContain('已自动回到 1.0.0：boom')
    expect(resultText(result({ ok: false, code: 'update_failed', message: 'sha256 mismatch' }))).toContain('没有做任何改动：sha256 mismatch')
  })
  it('unknown reason keeps the code', () => {
    expect(reasonText('docker')).toContain('宿主机')
    expect(reasonText('weird')).toContain('weird')
  })
  it('English', () => {
    setLocale('en')
    expect(resultText(result({}))).toBe('Updated from 1.0.0 to 1.1.0')
    expect(reasonText('weird')).toBe('One-click update unavailable (weird)')
    setLocale('zh-CN')
  })
})
