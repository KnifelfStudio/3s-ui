<script setup lang="ts">
import { computed } from 'vue'
import { Card, CardContent } from '@/components/ui/card'
import { t } from '../i18n'
import { toneTextClass } from '../utils/tone'
import { usageTone } from '../utils/vitals'
import Sparkline from './Sparkline.vue'

/** 总览的资源磁贴：标签、占用百分比（接近用满时换成醒目的颜色）、说明，下面是本页打开以来的曲线。 */
const props = defineProps<{
  label: string
  /** 0–100。 */
  percent: number
  /** 说明，如「已用 / 总量」。 */
  detail?: string
  series: number[]
  /** 后端读不出这项指标：只显示原因，不画曲线（它的 0 不是读数）。 */
  failed?: boolean
}>()

// 数字与曲线同一个颜色：曲线取 currentColor，跟着数字的语义色文字类走，状态色因此只在 utils/tone.ts 里。
const toneClass = computed(() => toneTextClass(usageTone(props.percent)))
</script>

<template>
  <Card>
    <CardContent class="flex flex-col">
      <div class="text-sm text-muted-foreground">{{ label }}</div>
      <div v-if="failed" class="mt-2 text-sm text-muted-foreground">{{ t('server.readFailed') }}</div>
      <template v-else>
        <div class="mt-1 text-3xl font-medium tabular-nums" :class="toneClass">{{ percent.toFixed(1) }}<span class="ml-0.5 text-sm">%</span></div>
        <!-- 说明可以为空（CPU 没有「已用 / 总量」），留出一行的高度，三块磁贴才齐。 -->
        <div class="min-h-5 text-sm text-muted-foreground">{{ detail }}</div>
        <div class="mt-3 h-12" :class="toneClass"><Sparkline :lines="[{ values: series, color: 'currentColor' }]" :y-max="100" /></div>
      </template>
    </CardContent>
  </Card>
</template>
