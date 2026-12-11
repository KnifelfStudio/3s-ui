import { request } from './client'

export interface AgentStatus {
  base_url: string
  model: string
  /** 是否保存了 API Key；它只写不读，这里没有它。 */
  key_set: boolean
  /** 地址与模型都配了，可以对话。 */
  enabled: boolean
}

export const getAgentSettings = () => request<AgentStatus>('GET', 'agent/settings')

/** apiKey 留空表示沿用已保存的；换了地址时后端不让沿用。 */
export const saveAgentSettings = (baseUrl: string, model: string, apiKey: string) =>
  request<AgentStatus>('PUT', 'agent/settings', { base_url: baseUrl, model, api_key: apiKey })

export const clearAgentSettings = () => request<void>('DELETE', 'agent/settings')
