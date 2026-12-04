import { onBeforeUnmount } from 'vue'
import * as api from '../api/backup'
import { setUnauthorizedHold } from '../api/client'
import { dispositionFilename } from '../utils/backup'

/** 备份与恢复弹窗的导出与导入。 */
export function useBackup() {
  /** 导出并交给浏览器保存，返回文件名。文件只经过内存里的对象 URL，保存后即释放。 */
  async function exportNow(passphrase: string): Promise<string> {
    const { blob, disposition } = await api.exportBackup(passphrase)
    const name = dispositionFilename(disposition, passphrase ? '3s-ui-backup.tar.gz.enc' : '3s-ui-backup.tar.gz')
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = name
    a.click()
    // 立即释放在个别浏览器里会让下载落空，稍等片刻再放。
    setTimeout(() => URL.revokeObjectURL(url), 10_000)
    return name
  }

  // 上传可能要传好一阵，期间弹窗随时会被关掉（X、Esc、命令面板、后退），而请求不会被中止：
  // 服务端照样导入并重启，响应在卸载之后才回来。那时不能再开暂缓，否则没人解除，之后整个页面会话里的 401 都不跳登录页。
  let alive = true
  onBeforeUnmount(() => {
    alive = false
    setUnauthorizedHold(false)
  })

  /**
   * 导入。成功后面板已在重启、旧会话必然失效，而总览后台的轮询会马上吃到 401 并跳去登录页，
   * 把"怎么重新登录"的提示冲掉；所以暂缓这个跳转，到使用方卸载（用户关掉弹窗）为止。
   */
  async function importNow(file: File, passphrase: string) {
    const restored = await api.importBackup(file, passphrase)
    if (alive) setUnauthorizedHold(true)
    return restored
  }

  return { exportNow, importNow }
}
