<script setup lang="ts">
import { computed, type Component } from 'vue'
import { Card, CardContent } from '@/components/ui/card'
import { t } from '../i18n'
import { toneTextClass } from '../utils/tone'
import { usageLevel, usageTone } from '../utils/vitals'
import Sparkline from './Sparkline.vue'

/** 总览的资源磁贴：图标与标签、占用百分比（接近用满时换成醒目的颜色）、说明，下面是本页打开以来的曲线。 */
const props = defineProps<{
  label: string
  icon: Component
  /** 0–100。 */
  percent: number
  /** 说明，如「已用 / 总量」。 */
  detail?: string
  series: number[]
  /** 后端读不出这项指标：只显示原因，不画曲线（它的 0 不是读数）。 */
  failed?: boolean
}>()

// 图标块与曲线取 currentColor，跟着语义色文字类走，状态色因此只在 utils/tone.ts 里。
// 数字平时是正文色，接近用满（提醒、告警）才跟着变色：满屏蓝数字反而看不出哪项要紧。
const toneClass = computed(() => toneTextClass(usageTone(props.percent)))
const numberClass = computed(() => (usageLevel(props.percent) === 'normal' ? '' : toneClass.value))
</script>

<template>
  <Card>
    <CardContent class="flex flex-col">
      <div class="flex items-center gap-2 text-sm text-muted-foreground">
        <span class="flex size-7 items-center justify-center rounded-lg bg-current/12 ring-1 ring-current/20 ring-inset" :class="toneClass">
          <component :is="icon" class="size-4" aria-hidden="true" />
        </span>
        {{ label }}
      </div>
      <div v-if="failed" class="mt-2 text-sm text-muted-foreground">{{ t('server.readFailed') }}</div>
      <template v-else>
        <div class="mt-3 text-3xl font-semibold tracking-tight tabular-nums" :class="numberClass">{{ percent.toFixed(1) }}<span class="ml-0.5 text-sm font-medium text-muted-foreground">%</span></div>
        <!-- 说明可以为空（CPU 没有「已用 / 总量」），留出一行的高度，三块磁贴才齐。 -->
        <div class="min-h-5 text-sm text-muted-foreground">{{ detail }}</div>
        <div class="mt-3 h-12" :class="toneClass"><Sparkline :lines="[{ values: series, color: 'currentColor' }]" :y-max="100" /></div>
      </template>
    </CardContent>
  </Card>
</template>
