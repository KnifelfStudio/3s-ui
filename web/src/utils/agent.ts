import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import { t } from '../i18n'

// 对话在页面里的形状与它的纯逻辑：把事件流叠到回答上、给流里的错误配文案、挑出要带给后端的历史。

export interface Step {
  id: string
  tool: string
  args: string
  /** 实际发给模型的数据；还没查完时没有。 */
  data?: string
  failed?: boolean
}

export interface Turn {
  role: 'user' | 'assistant'
  content: string
  steps: Step[]
  error?: string
}

export interface AgentEvent {
  type: 'start' | 'step' | 'result' | 'answer' | 'error'
  id?: string
  tool?: string
  args?: string
  text?: string
  code?: string
  failed?: boolean
}

export function applyEvent(turn: Turn, ev: AgentEvent): Turn {
  switch (ev.type) {
    case 'step':
      return { ...turn, steps: [...turn.steps, { id: ev.id ?? '', tool: ev.tool ?? '', args: ev.args ?? '' }] }
    case 'result': {
      // 有的接口每一轮都从头编号，所以找还没有结果的那一步。
      const i = turn.steps.findIndex((s) => s.id === (ev.id ?? '') && s.data === undefined)
      if (i < 0) return turn
      return { ...turn, steps: turn.steps.map((s, j) => (j === i ? { ...s, data: ev.text ?? '', failed: !!ev.failed } : s)) }
    }
    case 'answer':
      return { ...turn, content: ev.text ?? '' }
    case 'error':
      return { ...turn, error: ev.text ?? '' }
    default:
      return turn
  }
}

/** 流里的 error 事件给人看的话：模型接口的原话是关键信息，其余按错误码取文案。 */
export function eventError(ev: AgentEvent): string {
  if (ev.code === 'model_error') return t('agent.modelError', { message: ev.text })
  return errorText(new ApiError(500, ev.code ?? 'internal', ev.text ?? ''))
}

/** 后端请求体上限是 64 KiB，历史最多用掉这么多。 */
const HISTORY_BYTES = 48 * 1024

/** 只带说过的话（工具结果不回传，没得到回答的轮次不带），太长时丢掉最早的；提问本身总在。 */
export function historyFor(turns: Turn[]): { role: Turn['role']; content: string }[] {
  const said = turns.filter((t) => t.content.trim()).map(({ role, content }) => ({ role, content }))
  const encoder = new TextEncoder()
  let size = 0
  let from = said.length
  while (from > 0) {
    size += encoder.encode(JSON.stringify(said[from - 1])).length + 1
    if (size > HISTORY_BYTES && from < said.length) break
    from--
  }
  // 从一个提问开始：有的接口不接受以助手的话开头。
  while (said[from]?.role === 'assistant') from++
  return said.slice(from)
}
