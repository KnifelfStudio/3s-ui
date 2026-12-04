import { describe, expect, it } from 'vitest'
import { loadOpen, saveOpen } from './useSidebarOpen'

const memory = (initial: Record<string, string> = {}) => {
  const data = { ...initial }
  return { data, store: () => ({ getItem: (k: string) => data[k] ?? null, setItem: (k: string, v: string) => void (data[k] = v) }) }
}
const broken = () => {
  throw new Error('storage unavailable')
}

describe('sidebar open state', () => {
  it('is expanded by default', () => {
    expect(loadOpen(memory().store)).toBe(true)
  })

  it('reads the stored value', () => {
    expect(loadOpen(memory({ 'sidebar-pinned': 'true' }).store)).toBe(true)
    expect(loadOpen(memory({ 'sidebar-pinned': 'false' }).store)).toBe(false)
  })

  it('remembers what was saved under the old key', () => {
    const m = memory()
    saveOpen(false, m.store)
    expect(m.data['sidebar-pinned']).toBe('false')
    expect(loadOpen(m.store)).toBe(false)
    saveOpen(true, m.store)
    expect(loadOpen(m.store)).toBe(true)
  })

  it('treats unexpected stored values as expanded', () => {
    expect(loadOpen(memory({ 'sidebar-pinned': 'yes' }).store)).toBe(true)
  })

  it('still works when localStorage is unavailable', () => {
    expect(loadOpen(broken)).toBe(true)
    expect(() => saveOpen(false, broken)).not.toThrow()
  })
})
