// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { usePanelNavigate } from './usePanelNavigate'

const mocks = vi.hoisted(() => ({ push: vi.fn(), info: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: mocks.push }) }))
vi.mock('vue-sonner', () => ({ toast: { info: mocks.info } }))

afterEach(() => {
  document.body.innerHTML = ''
  mocks.push.mockClear()
  mocks.info.mockClear()
})

describe('usePanelNavigate', () => {
  it('follows a panel link and tells the panel first', () => {
    const navigated = vi.fn()
    usePanelNavigate(navigated)({ target: 'certs' })
    expect(navigated).toHaveBeenCalled()
    expect(mocks.push).toHaveBeenCalledWith({ name: 'certs' })
  })

  it('ignores a target outside the list', () => {
    usePanelNavigate(vi.fn())({ target: 'nowhere' })
    expect(mocks.push).not.toHaveBeenCalled()
  })

  // 停靠的面板在弹窗开着时也能点：换页会丢掉填了一半的表单。
  it('stays put while a dialog is open', () => {
    document.body.innerHTML = '<div data-slot="dialog-content"></div>'
    const navigated = vi.fn()
    usePanelNavigate(navigated)({ target: 'certs' })
    expect(mocks.push).not.toHaveBeenCalled()
    expect(navigated).not.toHaveBeenCalled()
    expect(mocks.info).toHaveBeenCalled()
  })
})
