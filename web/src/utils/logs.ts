import { ApiError } from '../api/client'
import type { LogEntry, LogLevel } from '../api/logs'
import { t } from '../i18n'

/** 从详细到简略。显示级别的下拉用它。 */
export const LOG_LEVELS: LogLevel[] = ['trace', 'debug', 'info', 'warn', 'error']

export const LEVEL_LABELS: Record<LogLevel, string> = {
  trace: 'TRACE',
  debug: 'DEBUG',
  info: 'INFO',
  warn: 'WARN',
  error: 'ERROR',
}

/** 级别的颜色（主题令牌名）；空串即正文颜色。 */
export const LEVEL_COLORS: Record<LogLevel, string> = {
  trace: 'outline',
  debug: 'on-surface-variant',
  info: 'primary',
  warn: 'warning',
  error: 'error',
}

/** 页面上一行：日志，或"跟不上、跳过了 N 行"的提示。 */
export type LogLine = { key: string; entry: LogEntry; missed?: undefined } | { key: string; entry?: undefined; missed: number }

/** 一个 SSE 事件。只有 id 没有 data 的事件只用来推进 Last-Event-ID（被级别过滤掉的行）。 */
export interface SSEEvent {
  id?: string
  event: string
  data: string
}

/**
 * 增量解析 SSE（text/event-stream）：push 收到的文本块，返回其中完整的事件，不完整的部分留到下一块。
 * 只实现这里用得到的部分：id、event、data（多行用换行连接）、注释行（心跳）忽略；行尾兼容 \r\n 与 \r。
 */
export function createSSEParser() {
  let buf = ''
  let cur: { id?: string; event: string; data: string[] } = { event: '', data: [] }
  return {
    push(chunk: string): SSEEvent[] {
      buf += chunk
      const out: SSEEvent[] = []
      const lines = buf.split(/\r\n|\r|\n/)
      buf = lines.pop() ?? '' // 最后一段可能还没收完
      for (const line of lines) {
        if (line === '') {
          if (cur.id !== undefined || cur.data.length > 0) {
            out.push({ id: cur.id, event: cur.event, data: cur.data.join('\n') })
          }
          cur = { event: '', data: [] }
          continue
        }
        if (line.startsWith(':')) continue
        const i = line.indexOf(':')
        const field = i < 0 ? line : line.slice(0, i)
        let value = i < 0 ? '' : line.slice(i + 1)
        if (value.startsWith(' ')) value = value.slice(1)
        if (field === 'id') cur.id = value
        else if (field === 'event') cur.event = value
        else if (field === 'data') cur.data.push(value)
      }
      return out
    },
  }
}

/** 追加并只保留最新的 cap 行（页面上的行数有上限，超出丢最旧的）。 */
export function appendCapped<T>(list: T[], items: T[], cap: number): T[] {
  const all = items.length ? list.concat(items) : list
  return all.length > cap ? all.slice(all.length - cap) : all
}

/** 第 attempt 次重连（从 0 起）前等多久：1、2、4… 秒，至多 30 秒。 */
export function retryDelay(attempt: number): number {
  return Math.min(30_000, 1000 * 2 ** Math.max(0, attempt))
}

/** 滚动位置离底部不到 threshold 像素就算"在底部"（跟随新行）。 */
export function nearBottom(scrollTop: number, scrollHeight: number, clientHeight: number, threshold = 24): boolean {
  return scrollHeight - scrollTop - clientHeight <= threshold
}

/** 一行日志的时间，本地时区，精确到毫秒，如 "14:03:05.123"。 */
export function formatLogTime(iso: string): string {
  const d = new Date(iso)
  const pad = (n: number, w = 2) => String(n).padStart(w, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${pad(d.getMilliseconds(), 3)}`
}

/** 复制、下载用的纯文本，一行一条。 */
export function logText(lines: LogLine[]): string {
  return lines
    .map((l) =>
      l.entry ? `${formatLogTime(l.entry.time)} ${LEVEL_LABELS[l.entry.level].padEnd(5)} ${l.entry.text}` : t('logs.missedPlain', { n: l.missed }),
    )
    .join('\n')
}

/** 连接失败的说明；401 不在这里（全局处理会回登录页）。 */
export function streamErrorText(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === 'too_many_streams') return t('logs.tooManyStreams')
    if (err.status === 0) return t('logs.disconnected')
    return t('logs.streamError', { status: err.status, code: err.code })
  }
  return t('logs.disconnected')
}
