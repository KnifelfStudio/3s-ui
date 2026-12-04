<script setup lang="ts">
import { ArrowDown } from '@lucide/vue'
import { nextTick, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { formatLogTime, LEVEL_COLORS, LEVEL_LABELS, nearBottom, type LogLine } from '../utils/logs'
import { t } from '../i18n'
import { toneTextClass } from '../utils/tone'

const props = defineProps<{ lines: LogLine[] }>()
/** 跟随新行（自动滚到底）。用户往上滚就停，滚回底部或点「回到底部」再继续。 */
const follow = defineModel<boolean>('follow', { required: true })

const box = ref<HTMLElement>()

function toBottom() {
  const el = box.value
  if (el) el.scrollTop = el.scrollHeight
}

function onScroll() {
  const el = box.value
  if (el) follow.value = nearBottom(el.scrollTop, el.scrollHeight, el.clientHeight)
}

watch(
  () => props.lines,
  async () => {
    if (!follow.value) return
    await nextTick()
    toBottom()
  },
)
watch(follow, (on) => {
  if (on) void nextTick(toBottom)
})
</script>

<template>
  <div class="relative">
    <!-- 日志按列看才对得齐，所以用等宽字体；高度跟着视口走（下面还有日志级别卡），页面本身不用再滚。 -->
    <!-- 日志里有外部来的数据（域名、错误原文），一律按文本插值渲染，不用 v-html。 -->
    <div
      ref="box"
      class="h-[calc(100dvh-27.5rem)] min-h-60 overflow-auto rounded-lg bg-muted p-2 font-mono text-xs/normal text-foreground"
      role="log"
      aria-live="off"
      @scroll.passive="onScroll"
    >
      <div v-if="!lines.length" class="p-2 text-muted-foreground">{{ t('logs.empty') }}</div>
      <template v-for="line in lines" :key="line.key">
        <div v-if="line.entry" class="break-all whitespace-pre-wrap">
          <span class="text-muted-foreground">{{ formatLogTime(line.entry.time) }}</span>
          <!-- 级别列定宽，正文才对得齐；trace、debug 同为弱化色，info 起各有语义色 -->
          <span class="ml-[1ch] inline-block w-[6ch]" :class="toneTextClass(LEVEL_COLORS[line.entry.level])">{{ LEVEL_LABELS[line.entry.level] }}</span>
          <span :class="line.entry.level === 'error' && toneTextClass('error')">{{ line.entry.text }}</span>
        </div>
        <div v-else class="break-all whitespace-pre-wrap" :class="toneTextClass('warning')">{{ t('logs.missed', { n: line.missed }) }}</div>
      </template>
    </div>
    <Button v-if="!follow && lines.length" type="button" size="sm" class="absolute right-4 bottom-4" @click="follow = true">
      <ArrowDown data-icon="inline-start" />
      {{ t('logs.toBottom') }}
    </Button>
  </div>
</template>
