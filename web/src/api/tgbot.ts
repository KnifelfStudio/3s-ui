import { request } from './client'

/**
 * off 关着；starting 刚打开、第一次轮询还没回来；running 最近一次轮询成功；
 * error 连不上 Telegram 或通知里没有 Token，正在重试；rejected Telegram 拒绝了 Token，已停止轮询。
 */
export type TgBotState = 'off' | 'starting' | 'running' | 'error' | 'rejected'

/** 运行情况（只在内存里，面板重启后从头计）。 */
export interface TgBotStatus {
  state: TgBotState
  /** 最近一次失败的原因（Telegram 的原话或连接错误）；之后轮询成功一次就清空。 */
  last_error: string
  last_error_at: string | null
  /** 最近一次成功的轮询：与 Telegram 是通的。 */
  last_poll_at: string | null
  /** 最近一次处理白名单里的命令。 */
  last_command_at: string | null
}

/** Telegram Bot 的设置。没有 Token：它在通知通道里，这里只说有没有可用的。 */
export interface TgBot {
  enabled: boolean
  /** 白名单：只有这些人在与 Bot 的私聊里发的命令会被处理。升序。 */
  allowed_chat_ids: number[]
  max_allowed: number
  /** 通知的 Telegram 通道里有可用的 Bot Token。 */
  token_ready: boolean
  status: TgBotStatus
}

export const getTgBot = () => request<TgBot>('GET', 'tgbot')

/** 整体替换，保存即生效。 */
export const updateTgBot = (enabled: boolean, ids: number[]) => request<TgBot>('PUT', 'tgbot', { enabled, allowed_chat_ids: ids })
