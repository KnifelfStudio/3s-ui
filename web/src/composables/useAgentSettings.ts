import { ref } from 'vue'
import * as api from '../api/agent'
import { errorText } from '../api/errors'

// 模块级：设置卡片与诊断面板看同一份，卡片里保存后面板的输入框立即可用。
/** null 表示还没读到。 */
const status = ref<api.AgentStatus | null>(null)
const error = ref('')

async function load() {
  error.value = ''
  try {
    status.value = await api.getAgentSettings()
  } catch (e) {
    error.value = errorText(e)
  }
}

async function save(baseUrl: string, model: string, apiKey: string) {
  status.value = await api.saveAgentSettings(baseUrl, model, apiKey)
}

async function clear() {
  await api.clearAgentSettings()
  await load()
}

async function setMemory(on: boolean) {
  status.value = await api.setAgentMemory(on)
}

export const useAgentSettings = () => ({ status, error, load, save, clear, setMemory })
