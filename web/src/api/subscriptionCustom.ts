import { request } from './client'

/** 订阅的自定义规则：Clash 语法的文本，一行一条，写进 Clash 与 sing-box 订阅、排在分流表之前；空串表示没有。 */
export interface CustomRules {
  rules: string
}

export const getCustomRules = () => request<CustomRules>('GET', 'subscription/custom-rules')
/** 整体替换，只影响之后拉取的订阅；不合法时错误里有出错的行号。 */
export const setCustomRules = (rules: string) => request<CustomRules>('PUT', 'subscription/custom-rules', { rules })

/** 有模板的订阅格式：sing-box 的模板是 JSON，Clash 的是 YAML。 */
export type TemplateFormat = 'sing-box' | 'clash'

export interface SubscriptionTemplate {
  template: string
}

export const getTemplate = (f: TemplateFormat) => request<SubscriptionTemplate>('GET', `subscription/templates/${f}`)
/** 整体替换，只影响之后拉取的订阅；不是对象时 400。 */
export const setTemplate = (f: TemplateFormat, template: string) =>
  request<SubscriptionTemplate>('PUT', `subscription/templates/${f}`, { template })
