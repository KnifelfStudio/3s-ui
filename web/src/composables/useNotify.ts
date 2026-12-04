import { computed, ref } from 'vue'
import * as api from '../api/notify'
import { errorText } from '../api/errors'
import { localizeNotify } from '../utils/backendText'

/**
 * 通知的设置与发送状态（没有凭据的值，只有"已设置"）。挂载时取一次，保存与测试后用响应更新；状态不轮询：
 * 它只在这个页面上看，刷新页面即可。凭据只作为参数经过这里，不留在任何状态里。
 */
export function useNotify() {
  /** null 表示还没读到。 */
  const raw = ref<api.NotifySettings | null>(null)
  // 通道与事件类型的文字由后端给出（中文），按当前语言换成译文；computed 让切换语言时跟着变。
  const saved = computed(() => raw.value && localizeNotify(raw.value))
  const loadError = ref('')

  async function load() {
    try {
      raw.value = await api.getNotify()
      loadError.value = ''
    } catch (e) {
      loadError.value = errorText(e)
    }
  }
  void load()

  async function save(body: api.NotifyUpdate) {
    raw.value = await api.updateNotify(body)
  }

  async function test() {
    raw.value = await api.testNotify()
  }

  return { saved, loadError, load, save, test }
}
