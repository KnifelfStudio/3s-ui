import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/tokens'

/** API Token 列表与操作。列表只属于设置页的「安全与账号」标签，每次调用得到独立的实例。 */
export function useApiTokens() {
  const tokens = ref<api.ApiToken[]>([])
  const loaded = ref(false)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    try {
      tokens.value = await api.listTokens()
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  /** 返回含明文 token 的创建结果；列表里只保留不含明文的部分。 */
  async function create(note: string): Promise<api.CreatedApiToken> {
    const created = await api.createToken(note.trim())
    const { token: _token, ...meta } = created
    tokens.value = [meta, ...tokens.value]
    return created
  }

  async function revoke(id: number) {
    await api.revokeToken(id)
    tokens.value = tokens.value.filter((t) => t.id !== id)
  }

  return { tokens, loaded, loadError, load, create, revoke }
}
