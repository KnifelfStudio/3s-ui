import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/twofactor'

// 两步验证是否开启：设置页「安全与账号」标签里的卡片要据此显示启用还是停用，所以状态放在模块作用域，各处共享。
/** null 表示还在加载。 */
const enabled = ref<boolean | null>(null)
const loadError = ref('')

/** 每次都向后端取最新状态：reset-admin 等命令行操作可能在页面之外改了它。 */
async function load() {
  loadError.value = ''
  try {
    enabled.value = (await api.getTwoFactorStatus()).enabled
  } catch (e) {
    loadError.value = errorText(e)
  }
}

const setup = () => api.setupTwoFactor()

async function enable(code: string) {
  await api.enableTwoFactor(code)
  enabled.value = true
}

async function disable() {
  await api.disableTwoFactor()
  enabled.value = false
}

/** 两步验证的状态与操作。 */
export function useTwoFactor() {
  return { enabled, loadError, load, setup, enable, disable }
}
