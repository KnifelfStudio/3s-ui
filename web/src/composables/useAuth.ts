import { computed, ref } from 'vue'
import * as api from '../api/auth'
import { ApiError } from '../api/client'

// 登录状态是整个应用共享的单例，所以放在模块作用域；各处通过 useAuth() 取用。
const username = ref<string | null>(null)
/** 账号还是默认凭据：外壳据此弹出不能关的"修改账号"窗口。 */
const mustChange = ref(false)
const checked = ref(false)
let probing: Promise<void> | null = null

export function useAuth() {
  const isAuthenticated = computed(() => username.value !== null)

  /** 首次调用时向后端探测一次会话是否有效；路由守卫在每次导航前等待它。 */
  function ensureLoaded(): Promise<void> {
    if (checked.value) return Promise.resolve()
    let transient = false
    probing ??= api
      .getAccount()
      .then((a) => {
        username.value = a.username
        mustChange.value = a.must_change
      })
      .catch((e) => {
        // 401 就是没登录。网络或服务端错误只说明这次没探测成：先落到登录页，但不记成"已探测"，下一次导航再试，
        // 否则面板重启的几秒钟里刷新页面，会话明明有效也得重新登录。
        username.value = null
        transient = !(e instanceof ApiError && e.status === 401)
      })
      .finally(() => {
        checked.value = !transient
        probing = null
      })
    return probing
  }

  async function login(name: string, password: string, code?: string, turnstileToken?: string) {
    const a = await api.login(name, password, code, turnstileToken)
    username.value = a.username
    mustChange.value = a.must_change
  }

  async function logout() {
    try {
      await api.logout()
    } finally {
      clear() // 即使请求失败也在本地登出；服务端会话到期后自然失效
    }
  }

  async function updateAccount(update: api.AccountUpdate) {
    const a = await api.updateAccount(update)
    username.value = a.username
    mustChange.value = a.must_change
  }

  /** 本地清除登录状态（会话已失效时由全局 401 处理调用）。 */
  function clear() {
    username.value = null
    mustChange.value = false
  }

  return { username, mustChange, isAuthenticated, ensureLoaded, login, logout, updateAccount, clear }
}
