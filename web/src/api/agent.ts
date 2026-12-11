import { postStream, request } from './client'

export interface AgentStatus {
  base_url: string
  model: string
  /** 是否保存了 API Key；它只写不读，这里没有它。 */
  key_set: boolean
  /** 地址与模型都配了，可以对话。 */
  enabled: boolean
  /** 记忆开着。 */
  memory: boolean
}

export interface AgentMemory {
  /** 一行一条。 */
  text: string
  /** 留着整理前的版本。 */
  can_restore: boolean
  /** 上次整理时间；没整理过时没有。 */
  tidied_at?: string
}

export const getAgentSettings = () => request<AgentStatus>('GET', 'agent/settings')

/** apiKey 留空表示沿用已保存的；换了地址时后端不让沿用。 */
export const saveAgentSettings = (baseUrl: string, model: string, apiKey: string) =>
  request<AgentStatus>('PUT', 'agent/settings', { base_url: baseUrl, model, api_key: apiKey })

export const clearAgentSettings = () => request<void>('DELETE', 'agent/settings')

export const setAgentMemory = (on: boolean) => request<AgentStatus>('PUT', 'agent/settings', { memory: on })

export const getMemory = () => request<AgentMemory>('GET', 'agent/memory')
/** base 是改之前读到的全文；记忆在这期间变了时后端不保存（409 memory_changed）。 */
export const saveMemory = (base: string, text: string) => request<AgentMemory>('PUT', 'agent/memory', { base, text })
export const forgetMemory = (text: string) => request<void>('DELETE', 'agent/memory/entries', { text })
export const restoreMemory = () => request<AgentMemory>('POST', 'agent/memory/restore')

/** 提问。回答是事件流（见 utils/agent 的 AgentEvent），由调用方读 body。 */
export const openChat = (messages: { role: string; content: string }[], signal: AbortSignal) => postStream('agent/chat', { messages }, signal)
