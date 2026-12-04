import { request } from './client'

/** 设置里的「核心模板」：一段 JSON 对象文本，空串表示没有模板。 */
export interface CoreTemplate {
  template: string
}

export const getCoreTemplate = () => request<CoreTemplate>('GET', 'core/template')
/** 整体替换。内容变了会重启核心；失败（sing-box 拒绝、核心起不来）时整体回滚，错误里是 sing-box 的原话。 */
export const setCoreTemplate = (template: string) => request<CoreTemplate>('PUT', 'core/template', { template })
