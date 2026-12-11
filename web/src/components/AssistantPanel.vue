<script setup lang="ts">
import { ArrowUp, Square, Stethoscope } from '@lucide/vue'
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { useAgentChat } from '../composables/useAgentChat'
import { useAgentSettings } from '../composables/useAgentSettings'
import { useDiagnostics } from '../composables/useDiagnostics'
import { usePanelNavigate } from '../composables/usePanelNavigate'
import { currentLocale, t } from '../i18n'
import AgentAnswer from './AgentAnswer.vue'
import AgentSteps from './AgentSteps.vue'
import DiagnosticsPanel from './DiagnosticsPanel.vue'
import Notice from './Notice.vue'

/** 点了跳转链接：手机上外层据此收起抽屉。 */
const emit = defineEmits<{ navigate: [] }>()

const go = usePanelNavigate(() => emit('navigate'))
const { report, running, run } = useDiagnostics()
const { status, load } = useAgentSettings()
const { turns, sending, send, stop } = useAgentChat()
void load()

const ranAt = computed(() => (report.value ? new Date(report.value.ran_at).toLocaleTimeString(currentLocale()) : ''))

const scroller = useTemplateRef<HTMLElement>('scroller')
// 还在查时跟着步骤走到底；回答出来就停在它开头，长回答从头读（短的本来就滚到底了）。
function follow() {
  const el = scroller.value
  if (!el) return
  const answer = turns.value.at(-1)?.content ? el.lastElementChild : null
  el.scrollTop = answer ? el.scrollTop + answer.getBoundingClientRect().top - el.getBoundingClientRect().top : el.scrollHeight
}
watch(turns, () => nextTick(follow))
// 新的体检结果在最上面。
watch(report, () => nextTick(() => scroller.value && (scroller.value.scrollTop = 0)))
onMounted(() => {
  if (turns.value.length) void nextTick(follow)
})

const draft = ref('')
function submit() {
  if (send(draft.value)) draft.value = ''
}
// 输入法组字中的回车是在选字，不是发送（Safari 里它的 isComposing 为假，只能看 keyCode）。
function onEnter(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  submit()
}

</script>

<template>
  <div class="flex min-h-0 flex-1 flex-col">
    <div class="flex shrink-0 flex-wrap items-center justify-between gap-2 px-4 pt-4">
      <Button type="button" :disabled="running" @click="run">
        <Spinner v-if="running" data-icon="inline-start" />
        <Stethoscope v-else data-icon="inline-start" />
        {{ t('diag.run') }}
      </Button>
      <span v-if="report" class="text-muted-foreground text-xs">{{ t('diag.ranAt', { time: ranAt }) }}</span>
    </div>

    <div ref="scroller" class="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
      <DiagnosticsPanel @navigate="emit('navigate')" />

      <template v-for="(turn, i) in turns" :key="i">
        <div v-if="turn.role === 'user'" class="bg-muted ml-8 self-end rounded-lg px-3 py-2 text-sm whitespace-pre-wrap wrap-anywhere">{{ turn.content }}</div>
        <div v-else class="flex flex-col gap-2">
          <AgentSteps :steps="turn.steps" :running="sending && i === turns.length - 1" />
          <AgentAnswer v-if="turn.content" :text="turn.content" @navigate="emit('navigate')" />
          <Notice v-if="turn.error" tone="error">{{ turn.error }}</Notice>
          <div v-else-if="!turn.content && sending && i === turns.length - 1" class="text-muted-foreground flex items-center gap-2 text-sm">
            <Spinner class="size-4" />
            {{ t('agent.thinking') }}
          </div>
        </div>
      </template>
    </div>

    <div v-if="status" class="shrink-0 border-t p-3">
      <form v-if="status.enabled" class="flex items-end gap-2" @submit.prevent="submit">
        <Textarea v-model="draft" class="max-h-40 min-h-10" rows="1" :aria-label="t('agent.placeholder')" :placeholder="t('agent.placeholder')" @keydown.enter.exact="onEnter" />
        <Button v-if="sending" type="button" variant="outline" size="icon" :aria-label="t('agent.stop')" :title="t('agent.stop')" @click="stop">
          <Square />
        </Button>
        <Button v-else type="submit" size="icon" :disabled="!draft.trim()" :aria-label="t('agent.send')" :title="t('agent.send')">
          <ArrowUp />
        </Button>
      </form>
      <p v-else class="text-muted-foreground text-sm">
        {{ t('agent.notConfigured') }}
        <Button type="button" variant="link" class="h-auto p-0" @click="go({ target: 'settings-general' })">{{ t('agent.configure') }}</Button>
      </p>
    </div>
  </div>
</template>
