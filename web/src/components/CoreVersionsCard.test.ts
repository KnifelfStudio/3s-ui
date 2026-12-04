// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../api/core'
import { i18n } from '../i18n'
import CoreVersionsCard from './CoreVersionsCard.vue'

vi.mock('../api/core', () => ({
  getCoreVersions: vi.fn(),
  getCoreReleases: vi.fn(),
  setReleaseSource: vi.fn(),
  installCoreVersion: vi.fn(),
  switchCoreVersion: vi.fn(),
  rollbackCore: vi.fn(),
  uploadCore: vi.fn(),
  deleteCoreVersion: vi.fn(),
}))

const idle: api.CoreVersions = { custom_path: '', current: '', previous: '', keep: 3, installed: [], op: null, last: null }
const running: api.CoreVersions = { ...idle, op: { kind: 'upload', target: '', stage: 'verifying', started_at: '2026-11-28T00:00:00Z' } }

let app: App
let el: HTMLElement
beforeEach(() => {
  vi.mocked(api.getCoreVersions).mockResolvedValue(idle)
  el = document.createElement('div')
  document.body.appendChild(el)
  app = createApp(CoreVersionsCard).use(i18n)
  app.mount(el)
})
afterEach(() => {
  app.unmount()
  el.remove()
  document.body.innerHTML = ''
  vi.clearAllMocks()
})

// 对话框与手风琴内容传送或延后渲染，都从 document.body 里找。
const button = (text: string) => [...document.body.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)
const fileInput = () => document.body.querySelector<HTMLInputElement>('input[type="file"]')!
const flush = async () => {
  for (let i = 0; i < 6; i++) await nextTick()
  await new Promise((r) => setTimeout(r, 0))
}
/** 真实浏览器里是用户在系统文件框里选；happy-dom 的 files 只读，只能替换掉。 */
async function pick(file: File) {
  const setValue = vi.fn()
  Object.defineProperty(fileInput(), 'files', { configurable: true, value: [file] })
  Object.defineProperty(fileInput(), 'value', { configurable: true, get: () => '', set: setValue })
  fileInput().dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
  return setValue
}

describe('CoreVersionsCard upload', () => {
  async function openUpload() {
    await flush()
    button('上传自编译的核心（保留流量统计）')!.click()
    await flush()
  }

  // 选文件只是记下它；真正的上传在确认对话框里点了确认之后才发（accept_no_stats 随确认而定）。
  it('picks a file, asks for confirmation, then uploads it and forgets the file', async () => {
    vi.mocked(api.uploadCore).mockResolvedValue(running)
    await openUpload()
    expect(button('上传并切换')!.disabled).toBe(true)

    const file = new File(['sing-box'], 'sing-box-custom', { type: 'application/octet-stream' })
    await pick(file)
    expect(document.body.textContent).toContain('sing-box-custom')
    expect(api.uploadCore).not.toHaveBeenCalled()

    button('上传并切换')!.click()
    await flush()
    expect(document.body.querySelector('[role="dialog"] [data-slot="dialog-description"]')!.textContent).toContain('sing-box-custom')
    expect(api.uploadCore).not.toHaveBeenCalled()

    button('确认')!.click()
    await flush()
    expect(api.uploadCore).toHaveBeenCalledExactlyOnceWith(file, false)
    expect(document.body.textContent).not.toContain('sing-box-custom')
    expect(button('上传并切换')!.disabled).toBe(true)
  })

  it('passes the accept flag through to the upload when the checkbox is ticked', async () => {
    vi.mocked(api.uploadCore).mockResolvedValue(running)
    await openUpload()
    const file = new File(['a'], 'nostats.bin')
    await pick(file)
    button('上传并切换')!.click()
    await flush()
    document.body.querySelector<HTMLElement>('[role="dialog"] [role="checkbox"]')!.click()
    await flush()
    button('确认')!.click()
    await flush()
    expect(api.uploadCore).toHaveBeenCalledExactlyOnceWith(file, true)
  })

  it('replaces the previous pick instead of accumulating, and clears it with the X button', async () => {
    await openUpload()
    await pick(new File(['a'], 'first.bin'))
    const setValue = await pick(new File(['b'], 'second.bin'))
    expect(document.body.textContent).not.toContain('first.bin')
    expect(document.body.textContent).toContain('second.bin')
    expect(setValue).toHaveBeenCalledWith('') // 清掉，再选同一个文件也会触发 change

    document.body.querySelector<HTMLElement>('button[aria-label="删除"]')!.click()
    await flush()
    expect(document.body.textContent).not.toContain('second.bin')
    expect(button('上传并切换')!.disabled).toBe(true)
  })

  it('keeps the picked file when the upload is rejected', async () => {
    vi.mocked(api.uploadCore).mockRejectedValue(new Error('x'))
    await openUpload()
    await pick(new File(['a'], 'keep.bin'))
    button('上传并切换')!.click()
    await flush()
    button('确认')!.click()
    await flush()
    expect(document.body.textContent).toContain('keep.bin')
    expect(document.body.querySelector('[role="dialog"] [data-slot="dialog-title"]')!.textContent).toBe('上传核心')
  })

  // 有操作在进行时，选文件与上传都不可用（后端一次只做一个）：上传发出后视图里带着进行中的操作。
  it('disables picking and uploading while the upload it started is running', async () => {
    vi.mocked(api.uploadCore).mockResolvedValue(running)
    await openUpload()
    await pick(new File(['a'], 'first.bin'))
    button('上传并切换')!.click()
    await flush()
    button('确认')!.click()
    await flush()

    await pick(new File(['b'], 'second.bin')) // 按钮已禁用，但文件框的 change 仍可能到来：上传按钮必须仍然不可用
    expect(button('sing-box 二进制或 .tar.gz')!.disabled).toBe(true)
    expect(button('上传并切换')!.disabled).toBe(true)
  })
})
