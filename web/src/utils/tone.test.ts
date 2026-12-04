import { describe, expect, it } from 'vitest'
import { chartColor, dangerGhostClass, toneDotClass, toneSurfaceClass, toneTextClass } from './tone'

// 语义色名 → 类名里必须出现的色板词：success/warning 用 Tailwind 默认色板，error 与 info 用官方令牌，其余是 muted。
const TONE_PALETTE: [string | undefined, string][] = [
  ['success', 'emerald'],
  ['warning', 'amber'],
  ['error', 'destructive'],
  ['info', 'primary'],
  ['primary', 'primary'],
  ['tertiary', 'muted'],
  ['secondary', 'muted'],
  ['default', 'muted'],
  ['', 'muted'],
  [undefined, 'muted'],
  ['unknown', 'muted'],
  ['constructor', 'muted'], // 不能被原型链上的属性当成语义色
]

describe.each([
  ['toneSurfaceClass', toneSurfaceClass],
  ['toneDotClass', toneDotClass],
  ['toneTextClass', toneTextClass],
])('%s', (_, fn) => {
  it.each(TONE_PALETTE)('%s -> %s', (tone, palette) => {
    expect(fn(tone)).toContain(palette)
  })
})

describe('tone class roles', () => {
  it('surface carries border, tinted background and text; dot only a background; text only a colour', () => {
    expect(toneSurfaceClass('success')).toMatch(/\bborder-\S+ .*\bbg-\S+ .*\btext-\S+/)
    expect(toneDotClass('success')).toMatch(/^bg-\S+$/)
    expect(toneTextClass('success')).not.toMatch(/\b(bg|border)-/)
  })
})

describe('chartColor', () => {
  it.each([
    ['primary', 'var(--color-blue-500)'],
    ['info', 'var(--color-emerald-500)'],
    ['tertiary', 'var(--color-violet-500)'],
    ['secondary', 'var(--color-cyan-500)'],
    ['warning', 'var(--color-amber-500)'],
    ['outline', 'var(--muted-foreground)'],
    ['unknown', 'var(--muted-foreground)'],
    ['', 'var(--muted-foreground)'],
    ['constructor', 'var(--muted-foreground)'],
  ])('%s -> %s', (role, want) => {
    expect(chartColor(role)).toBe(want)
  })
})

describe('dangerGhostClass', () => {
  it('is a destructive class string', () => {
    expect(dangerGhostClass).toContain('destructive')
  })
})
