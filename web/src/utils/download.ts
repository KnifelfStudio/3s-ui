/**
 * 经临时 <a download> 把内容交给浏览器保存。对象 URL 稍后再释放：立即释放在个别浏览器里会让下载落空。
 */
export function downloadBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

export const downloadText = (text: string, filename: string): void => downloadBlob(new Blob([text], { type: 'text/plain;charset=utf-8' }), filename)
