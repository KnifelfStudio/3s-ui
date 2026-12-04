// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { applyThemeMode, loadThemeMode } from './useThemeMode'

const memory = (initial: Record<string, string> = {}) => () => ({ getItem: (k: string) => initial[k] ?? null })
const broken = () => {
  throw new Error('storage unavailable')
}

describe('theme mode storage', () => {
  it('is dark by default', () => {
    expect(loadThemeMode(memory())).toBe('dark')
  })

  it('remembers light', () => {
    expect(loadThemeMode(memory({ 'theme-mode': 'light' }))).toBe('light')
  })

  it('treats unexpected stored values as dark', () => {
    expect(loadThemeMode(memory({ 'theme-mode': 'purple' }))).toBe('dark')
  })

  it('still works when localStorage is unavailable', () => {
    expect(loadThemeMode(broken)).toBe('dark')
  })
})

describe('applying theme mode', () => {
  afterEach(() => applyThemeMode('dark'))

  it('marks <html> as dark and sets color-scheme', () => {
    applyThemeMode('dark')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(document.documentElement.style.colorScheme).toBe('dark')
  })

  it('drops the dark class for light', () => {
    applyThemeMode('dark')
    applyThemeMode('light')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(document.documentElement.style.colorScheme).toBe('light')
  })
})
