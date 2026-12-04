import { describe, expect, it } from 'vitest'
import { isPaletteShortcut, matchItems, paletteLabel, type PaletteItem } from './palette'

// 标签直接取 labelKey，测试里不依赖语言包。
const item = (key: string, labelKey = key): PaletteItem => ({ key, labelKey, to: { name: key } })
const label = (i: PaletteItem) => i.labelKey
const keys = (items: PaletteItem[]) => items.map((i) => i.key)

describe('matchItems', () => {
  const pages = [item('home', 'Home'), item('users', 'User management'), item('inbounds', 'Inbounds'), item('notify', 'Notifications')]

  it.each([
    ['empty query returns all', '', ['home', 'users', 'inbounds', 'notify']],
    ['blank query returns all', '   ', ['home', 'users', 'inbounds', 'notify']],
    ['substring', 'bound', ['inbounds']],
    ['ignores case in query', 'HOME', ['home']],
    ['ignores case in label', 'user', ['users']],
    ['trims the query', '  home ', ['home']],
    ['no match', 'zzz', []],
    ['matches in the middle of a label', 'nage', ['users']],
  ])('%s', (_name, query, want) => {
    expect(keys(matchItems(pages, query, label))).toEqual(want)
  })

  it('puts the earlier match first', () => {
    const items = [item('a', 'Open users'), item('b', 'Users'), item('c', 'My users')]
    expect(keys(matchItems(items, 'users', label))).toEqual(['b', 'c', 'a'])
  })

  it('keeps the original order on equal positions', () => {
    const items = [item('x', 'Rules B'), item('y', 'Rules A'), item('z', 'Rules C')]
    expect(keys(matchItems(items, 'rules', label))).toEqual(['x', 'y', 'z'])
  })

  it('matches Chinese labels', () => {
    const items = [item('inbounds', '入站管理'), item('users', '用户管理'), item('certs', '证书')]
    expect(keys(matchItems(items, '管理', label))).toEqual(['inbounds', 'users'])
    expect(keys(matchItems(items, '证', label))).toEqual(['certs'])
    expect(keys(matchItems(items, '用户', label))).toEqual(['users'])
  })

  it('does not mutate the input', () => {
    const items = [item('b', 'bb'), item('a', 'ab')]
    const out = matchItems(items, '', label)
    out.reverse()
    expect(keys(items)).toEqual(['b', 'a'])
  })
})

describe('paletteLabel', () => {
  const dict: Record<string, string> = { 'nav.settings': '面板设置', 'nav.notify': '通知', 'nav.home': '总览' }
  const translate = (key: string) => dict[key] ?? key

  it.each([
    ['a top-level page is just its label', { key: 'home', labelKey: 'nav.home', to: '/' }, '总览'],
    ['a child carries its group', { key: 'notify', labelKey: 'nav.notify', groupKey: 'nav.settings', to: '/' }, '面板设置 · 通知'],
  ])('%s', (_name, item, want) => {
    expect(paletteLabel(item, translate)).toBe(want)
  })

  it('makes the children findable by the group name and by their own', () => {
    const items: PaletteItem[] = [
      { key: 'home', labelKey: 'nav.home', to: '/' },
      { key: 'notify', labelKey: 'nav.notify', groupKey: 'nav.settings', to: '/' },
    ]
    const label = (i: PaletteItem) => paletteLabel(i, translate)
    expect(keys(matchItems(items, '设置', label))).toEqual(['notify'])
    expect(keys(matchItems(items, '通知', label))).toEqual(['notify'])
    expect(keys(matchItems(items, '总览', label))).toEqual(['home'])
  })
})

describe('isPaletteShortcut', () => {
  const ev = (over: Partial<KeyboardEvent>) => ({ key: 'k', ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, isComposing: false, repeat: false, ...over })

  it.each([
    ['ctrl k', { ctrlKey: true }, true],
    ['cmd k', { metaKey: true }, true],
    ['ctrl K (caps lock)', { ctrlKey: true, key: 'K' }, true],
    ['plain k', {}, false],
    ['ctrl j', { ctrlKey: true, key: 'j' }, false],
    ['ctrl shift k', { ctrlKey: true, shiftKey: true }, false],
    ['ctrl alt k', { ctrlKey: true, altKey: true }, false],
    ['while composing', { ctrlKey: true, isComposing: true }, false],
    ['held down (auto-repeat)', { ctrlKey: true, repeat: true }, false],
  ])('%s', (_name, over, want) => {
    expect(isPaletteShortcut(ev(over))).toBe(want)
  })
})
