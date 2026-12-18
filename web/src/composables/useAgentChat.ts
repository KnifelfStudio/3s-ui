import { reactive, ref, shallowRef } from 'vue'
import { toast } from 'vue-sonner'
import { forgetMemory, openChat } from '../api/agent'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import { applyEvent, eventError, historyFor, type AgentEvent, type Step, type Turn } from '../utils/agent'
import { createSSEParser } from '../utils/logs'
import { useAgentSettings } from './useAgentSettings'

// 模块级：面板收起、换页面时对话保留；不落任何存储，刷新即清空。
const turns = shallowRef<Turn[]>([])
const sending = ref(false)
let controller: AbortController | undefined

/** 提问。空话和上一个回答还没结束时不发，返回 false（输入框保留内容）。 */
function send(text: string): boolean {
  const content = text.trim()
  if (!content || sending.value) return false
  const asked: Turn[] = [...turns.value, { role: 'user', content, steps: [] }]
  let answer: Turn = { role: 'assistant', content: '', steps: [] }
  const ctl = new AbortController()
  controller = ctl
  const update = (next: Turn) => {
    answer = next
    // 对话被清掉（reset）之后，在途请求的收尾不能再把内容写回来。
    if (controller === ctl) turns.value = [...asked, answer]
  }
  update(answer)
  sending.value = true

  void (async () => {
    try {
      const res = await openChat(historyFor(asked), ctl.signal)
      if (!res.body) throw new ApiError(0, 'network', 'no response body')
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
      const parser = createSSEParser()
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        for (const { data } of parser.push(value)) {
          const ev = JSON.parse(data) as AgentEvent
          update(applyEvent(answer, ev.type === 'error' ? { ...ev, text: eventError(ev) } : ev))
        }
      }
      if (!answer.content && !answer.error) update({ ...answer, error: t('agent.disconnected') })
    } catch (e) {
      update({ ...answer, error: ctl.signal.aborted ? t('agent.stopped') : errorText(e) })
      // 设置在别处被清掉了：重新读一次，输入框换成"去配置"。
      if (e instanceof ApiError && e.code === 'agent_not_configured') void useAgentSettings().load()
    } finally {
      sending.value = false
    }
  })()
  return true
}

const stop = () => controller?.abort()

/** 清空对话并中止在途的回答：退出登录时调用，对话里有服务器的诊断信息，不该留给下一个登录的人。 */
function reset() {
  controller?.abort()
  controller = undefined
  turns.value = []
  sending.value = false
}

// 撤销过的"已记住"。步骤查完就不再换对象，按它记，面板收起再打开还在。
const forgotten = reactive(new WeakSet<Step>())

/** 撤销记下的那一条（步骤的 data 就是它的原文）。 */
async function forget(step: Step) {
  try {
    await forgetMemory(step.data ?? '')
    forgotten.add(step)
  } catch (e) {
    toast.error(errorText(e))
  }
}

export const useAgentChat = () => ({ turns, sending, send, stop, reset, forgotten, forget })
