// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { copyPngOrDownload } from './qrImage'

class FakeClipboardItem {
  constructor(readonly items: Record<string, Blob | PromiseLike<Blob>>) {}
}

/** 像真的剪贴板一样等条目里的图片就绪：图片没有（Promise 拒绝）时写入失败。 */
const write = async ([item]: FakeClipboardItem[]) => {
  await item.items['image/png']
}

describe('copyPngOrDownload', () => {
  let downloads: string[]

  beforeEach(() => {
    downloads = []
    // 下载靠临时 <a download> 的 click；记下文件名，不真的触发导航。
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      downloads.push(this.download)
    })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  const blob = new Blob(['png'], { type: 'image/png' })

  it.each([
    // 面板默认是 http，非安全上下文里没有 navigator.clipboard，也没有 ClipboardItem：必须退回下载。
    ['剪贴板写入成功', { write }, true, blob, 'copied', 0],
    ['剪贴板写入被拒', { write: () => Promise.reject(new Error('denied')) }, true, blob, 'downloaded', 1],
    ['没有 navigator.clipboard', undefined, true, blob, 'downloaded', 1],
    ['没有 ClipboardItem', { write }, false, blob, 'downloaded', 1],
    // 画图失败：剪贴板拿不到图片、也没有可下载的东西。
    ['图片生成失败', { write }, true, null, 'failed', 0],
    ['图片生成失败且没有剪贴板', undefined, true, null, 'failed', 0],
  ])('%s', async (_name, clipboard, hasItem, png, want, downloadCount) => {
    vi.stubGlobal('navigator', { clipboard })
    vi.stubGlobal('ClipboardItem', hasItem ? FakeClipboardItem : undefined)

    expect(await copyPngOrDownload(Promise.resolve(png), 'node.png')).toBe(want)
    expect(downloads).toHaveLength(downloadCount)
    if (downloadCount) expect(downloads[0]).toBe('node.png')
  })

  // Safari 要求 clipboard.write 在点击手势里同步调用：图片还在生成时就得先交出去，不能等它就绪再写。
  it('图片还没生成好时就已经调用了 clipboard.write', () => {
    const spy = vi.fn(write)
    vi.stubGlobal('navigator', { clipboard: { write: spy } })
    vi.stubGlobal('ClipboardItem', FakeClipboardItem)

    void copyPngOrDownload(new Promise<Blob | null>(() => {}), 'node.png')

    expect(spy).toHaveBeenCalledTimes(1)
  })
})
