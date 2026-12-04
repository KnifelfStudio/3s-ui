// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import type { BackupSchedule, BackupTarget } from '../api/backup'
import {
  destinationChanged,
  formFrom,
  initialValues,
  problemsClear,
  runErrorText,
  scheduleBody,
  scheduleChip,
  scheduleDirty,
  scheduleProblems,
  type ScheduleForm,
} from './backupSchedule'

const local: BackupTarget = { id: 'local', name: '本地目录', remote: false, fields: [{ id: 'dir', label: '目录', secret: false, required: true, hint: '', options: [] }] }
const dav: BackupTarget = {
  id: 'webdav',
  name: 'WebDAV',
  remote: true,
  fields: [
    { id: 'url', label: '地址', secret: false, required: true, hint: '', options: [] },
    { id: 'username', label: '用户名', secret: false, required: false, hint: '', options: [] },
    { id: 'password', label: '密码', secret: true, required: true, hint: '', options: [] },
    { id: 'mode', label: '方式', secret: false, required: false, hint: '', options: ['a', 'b'] },
  ],
}

function saved(over: Partial<BackupSchedule> = {}): BackupSchedule {
  return {
    enabled: true,
    every_hours: 24,
    keep: 7,
    target: 'webdav',
    config: { url: 'https://dav/x/', username: 'me', mode: 'b' },
    set: { password: true },
    passphrase_set: true,
    configured: true,
    running: false,
    next_run_at: null,
    status: { last_run_at: null, last_ok_at: null, last_error: '', last_file: '', last_size: 0, files: 0 },
    targets: [dav, local],
    ...over,
  }
}

describe('initialValues / formFrom', () => {
  it('echoes the saved target, blanks secrets', () => {
    expect(initialValues(dav, saved())).toEqual({ url: 'https://dav/x/', username: 'me', password: '', mode: 'b' })
  })
  it('starts another target blank with option defaults', () => {
    expect(initialValues(dav, saved({ target: 'local', config: { dir: '/x' } }))).toEqual({ url: '', username: '', password: '', mode: 'a' })
  })
  it('falls back to the first target before anything is saved', () => {
    const f = formFrom(saved({ configured: false, target: 'nope', config: {} }))
    expect(f.target).toBe('webdav')
    expect(f.values).toEqual({ url: '', username: '', password: '', mode: 'a' })
  })
})

const form = (over: Partial<ScheduleForm> = {}): ScheduleForm => ({ ...formFrom(saved()), ...over })

describe('scheduleBody', () => {
  it('sends plain fields as they are and only typed secrets', () => {
    expect(scheduleBody(form({ values: { url: ' https://dav/y/ ', username: '', password: '', mode: 'a' } }), dav)).toEqual({
      enabled: true,
      every_hours: 24,
      keep: 7,
      target: 'webdav',
      config: { url: 'https://dav/y/', username: '', mode: 'a' },
    })
  })
  it('includes a new secret and passphrase', () => {
    const b = scheduleBody(form({ values: { url: 'u', username: '', password: ' p ', mode: 'a' }, passphrase: 'long enough' }), dav)
    expect(b.config.password).toBe('p')
    expect(b.passphrase).toBe('long enough')
    expect(b.clear_passphrase).toBeUndefined()
  })
  it('clears the passphrase only when no new one is typed', () => {
    expect(scheduleBody(form({ clearPassphrase: true }), dav).clear_passphrase).toBe(true)
    expect(scheduleBody(form({ clearPassphrase: true, passphrase: 'long enough' }), dav).clear_passphrase).toBeUndefined()
  })
})

describe('destinationChanged', () => {
  it.each([
    ['nothing changed', {}, false],
    ['schedule knobs only', { enabled: false, every_hours: 6, keep: 2 }, false],
    ['plain field', { values: { url: 'https://evil/', username: 'me', password: '', mode: 'b' } }, true],
    ['option field', { values: { url: 'https://dav/x/', username: 'me', password: '', mode: 'a' } }, true],
    ['secret typed', { values: { url: 'https://dav/x/', username: 'me', password: 'x', mode: 'b' } }, true],
    ['passphrase', { passphrase: 'long enough' }, true],
    ['clear passphrase', { clearPassphrase: true }, true],
    ['target', { target: 'local' }, true],
  ] as const)('%s', (_, over, want) => {
    expect(destinationChanged(saved(), form(over as Partial<ScheduleForm>), dav)).toBe(want)
  })
  it.each([
    ['nothing changed', {}, false],
    ['enabled', { enabled: false }, true],
    ['every', { every_hours: 6 }, true],
    ['keep', { keep: 2 }, true],
    ['secret typed', { values: { url: 'https://dav/x/', username: 'me', password: 'x', mode: 'b' } }, true],
  ] as const)('dirty: %s', (_, over, want) => {
    expect(scheduleDirty(saved(), form(over as Partial<ScheduleForm>), dav)).toBe(want)
  })
  it('changed on the first save', () => {
    const s = saved({ configured: false })
    expect(destinationChanged(s, formFrom(s), dav)).toBe(true)
  })
})

describe('scheduleProblems', () => {
  it('accepts the saved schedule as is', () => {
    expect(problemsClear(scheduleProblems(saved(), form(), dav))).toBe(true)
  })
  it.each([
    ['every out of range', { every_hours: 0 }, 'every'],
    ['every not an integer', { every_hours: 1.5 }, 'every'],
    ['keep out of range', { keep: 366 }, 'keep'],
    ['short passphrase', { passphrase: 'short', confirm: 'short' }, 'passphrase'],
    ['mismatched confirm', { passphrase: 'long enough', confirm: 'long enougj' }, 'confirm'],
    ['remote without a passphrase', { clearPassphrase: true }, 'encryption'],
  ] as const)('%s', (_, over, key) => {
    const p = scheduleProblems(saved(), form(over as Partial<ScheduleForm>), dav)
    expect(p[key]).not.toBe('')
    expect(problemsClear(p)).toBe(false)
  })
  it('requires plain fields, and secrets unless already set for this target', () => {
    const blank = { url: '', username: '', password: '', mode: 'a' }
    expect(scheduleProblems(saved(), form({ values: blank }), dav).fields).toEqual({ url: '必填' })
    const fresh = saved({ target: 'local', config: { dir: '/x' }, set: {} })
    expect(scheduleProblems(fresh, form({ target: 'webdav', values: blank }), dav).fields).toEqual({ url: '必填', password: '必填' })
  })
  it('lets a local target go without a passphrase', () => {
    const s = saved({ target: 'local', config: { dir: '/x' }, passphrase_set: false })
    expect(scheduleProblems(s, formFrom(s), local).encryption).toBe('')
  })
})

describe('scheduleChip / runErrorText', () => {
  it.each([
    [{ running: true }, '备份中'],
    [{ enabled: false }, '未启用'],
    [{ configured: false }, '未启用'],
    [{ status: { last_run_at: null, last_ok_at: null, last_error: 'boom', last_file: '', last_size: 0, files: 0 } }, '上次失败'],
    [{}, '已启用'],
  ] as const)('%o', (over, label) => {
    expect(scheduleChip(saved(over as Partial<BackupSchedule>)).label).toBe(label)
  })
  it('explains a conflict', () => {
    expect(runErrorText(new ApiError(409, 'conflict', 'a backup is already running'))).toContain('已有一次备份在进行')
  })
})
