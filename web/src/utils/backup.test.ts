// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import { dispositionFilename, importErrorText, passphraseProblems, restoredPanelUrl } from './backup'

describe('passphraseProblems', () => {
  const short = '口令至少 8 个字符'
  const mismatch = '两次输入的口令不一致'
  it.each([
    ['', '', '', ''],
    ['', 'left over', '', ''],
    ['short', 'short', short, ''],
    ['一二三四五六七', '一二三四五六七', short, ''],
    ['一二三四五六七八', '一二三四五六七八', '', ''],
    ['long enough', '', '', mismatch],
    ['long enough', 'long enougj', '', mismatch],
    ['long enough', 'long enough', '', ''],
  ])('%j / %j', (p, c, wantPassphrase, wantConfirm) => {
    expect(passphraseProblems(p, c)).toEqual({ passphrase: wantPassphrase, confirm: wantConfirm })
  })
})

describe('dispositionFilename', () => {
  it.each([
    ['attachment; filename=cantabox-backup-20260101-000000.tar.gz', 'cantabox-backup-20260101-000000.tar.gz'],
    ['attachment; filename="a b.tar.gz.enc"', 'a b.tar.gz.enc'],
    ['attachment', 'fallback.tar.gz'],
    ['', 'fallback.tar.gz'],
  ])('%j', (header, want) => {
    expect(dispositionFilename(header, 'fallback.tar.gz')).toBe(want)
  })
})

describe('restoredPanelUrl', () => {
  it('puts the panel path under the origin', () => {
    expect(restoredPanelUrl('https://panel.example.com', 'abcd1234efgh5678')).toBe('https://panel.example.com/abcd1234efgh5678/')
  })
})

describe('importErrorText', () => {
  it('explains a conflict as a restore in progress', () => {
    expect(importErrorText(new ApiError(409, 'conflict', 'busy'))).toContain('等待面板重启')
  })
  it('falls back to the common texts', () => {
    expect(importErrorText(new ApiError(422, 'backup_too_new', 'x'))).toContain('先升级面板')
  })
})
