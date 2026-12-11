<script setup lang="ts">
import { CircleCheck, CircleMinus, CircleX } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { useAgentChat } from '../composables/useAgentChat'
import { t, tOr } from '../i18n'
import type { Step } from '../utils/agent'
import { toneTextClass } from '../utils/tone'

/** running：这一轮回答还在进行，没有结果的步骤是"正在查"，否则是没查完。 */
defineProps<{ steps: Step[]; running: boolean }>()

const { forgotten, forget } = useAgentChat()
</script>

<template>
  <ul v-if="steps.length" class="flex flex-col gap-1 text-sm">
    <li v-for="(s, i) in steps" :key="i">
      <!-- 记忆的写入要当场看得见、撤得掉，所以不折叠 -->
      <div v-if="s.tool === 'remember' && s.data !== undefined" class="text-muted-foreground flex items-start gap-2">
        <CircleX v-if="s.failed" class="mt-0.5 size-4 shrink-0" :class="toneTextClass('error')" aria-hidden="true" />
        <CircleCheck v-else class="mt-0.5 size-4 shrink-0" :class="toneTextClass('success')" aria-hidden="true" />
        <span class="min-w-0 wrap-anywhere">{{ s.failed ? t('agent.notRemembered', { reason: s.data }) : t('agent.remembered', { entry: s.data }) }}</span>
        <template v-if="!s.failed">
          <span v-if="forgotten.has(s)" class="shrink-0">{{ t('agent.undone') }}</span>
          <Button v-else type="button" variant="link" class="h-auto shrink-0 p-0" @click="forget(s)">{{ t('agent.undo') }}</Button>
        </template>
      </div>
      <!-- 可展开，看到实际发给模型的数据 -->
      <details v-else>
        <summary class="text-muted-foreground flex cursor-pointer items-center gap-2">
          <Spinner v-if="s.data === undefined && running" class="size-4 shrink-0" />
          <CircleMinus v-else-if="s.data === undefined" class="size-4 shrink-0" aria-hidden="true" />
          <CircleX v-else-if="s.failed" class="size-4 shrink-0" :class="toneTextClass('error')" aria-hidden="true" />
          <CircleCheck v-else class="size-4 shrink-0" :class="toneTextClass('success')" aria-hidden="true" />
          {{ tOr(`agent.tools.${s.tool}`, s.tool) }}
        </summary>
        <div class="mt-1 flex flex-col gap-1 pl-6">
          <template v-if="s.args && s.args !== '{}'">
            <div class="text-muted-foreground text-xs">{{ t('agent.args') }}</div>
            <pre class="bg-muted overflow-x-auto rounded-md p-2 text-xs">{{ s.args }}</pre>
          </template>
          <template v-if="s.data !== undefined">
            <div class="text-muted-foreground text-xs">{{ t('agent.data') }}</div>
            <pre class="bg-muted max-h-64 overflow-auto rounded-md p-2 text-xs whitespace-pre-wrap wrap-anywhere">{{ s.data }}</pre>
          </template>
        </div>
      </details>
    </li>
  </ul>
</template>
