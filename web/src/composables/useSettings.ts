import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/settings'

/** 设置页的状态：服务端当前保存的设置，以及保存。每次调用得到独立的实例。 */
export function useSettings() {
  const saved = ref<api.Settings | null>(null)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      saved.value = await api.getSettings()
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  async function save(next: api.SettingsInput) {
    saved.value = await api.updateSettings(next)
  }

  return { saved, loadError, load, save }
}
