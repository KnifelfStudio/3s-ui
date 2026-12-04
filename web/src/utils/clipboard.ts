/**
 * 复制文字。面板默认走 http，非安全上下文里没有 navigator.clipboard，
 * 只能退回已废弃但各浏览器仍支持的 execCommand('copy')（须在点击手势里同步调用）。
 * 临时文本框插在 anchor 旁边而不是 body：弹窗的焦点陷阱会把移到外面的焦点抢回去，选区一丢就复制成空。
 */
export async function copyText(text: string, anchor: Element): Promise<void> {
  if (navigator.clipboard) return navigator.clipboard.writeText(text)

  const prev = document.activeElement as HTMLElement | null
  const area = document.createElement('textarea')
  area.value = text
  area.readOnly = true // 免得手机弹出键盘
  area.style.cssText = 'position:fixed;top:0;left:0;opacity:0;pointer-events:none'
  anchor.after(area)
  try {
    area.select()
    area.setSelectionRange(0, text.length) // iOS 上 select() 不选中内容
    if (!document.execCommand('copy')) throw new Error('execCommand copy failed')
  } finally {
    area.remove()
    prev?.focus()
  }
}
