import { ref } from 'vue'
import * as api from '../api/certs'
import { errorText } from '../api/errors'

/**
 * DNS 提供商的状态（只有字段定义与"已设置"，没有凭据的值）与保存、清除。每次调用得到独立的实例。
 * 凭据只作为参数经过这里，不留在任何状态里：输入框归调用方，保存成功就清空。
 */
export function useDnsProviders() {
  /** null 表示还没读到。 */
  const providers = ref<api.DnsProvider[] | null>(null)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      providers.value = await api.listDnsProviders()
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  async function save(id: string, credentials: Record<string, string>) {
    const next = await api.setDnsProvider(id, credentials)
    providers.value = providers.value?.map((p) => (p.id === id ? next : p)) ?? [next]
  }

  async function clear(id: string) {
    await api.deleteDnsProvider(id)
    await load()
  }

  return { providers, loadError, load, save, clear }
}
