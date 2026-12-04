import { computed, ref } from 'vue'

export type ThemeMode = 'dark' | 'light'

const STORAGE_KEY = 'theme-mode'
type KeyValueStore = Pick<Storage, 'getItem'>

/** 暗色为默认；只有用户明确切换到亮色后才记住亮色。 */
export function loadThemeMode(storage: () => KeyValueStore = () => localStorage): ThemeMode {
  try {
    return storage().getItem(STORAGE_KEY) === 'light' ? 'light' : 'dark'
  } catch {
    return 'dark' // 隐私模式等场景下 localStorage 不可用
  }
}

// 模块级：外壳、登录页与根组件共用一份，切换一处全局生效。
const mode = ref<ThemeMode>(loadThemeMode())

/** 暗色是 <html> 上的 dark 类（Tailwind 与 shadcn 的约定）；color-scheme 让原生滚动条与控件跟着变。 */
export function applyThemeMode(m: ThemeMode) {
  mode.value = m
  document.documentElement.classList.toggle('dark', m === 'dark')
  document.documentElement.style.colorScheme = m
}

export function useThemeMode() {
  const isDark = computed(() => mode.value === 'dark')

  function toggle() {
    const next: ThemeMode = isDark.value ? 'light' : 'dark'
    applyThemeMode(next)
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch {
      // 记不住偏好不影响本次切换
    }
  }

  return { isDark, mode, toggle }
}
