<script setup lang="ts">
import { Download, Pause, Play, Trash2 } from '@lucide/vue'
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import type { LogLevel, LogSource } from '../api/logs'
import CopyButton from './CopyButton.vue'
import LogLevelCard from './LogLevelCard.vue'
import LogViewer from './LogViewer.vue'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import { useLogStream, type StreamState } from '../composables/useLogStream'
import { t } from '../i18n'
import { LEVEL_LABELS, LOG_LEVELS, logText } from '../utils/logs'

// 总览「日志」弹窗的内容：实时日志与日志级别。弹窗关闭即卸载，useLogStream 在卸载时断开 SSE，不留后台连接。
const source = ref<LogSource>('core')
/** 显示级别：只给不低于它的行（服务端过滤），不改变产生什么日志。 */
const level = ref<LogLevel>('info')
const follow = ref(true)

const { lines, state, error, clear } = useLogStream(source, level)

// 单选的按钮组再点一次已选中的会得到空值，忽略它（来源总得选一个）。
function pickSource(v: unknown) {
  if (v === 'core' || v === 'panel') source.value = v
}

const levelItems = computed(() => LOG_LEVELS.map((l) => ({ label: t('logs.atLeast', { level: LEVEL_LABELS[l] }), value: l })))
const STATE_COLORS: Record<StreamState, string> = { connecting: 'secondary', live: 'success', retrying: 'warning' }

const text = computed(() => logText(lines.value))

function download() {
  const url = URL.createObjectURL(new Blob([text.value + '\n'], { type: 'text/plain;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = `3s-ui-${source.value}-${new Date().toISOString().replace(/[:.]/g, '-')}.log`
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <SectionCard>
      <div class="flex flex-col gap-3">
        <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
          <ToggleGroup type="single" variant="outline" size="sm" :spacing="1" :model-value="source" :aria-label="t('overview.dialogs.logs')" @update:model-value="pickSource">
            <ToggleGroupItem value="core">sing-box</ToggleGroupItem>
            <ToggleGroupItem value="panel">{{ t('logs.panel') }}</ToggleGroupItem>
          </ToggleGroup>
          <Select v-model="level">
            <SelectTrigger size="sm" class="w-44" :aria-label="t('logs.showLevel')"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem v-for="l in levelItems" :key="l.value" :value="l.value">{{ l.label }}</SelectItem>
            </SelectContent>
          </Select>
          <StatusTag :tone="STATE_COLORS[state]">{{ t(`logs.states.${state}`) }}</StatusTag>
          <div class="ml-auto flex flex-wrap items-center gap-2">
            <Button type="button" variant="outline" size="sm" @click="follow = !follow">
              <component :is="follow ? Pause : Play" data-icon="inline-start" />
              {{ follow ? t('logs.pause') : t('logs.resume') }}
            </Button>
            <Button type="button" variant="outline" size="sm" @click="clear">
              <Trash2 data-icon="inline-start" />
              {{ t('logs.clear') }}
            </Button>
            <CopyButton :text="text" />
            <Button type="button" variant="outline" size="sm" :disabled="!lines.length" @click="download">
              <Download data-icon="inline-start" />
              {{ t('logs.download') }}
            </Button>
          </div>
        </div>
        <Notice v-if="error" tone="warning">{{ error }}</Notice>
        <LogViewer v-model:follow="follow" :lines="lines" />
        <p class="text-sm text-muted-foreground">{{ t('logs.footnote') }}</p>
      </div>
    </SectionCard>
    <LogLevelCard />
  </div>
</template>
