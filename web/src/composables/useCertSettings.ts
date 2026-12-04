import { ref } from 'vue'
import * as api from '../api/certs'
import { errorText } from '../api/errors'

/** ACME 设置：服务端当前保存的值（含可选 CA 列表）与保存。每次调用得到独立的实例。 */
export function useCertSettings() {
  const saved = ref<api.CertSettingsView | null>(null)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      saved.value = await api.getCertSettings()
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  async function save(next: api.CertSettings) {
    saved.value = await api.updateCertSettings(next)
  }

  return { saved, loadError, load, save }
}
