import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/tgbot'

/** 设置页「Telegram Bot」卡片的状态：服务端的设置与运行状态，以及保存（保存即生效）。状态不轮询：刷新页面即可。 */
export function useTgBot() {
  const saved = ref<api.TgBot | null>(null)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      saved.value = await api.getTgBot()
    } catch (e) {
      loadError.value = errorText(e)
    }
  }
  void load()

  async function save(enabled: boolean, ids: number[]) {
    saved.value = await api.updateTgBot(enabled, ids)
  }

  return { saved, loadError, load, save }
}
