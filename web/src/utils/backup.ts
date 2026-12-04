import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import { t } from '../i18n'

/** 与后端 internal/backup 的 minPassphrase、httpapi 的 maxBackupBytes 一致。 */
export const MIN_PASSPHRASE = 8
export const MAX_BACKUP_BYTES = 512 * 1024 * 1024

/**
 * 导出口令两个输入框各自的问题，空串表示没问题。口令可以不填（不加密，这时忽略确认框）；
 * 填了就要够长，并且两次一致：忘了它备份就打不开。
 */
export function passphraseProblems(passphrase: string, confirm: string): { passphrase: string; confirm: string } {
  if (!passphrase) return { passphrase: '', confirm: '' }
  return {
    passphrase: [...passphrase].length < MIN_PASSPHRASE ? t('backup.passphraseTooShort', { n: MIN_PASSPHRASE }) : '',
    confirm: passphrase !== confirm ? t('backup.passphraseMismatch') : '',
  }
}

/** 从 Content-Disposition 里取文件名，取不到时用 fallback。 */
export function dispositionFilename(header: string, fallback: string): string {
  const m = header.match(/filename="?([^";]+)"?/)
  return m ? m[1] : fallback
}

/** 恢复后面板的地址：备份里的面板路径挂在当前的源下。 */
export const restoredPanelUrl = (origin: string, panelPath: string) => `${origin}/${panelPath}/`

/** 导入失败的说明。conflict 在这里的意思是已有一次恢复在进行或等着重启，通用文案说不清。 */
export function importErrorText(err: unknown): string {
  if (err instanceof ApiError && err.code === 'conflict') {
    return t('backup.importBusy')
  }
  return errorText(err)
}
