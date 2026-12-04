import { createI18n } from 'vue-i18n'
import { LOCALES, messages, type Locale } from './locales'

export { LOCALES, type Locale }

const STORAGE_KEY = 'locale'

function isLocale(v: unknown): v is Locale {
  return LOCALES.some((l) => l.code === v)
}

/** 语言的取法：用户选过的 → 浏览器语言（zh* 是中文，其余英文）→ 中文。 */
export function pickLocale(saved: string | null, browser: string | undefined): Locale {
  if (isLocale(saved)) return saved
  if (browser) return /^zh\b/i.test(browser) ? 'zh-CN' : 'en'
  return 'zh-CN'
}

function savedLocale(): string | null {
  try {
    return localStorage.getItem(STORAGE_KEY)
  } catch {
    return null // 隐私模式等场景下 localStorage 不可用
  }
}

const initial = pickLocale(savedLocale(), typeof navigator === 'undefined' ? undefined : navigator.language)

// 全局只有一个作用域：组件与 utils 都直接用这里导出的 t，切换语言时依赖 locale 的 computed 与渲染会自己重算。
export const i18n = createI18n({
  legacy: false,
  locale: initial,
  fallbackLocale: 'zh-CN',
  // 界面从不用 v-html 渲染文案，文案里的尖括号（如 <节点地址>）只是字面文字，不用为它告警。
  warnHtmlMessage: false,
  messages,
})

export const t = i18n.global.t

/** 按键取文案，没有这个键时返回 fallback：后端将来多出的枚举值（状态、原因码……）原样显示而不是显示键名。 */
export function tOr(key: string, fallback: string, params: Record<string, unknown> = {}): string {
  return i18n.global.te(key) ? t(key, params) : fallback
}

/** 当前语言，日期与数字格式化（Intl）用它。 */
export function currentLocale(): Locale {
  return i18n.global.locale.value as Locale
}

function applyLang(l: Locale) {
  if (typeof document !== 'undefined') document.documentElement.lang = l
}
applyLang(initial)

/** 切换界面语言并记住选择（记不住不影响本次切换）。 */
export function setLocale(l: Locale) {
  i18n.global.locale.value = l
  applyLang(l)
  try {
    localStorage.setItem(STORAGE_KEY, l)
  } catch {
    // 同上
  }
}
