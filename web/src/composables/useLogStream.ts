import { onBeforeUnmount, onMounted, ref, shallowRef, watch, type Ref } from 'vue'
import { ApiError } from '../api/client'
import { openLogStream, type LogEntry, type LogLevel, type LogSource } from '../api/logs'
import { appendCapped, createSSEParser, retryDelay, streamErrorText, type LogLine } from '../utils/logs'

/** 页面上至多保留的行数，超出丢最旧的。 */
export const MAX_LINES = 5000
/** 连上时回放的行数。 */
const TAIL = 500
/** 服务端每 20 秒发一次心跳；这么久什么都没收到就当连接已经死了（断网时 TCP 可能迟迟不报错），主动重连。 */
const STALL_MS = 50_000

export type StreamState = 'connecting' | 'live' | 'retrying'

/**
 * 总览「日志」弹窗里的实时流：source 或 level 变了就清屏、重新连上（回放最近 TAIL 行）；断线后按指数退避重连，
 * 带上最后收到的事件 id 续传（不重复、不遗漏，中间被服务端覆盖掉的行显示为一条"跳过了 N 行"）。
 * 401（会话过期）由 API 客户端的全局处理回到登录页，这里不再重连。
 */
export function useLogStream(source: Ref<LogSource>, level: Ref<LogLevel>) {
  const lines = shallowRef<LogLine[]>([])
  const state = ref<StreamState>('connecting')
  const error = ref('')

  let controller: AbortController | undefined
  let lastId = ''
  let attempt = 0
  let retryTimer: ReturnType<typeof setTimeout> | undefined
  let stallTimer: ReturnType<typeof setTimeout> | undefined
  let stopped = false
  let notices = 0 // "跳过了 N 行"提示的 key

  // 新行先攒着，每帧最多更新一次列表：日志很密时不必每行都触发一次重绘。
  let pending: LogLine[] = []
  let frame: number | undefined
  function enqueue(line: LogLine) {
    pending.push(line)
    if (pending.length > MAX_LINES) pending = pending.slice(-MAX_LINES) // 标签页在后台时帧不会来
    frame ??= requestAnimationFrame(() => {
      frame = undefined
      lines.value = appendCapped(lines.value, pending, MAX_LINES)
      pending = []
    })
  }

  function handle(ev: { id?: string; event: string; data: string }) {
    if (ev.id !== undefined) lastId = ev.id
    if (ev.event === 'missed') {
      const n = Number(JSON.parse(ev.data).count) || 0
      if (n > 0) enqueue({ key: `missed-${++notices}`, missed: n })
    } else if (ev.data) {
      const entry = JSON.parse(ev.data) as LogEntry
      enqueue({ key: entry.id, entry })
    }
  }

  async function connect() {
    clearTimeout(retryTimer)
    controller?.abort()
    const ctl = new AbortController()
    controller = ctl
    state.value = attempt === 0 ? 'connecting' : 'retrying'
    const resetStall = () => {
      clearTimeout(stallTimer)
      stallTimer = setTimeout(() => ctl.abort(), STALL_MS)
    }
    try {
      resetStall()
      const res = await openLogStream(source.value, level.value, TAIL, lastId, ctl.signal)
      if (!res.body) throw new ApiError(0, 'network', 'no response body')
      state.value = 'live'
      error.value = ''
      attempt = 0
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
      const parser = createSSEParser()
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        resetStall()
        for (const ev of parser.push(value)) handle(ev)
      }
      // 服务端结束了流（面板在重启）：照常重连。
      error.value = streamErrorText(null)
    } catch (e) {
      if (ctl !== controller || stopped) return // 被新的连接或卸载取代
      if (e instanceof ApiError && e.code === 'unauthorized') {
        stop()
        return
      }
      error.value = streamErrorText(e)
    } finally {
      clearTimeout(stallTimer)
    }
    if (ctl !== controller || stopped) return
    state.value = 'retrying'
    retryTimer = setTimeout(connect, retryDelay(attempt++))
  }

  /** 换来源或显示级别：从头来过。 */
  function restart() {
    lastId = ''
    attempt = 0
    pending = []
    lines.value = []
    void connect()
  }

  function stop() {
    stopped = true
    clearTimeout(retryTimer)
    clearTimeout(stallTimer)
    if (frame !== undefined) cancelAnimationFrame(frame)
    controller?.abort()
  }

  /** 清屏只清页面上的，不影响服务端的缓冲区，也不影响续传。 */
  function clear() {
    pending = []
    lines.value = []
  }

  watch([source, level], restart)
  onMounted(connect)
  onBeforeUnmount(stop)

  return { lines, state, error, clear }
}
