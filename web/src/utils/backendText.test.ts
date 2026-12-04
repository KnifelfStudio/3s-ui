import { afterEach, describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import { backendText, localizeFields, localizeTypes } from './backendText'

afterEach(() => setLocale('zh-CN'))

describe('backendText', () => {
  it.each([
    ['zh-CN', 'condition.domain.label', '域名', '域名'],
    ['en', 'condition.domain.label', '域名', 'Domain'],
    ['en', 'condition.unknown.label', '新条件', '新条件'], // 后端新增的：退回原文
  ] as const)('%s %s', (locale, key, text, want) => {
    setLocale(locale)
    expect(backendText(key, text)).toBe(want)
  })

  it('localizes typed fields and keeps the rest', () => {
    setLocale('en')
    const [t] = localizeTypes('outbound', [
      { type: 'selector', name: '手动选择', fields: [{ id: 'members', label: '成员', kind: 'outbounds' }, { id: 'default', label: '缺省选中', hint: '' }] },
    ])
    expect(t!.name).toBe('Manual select')
    expect(t!.fields).toEqual([
      { id: 'members', label: 'Members', kind: 'outbounds', hint: undefined },
      { id: 'default', label: 'Default', hint: '' },
    ])
    expect(localizeFields('outbound.urltest', [{ id: 'url', label: '测速地址', hint: 'https://x' }])[0]).toEqual({ id: 'url', label: 'Test URL', hint: 'https://x' })
  })
})
