import { computed, ref } from 'vue'
import * as api from '../api/backup'
import { errorText } from '../api/errors'
import { localizeBackupSchedule } from '../utils/backendText'
import { usePolling } from './usePolling'

/** 备份在后台进行，通常几秒到几分钟。 */
const POLL_MS = 3000

/**
 * 定时备份的计划与状态（没有口令与凭据的值，只有"已设置"）。挂载后取一次；有备份在进行时轮询，结束即停。
 * 口令与凭据只作为参数经过这里，不留在任何状态里。
 */
export function useBackupSchedule() {
  /** null 表示还没读到。 */
  const raw = ref<api.BackupSchedule | null>(null)
  // 目标的文字由后端给出（中文），按当前语言换成译文，见 useNotify。
  const saved = computed(() => raw.value && localizeBackupSchedule(raw.value))
  const loadError = ref('')

  usePolling(
    async () => {
      try {
        raw.value = await api.getBackupSchedule()
        loadError.value = ''
      } catch (e) {
        loadError.value = errorText(e)
      }
    },
    POLL_MS,
    () => !saved.value?.running,
  )

  async function save(body: api.BackupScheduleUpdate) {
    raw.value = await api.updateBackupSchedule(body)
  }

  async function runNow() {
    raw.value = await api.runBackup()
  }

  return { saved, loadError, save, runNow }
}
