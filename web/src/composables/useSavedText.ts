import { onMounted, ref } from 'vue'
import { errorText } from '../api/errors'

/**
 * 设置里一段整体保存的文本（核心模板、自定义规则）的已保存值。保存是整体替换，成功后以服务端返回的（去掉首尾空白的）为准。
 * load 与 save 都返回保存着的文本。
 */
export function useSavedText(load: () => Promise<string>, put: (text: string) => Promise<string>) {
  const saved = ref<string | null>(null)
  const error = ref('')
  const saving = ref(false)

  onMounted(async () => {
    try {
      saved.value = await load()
      error.value = ''
    } catch (e) {
      error.value = errorText(e)
    }
  })

  /** 返回是否成功；失败时 error 里是原因（sing-box 拒绝或核心没能启动时是它的原话）。 */
  async function save(text: string): Promise<boolean> {
    saving.value = true
    error.value = ''
    try {
      saved.value = await put(text)
      return true
    } catch (e) {
      error.value = errorText(e)
      return false
    } finally {
      saving.value = false
    }
  }

  return { saved, error, saving, save }
}
