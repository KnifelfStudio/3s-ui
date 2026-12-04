import { request, stream } from './client'

export type LogSource = 'core' | 'panel'
export type LogLevel = 'trace' | 'debug' | 'info' | 'warn' | 'error'

/** 一行日志。text 已去掉 sing-box 自己的时间与级别前缀、ANSI 颜色码与控制字符，按纯文本显示。 */
export interface LogEntry {
  /** 事件 id，断线重连时作为 Last-Event-ID 带回去。 */
  id: string
  seq: number
  time: string
  level: LogLevel
  text: string
}

/** 两个"产生什么级别"的设置，以及各自可选的值（从详细到简略）。 */
export interface LogSettings {
  panel_level: LogLevel
  core_level: LogLevel
  panel_levels: LogLevel[]
  core_levels: LogLevel[]
}

export const getLogSettings = () => request<LogSettings>('GET', 'logs/settings')
/** 整体替换。core_level 变了会重启核心。 */
export const setLogSettings = (panel: LogLevel, core: LogLevel) =>
  request<LogSettings>('PUT', 'logs/settings', { panel_level: panel, core_level: core })

/** 打开 SSE 日志流：先回放最近 tail 行（带 lastId 时改为从它之后续传），再推送新行；只给不低于 level 的行。 */
export function openLogStream(source: LogSource, level: LogLevel, tail: number, lastId: string, signal: AbortSignal) {
  const q = new URLSearchParams({ source, level, tail: String(tail) })
  return stream(`logs/stream?${q}`, { headers: lastId ? { 'Last-Event-ID': lastId } : {}, signal })
}
