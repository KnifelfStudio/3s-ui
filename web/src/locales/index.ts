import en from './en'
import enBackend from './en/backend'
import zhCN from './zh-CN'

/** 可选的界面语言。名称总用该语言自己的写法，不随当前语言翻译。 */
export const LOCALES = [
  { code: 'zh-CN', name: '中文' },
  { code: 'en', name: 'English' },
] as const

export type Locale = (typeof LOCALES)[number]['code']

export const messages: Record<Locale, typeof zhCN> = { 'zh-CN': zhCN, en }

/**
 * 后端目录文字（字段定义、条件、通知类型等）的译文，按 key 查（见 utils/backendText.ts）。中文界面直接用服务端原文，所以没有 zh-CN；
 * 加一种语言时在这里加一份，缺的键退回原文。
 */
export const backendOverlays: Partial<Record<Locale, Record<string, string>>> = { en: enBackend }
