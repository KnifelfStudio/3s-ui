import { onMounted, ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/coreTemplate'

/** 设置里「核心模板」的已保存值。保存是整体替换，成功后以服务端返回的（去掉首尾空白的）为准。 */
export function useCoreTemplate() {
  const saved = ref<string | null>(null)
  const error = ref('')
  const saving = ref(false)

  async function load() {
    try {
      saved.value = (await api.getCoreTemplate()).template
      error.value = ''
    } catch (e) {
      error.value = errorText(e)
    }
  }

  /** 返回是否成功；失败时 error 里是原因（sing-box 拒绝或核心没能启动时是它的原话）。 */
  async function save(template: string): Promise<boolean> {
    saving.value = true
    error.value = ''
    try {
      saved.value = (await api.setCoreTemplate(template)).template
      return true
    } catch (e) {
      error.value = errorText(e)
      return false
    } finally {
      saving.value = false
    }
  }

  onMounted(load)
  return { saved, error, saving, save }
}
