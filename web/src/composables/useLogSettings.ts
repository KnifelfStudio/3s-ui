import { onMounted, ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/logs'

/** 总览「日志」弹窗里的两个"产生什么级别"的设置。保存是整体替换，成功后以服务端返回的为准。 */
export function useLogSettings() {
  const settings = ref<api.LogSettings | null>(null)
  const error = ref('')
  const saving = ref(false)

  async function load() {
    try {
      settings.value = await api.getLogSettings()
      error.value = ''
    } catch (e) {
      error.value = errorText(e)
    }
  }

  /** 返回是否成功；失败时 error 里是原因（核心拒绝或没能启动时是 sing-box 的原话）。 */
  async function save(panel: api.LogLevel, core: api.LogLevel): Promise<boolean> {
    saving.value = true
    error.value = ''
    try {
      settings.value = await api.setLogSettings(panel, core)
      return true
    } catch (e) {
      error.value = errorText(e)
      return false
    } finally {
      saving.value = false
    }
  }

  onMounted(load)
  return { settings, error, saving, save }
}
