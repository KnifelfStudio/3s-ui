// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n, pickLocale, setLocale, t } from '../i18n'
import { backendOverlays, messages } from '.'

// 两种语言的文案要一一对应（6.6）：键相同、插值占位符相同，每条都能被 vue-i18n 编译；源码里写死的键都要存在。

function leaves(obj: object, prefix = ''): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (typeof v === 'string') out[key] = v
    else Object.assign(out, leaves(v as object, key))
  }
  return out
}

const zh = leaves(messages['zh-CN'])
const en = leaves(messages.en)

/** 命名插值 {name}，不含字面量插值 {'@'}。 */
const placeholders = (s: string) => [...new Set([...s.matchAll(/\{\s*([A-Za-z_]\w*)\s*\}/g)].map((m) => m[1]))].sort()

// 各命名空间文件按顶层键展开合并（zh-CN/index.ts），重名的会悄悄覆盖前一个，所以要单独查。
const zhFiles = import.meta.glob(['./zh-CN/*.ts', '!./zh-CN/index.ts'], { import: 'default', eager: true }) as Record<string, object>

/** 汉字与全角标点：英文译文里出现多半是漏译或照抄了中文标点。 */
const CJK = /[\u3000-\u303f\u3400-\u9fff\uff00-\uffef]/

const sources = import.meta.glob(['../**/*.ts', '../**/*.vue', '!../**/*.test.ts', '!./**'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

afterEach(() => {
  setLocale('zh-CN')
  vi.restoreAllMocks()
})

describe('locales', () => {
  it('have the same keys', () => {
    expect(Object.keys(en).sort()).toEqual(Object.keys(zh).sort())
  })

  it('have the same placeholders', () => {
    const diff = Object.keys(zh).filter((k) => placeholders(zh[k]).join() !== placeholders(en[k] ?? '').join())
    expect(diff).toEqual([])
  })

  it('have no top-level key in two namespace files', () => {
    const owner = new Map<string, string>()
    const dup: string[] = []
    for (const [file, mod] of Object.entries(zhFiles)) {
      for (const k of Object.keys(mod)) {
        if (owner.has(k)) dup.push(`${k}: ${owner.get(k)} ${file}`)
        else owner.set(k, file)
      }
    }
    expect(Object.keys(zhFiles).length).toBeGreaterThan(10)
    expect(dup).toEqual([])
  })

  it('English has no Chinese text', () => {
    const backend = backendOverlays.en ?? {}
    const bad = [...Object.entries(en), ...Object.entries(backend)].filter(([, v]) => CJK.test(v)).map(([k, v]) => `${k}: ${v}`)
    expect(Object.keys(backend).length).toBeGreaterThan(50)
    expect(bad).toEqual([])
  })

  it('compile without warnings in both languages', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    for (const locale of ['zh-CN', 'en'] as const) {
      setLocale(locale)
      for (const key of Object.keys(zh)) {
        const out = t(key, {}, 2)
        expect(out, `${locale} ${key}`).not.toBe(key)
      }
    }
    expect(warn.mock.calls.concat(error.mock.calls)).toEqual([])
  })

  it('every literal key used in the source exists', () => {
    const missing: string[] = []
    for (const [path, src] of Object.entries(sources)) {
      for (const m of src.matchAll(/(?:\b(?:t|tOr)\(\s*|\bkeypath=)['"]([\w.]+)['"]/g)) {
        if (!(m[1] in zh)) missing.push(`${path}: ${m[1]}`)
      }
    }
    expect(missing).toEqual([])
  })

  it('switch at runtime', () => {
    setLocale('en')
    expect(t('nav.logout')).toBe('Log out')
    expect(document.documentElement.lang).toBe('en')
    setLocale('zh-CN')
    expect(t('nav.logout')).toBe('退出登录')
    expect(i18n.global.locale.value).toBe('zh-CN')
  })
})

describe('pickLocale', () => {
  it.each([
    ['en', 'zh-CN', 'en'],
    ['zh-CN', 'en-US', 'zh-CN'],
    [null, 'zh-TW', 'zh-CN'],
    [null, 'zh', 'zh-CN'],
    [null, 'en-GB', 'en'],
    [null, 'de-DE', 'en'],
    ['fr', 'ja', 'en'],
    [null, undefined, 'zh-CN'],
  ])('saved %s, browser %s → %s', (saved, browser, want) => {
    expect(pickLocale(saved, browser)).toBe(want)
  })
})
