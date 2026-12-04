// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { NotifyChannel, NotifyKind, NotifySettings } from '../api/notify'
import { setLocale } from '../i18n'
import {
  formFrom,
  initialValues,
  notifyBody,
  notifyChip,
  notifyDirty,
  destinationChanged,
  notifyProblems,
  parseThreshold,
  problemsClear,
  testErrorText,
} from './notify'

const telegram: NotifyChannel = {
  id: 'telegram',
  name: 'Telegram',
  help: '…',
  fields: [
    { id: 'bot_token', label: 'Bot Token', secret: true, required: true, hint: '' },
    { id: 'chat_id', label: 'Chat ID', secret: false, required: true, hint: '' },
  ],
}
const cpu: NotifyKind = { id: 'resource.cpu', name: 'CPU', description: '', threshold: { label: '阈值', unit: '%', min: 1, max: 100, multi: false } }
const certExp: NotifyKind = { id: 'cert.expiring', name: '证书', description: '', threshold: { label: '提前天数', unit: '天', min: 1, max: 365, multi: true } }
const crash: NotifyKind = { id: 'core.crash', name: '崩溃', description: '', threshold: null }

function saved(over: Partial<NotifySettings> = {}): NotifySettings {
  return {
    enabled: true,
    channel: 'telegram',
    config: { chat_id: '42' },
    set: { bot_token: true },
    configured: true,
    events: {
      'resource.cpu': { enabled: true, threshold: [90] },
      'cert.expiring': { enabled: true, threshold: [14, 7, 3] },
      'core.crash': { enabled: true, threshold: [] },
    },
    cooldown_minutes: 30,
    recovery: true,
    status: { last_sent_at: null, last_error: '', last_error_at: null, sent: 0, suppressed: 0, dropped: 0 },
    channels: [telegram],
    kinds: [cpu, certExp, crash],
    ...over,
  }
}

describe('formFrom / initialValues', () => {
  it('echoes plain fields, never secrets, and shows thresholds as text', () => {
    const f = formFrom(saved())
    expect(f.values).toEqual({ bot_token: '', chat_id: '42' })
    expect(f.events['cert.expiring']).toEqual({ enabled: true, threshold: '14, 7, 3' })
    expect(f.events['core.crash']).toEqual({ enabled: true, threshold: '' })
  })
  it('starts blank before anything is saved', () => {
    expect(initialValues(telegram, saved({ configured: false, config: { chat_id: 'stale' } }))).toEqual({ bot_token: '', chat_id: '' })
  })
})

describe('parseThreshold', () => {
  it.each([
    ['90', cpu, [90], ''],
    ['', cpu, [], '必填'],
    ['0', cpu, [0], '1–100 的整数'],
    ['80, 90', cpu, [80, 90], '只能填一个'],
    ['12.5', cpu, [12.5], '1–100 的整数'],
    ['14, 7，3', certExp, [14, 7, 3], ''],
    ['14 7 3', certExp, [14, 7, 3], ''],
    ['1,2,3,4,5,6', certExp, [1, 2, 3, 4, 5, 6], '最多 5 个'],
    ['x', crash, [], ''],
  ])('%s', (text, kind, values, error) => {
    expect(parseThreshold(text, kind)).toEqual({ values, error })
  })

  it('in English', () => {
    setLocale('en')
    try {
      expect(parseThreshold('0', cpu).error).toBe('an integer from 1 to 100')
      expect(parseThreshold('1,2,3,4,5,6', certExp).error).toBe('at most 5 values')
    } finally {
      setLocale('zh-CN')
    }
  })
})

describe('destinationChanged / notifyDirty', () => {
  it('is not changed by switches, thresholds and cooldown', () => {
    const s = saved()
    const f = formFrom(s)
    expect(destinationChanged(s, f, telegram)).toBe(false)
    expect(notifyDirty(s, f, telegram)).toBe(false)
    f.events['resource.cpu'].threshold = '80'
    f.cooldown = 10
    f.events['core.crash'].enabled = false
    expect(destinationChanged(s, f, telegram)).toBe(false)
    expect(notifyDirty(s, f, telegram)).toBe(true)
  })
  it('is changed when the destination changes or a secret is typed', () => {
    const s = saved()
    const f = formFrom(s)
    f.values.chat_id = '43'
    expect(destinationChanged(s, f, telegram)).toBe(true)
    const g = formFrom(s)
    g.values.bot_token = '1:abc'
    expect(destinationChanged(s, g, telegram)).toBe(true)
    expect(destinationChanged(saved({ configured: false }), formFrom(saved({ configured: false })), telegram)).toBe(true)
  })
})

describe('notifyProblems / notifyBody', () => {
  it('requires the token only when it is not set yet', () => {
    expect(problemsClear(notifyProblems(saved(), formFrom(saved()), telegram))).toBe(true)
    const fresh = saved({ configured: false, set: {} })
    expect(notifyProblems(fresh, formFrom(fresh), telegram).fields).toEqual({ bot_token: '必填', chat_id: '必填' })
  })
  it('flags bad thresholds and cooldown, but not for switched-off kinds', () => {
    const s = saved()
    const f = formFrom(s)
    f.events['resource.cpu'].threshold = '200'
    f.cooldown = 0
    expect(notifyProblems(s, f, telegram)).toMatchObject({ events: { 'resource.cpu': '1–100 的整数' }, cooldown: '1–1440 的整数' })
    f.events['resource.cpu'].enabled = false
    expect(notifyProblems(s, f, telegram).events).toEqual({})
    // 关着且不合格：沿用已保存的阈值。
    expect(notifyBody(f, s, telegram).events['resource.cpu']).toEqual({ enabled: false, threshold: [90] })
  })
  it('sends plain fields always, secrets only when typed', () => {
    const s = saved()
    const f = formFrom(s)
    f.events['cert.expiring'].threshold = '30, 7'
    expect(notifyBody(f, s, telegram)).toEqual({
      enabled: true,
      channel: 'telegram',
      config: { chat_id: '42' },
      events: { 'resource.cpu': { enabled: true, threshold: [90] }, 'cert.expiring': { enabled: true, threshold: [30, 7] }, 'core.crash': { enabled: true, threshold: [] } },
      cooldown_minutes: 30,
      recovery: true,
    })
    f.values.bot_token = ' 1:abc '
    expect(notifyBody(f, s, telegram).config).toEqual({ bot_token: '1:abc', chat_id: '42' })
  })
})

describe('notifyChip / testErrorText', () => {
  it('chip', () => {
    expect(notifyChip(saved({ enabled: false })).label).toBe('未启用')
    expect(notifyChip(saved()).color).toBe('success')
    expect(notifyChip(saved({ status: { ...saved().status, last_error: 'x' } })).color).toBe('error')
  })
  it('test errors', () => {
    expect(testErrorText(new ApiError(429, 'rate_limited', ''))).toContain('每分钟')
    expect(testErrorText(new ApiError(502, 'notify_failed', 'telegram: 400 Bad Request: chat not found'))).toContain('chat not found')
  })
})
