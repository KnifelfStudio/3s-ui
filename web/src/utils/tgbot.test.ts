// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { TgBot, TgBotState } from '../api/tgbot'
import { setLocale } from '../i18n'
import { addId, parseChatId, tgbotCanSave, tgbotDirty, tgbotErrorText, tgbotProblem, tgbotStatus } from './tgbot'

const bot = (enabled: boolean, ids: number[], state: TgBotState = 'running', tokenReady = true): TgBot => ({
  enabled,
  allowed_chat_ids: ids,
  max_allowed: 5,
  token_ready: tokenReady,
  status: { state, last_error: state === 'rejected' ? 'telegram: 401 Unauthorized' : '', last_error_at: null, last_poll_at: null, last_command_at: null },
})

describe('parseChatId', () => {
  it.each([
    ['', 0, ''],
    [' 123456789 ', 123456789, ''],
    ['-1001234', 0, '群组和频道（负数 ID）不支持，只填私聊的用户 ID'],
    ['12a', 0, '应为数字'],
    ['1.5', 0, '应为数字'],
    ['0', 0, '不是有效的用户 ID'],
    ['9007199254740991', 9007199254740991, ''],
    ['9007199254740992', 0, '不是有效的用户 ID'],
    ['12345678901234567', 0, '应为数字'],
  ])('%s', (text, id, error) => {
    expect(parseChatId(text)).toEqual({ id, error })
  })
})

describe('addId', () => {
  it('keeps the list sorted and unique', () => {
    expect(addId([5, 9], 7)).toEqual([5, 7, 9])
    expect(addId([5, 9], 9)).toEqual([5, 9])
  })
})

describe('tgbotDirty', () => {
  it.each([
    // saved, form, 有改动
    [bot(false, []), { enabled: true, ids: [1] }, true],
    [bot(false, [1]), { enabled: false, ids: [1, 2] }, true], // 关着时改名单
    [bot(true, [1]), { enabled: true, ids: [1] }, false],
    [bot(true, [1]), { enabled: true, ids: [1, 2] }, true], // 加人
    [bot(true, [1, 2]), { enabled: true, ids: [2] }, true], // 删人
    [bot(true, [1]), { enabled: false, ids: [1] }, true], // 关掉
  ] as const)('%o → %o', (saved, form, dirty) => {
    expect(tgbotDirty(saved, { ...form, ids: [...form.ids] })).toBe(dirty)
  })
})

describe('tgbotProblem / tgbotCanSave', () => {
  it.each([
    [bot(false, []), { enabled: true, ids: [] }, '打开前至少添加一个 Chat ID', false],
    [bot(false, [], 'off', false), { enabled: true, ids: [1] }, '先在「通知」页保存 Telegram 通道（Bot Token），Bot 复用它', false],
    [bot(false, [], 'off', false), { enabled: false, ids: [1] }, '', true], // 关着时没有 Token 也能改名单
    [bot(false, []), { enabled: false, ids: [1, 2, 3, 4, 5, 6] }, '白名单至多 5 个', false],
    [bot(true, [1]), { enabled: true, ids: [1] }, '', false],
    [bot(true, [1], 'rejected'), { enabled: true, ids: [1] }, '', true], // 原样保存即重试
    [bot(true, [1], 'error'), { enabled: true, ids: [1] }, '', true],
  ] as const)('%o → %o', (saved, form, problem, canSave) => {
    const f = { ...form, ids: [...form.ids] }
    expect(tgbotProblem(saved, f)).toBe(problem)
    expect(tgbotCanSave(saved, f)).toBe(canSave)
  })
})

describe('tgbotStatus', () => {
  it.each([
    [bot(true, [1], 'running'), '运行中', ''],
    [bot(true, [1], 'starting'), '正在连接', ''],
    [bot(false, [1], 'running'), '未启用', ''],
    [bot(true, [1], 'rejected'), 'Token 无效', 'telegram: 401 Unauthorized'],
  ])('%o', (s, label, inDetail) => {
    const got = tgbotStatus(s)
    expect(got.label).toBe(label)
    expect(got.detail).toContain(inDetail)
  })
})

describe('tgbotErrorText', () => {
  it('explains the missing token', () => {
    expect(tgbotErrorText(new ApiError(400, 'notify_not_configured', 'x'))).toContain('Bot Token')
  })
})

describe('in English', () => {
  it('translates errors and states', () => {
    setLocale('en')
    try {
      expect(parseChatId('-100').error).toBe('Groups and channels (negative IDs) are not supported; only add the user ID of a private chat')
      expect(tgbotStatus(bot(true, [1], 'rejected')).detail).toContain('Telegram rejected the Bot Token')
      expect(tgbotStatus(bot(false, [])).label).toBe('Off')
    } finally {
      setLocale('zh-CN')
    }
  })
})
