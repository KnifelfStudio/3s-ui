/**
 * 把 SVG 二维码画成白底 PNG。SVG 里的 currentColor 独立成图时就是黑色，白底由 canvas 铺。
 * 加载、绘制、导出任何一步失败都返回 null，调用方什么也不做。
 */
export async function svgToPngBlob(svg: SVGSVGElement, size: number): Promise<Blob | null> {
  const url = URL.createObjectURL(new Blob([new XMLSerializer().serializeToString(svg)], { type: 'image/svg+xml;charset=utf-8' }))
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image()
      el.onload = () => resolve(el)
      el.onerror = () => reject(new Error('svg load failed'))
      el.src = url
    })
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = size
    const ctx = canvas.getContext('2d')
    if (!ctx) return null
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, size, size)
    ctx.drawImage(img, 0, 0, size, size)
    return await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'))
  } catch {
    return null
  } finally {
    URL.revokeObjectURL(url)
  }
}

/** 经临时 <a download> 保存文件。 */
export function downloadBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  URL.revokeObjectURL(url)
}

/**
 * 把 PNG 复制到剪贴板；做不到就改为下载，让用户总能拿到图片；连图片都没有（png 解析为 null）返回 'failed'。
 * 面板默认是 http 访问，非安全上下文里没有 navigator.clipboard 与 ClipboardItem。
 * 参数是还在生成的图片（Promise）而不是 Blob：Safari 要求 write 在点击手势里同步调用，
 * 所以先把 Promise 交给 ClipboardItem，让剪贴板自己等图片，不能等画完再写。
 */
export async function copyPngOrDownload(png: Promise<Blob | null>, filename: string): Promise<'copied' | 'downloaded' | 'failed'> {
  if (navigator.clipboard && typeof ClipboardItem !== 'undefined') {
    const ready = png.then((blob) => {
      if (!blob) throw new Error('no image')
      return blob
    })
    try {
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': ready })])
      return 'copied'
    } catch {
      // 被拒或图片没有：落到下载（没有图片时下面返回 failed）。
    }
  }
  const blob = await png
  if (!blob) return 'failed'
  downloadBlob(blob, filename)
  return 'downloaded'
}
