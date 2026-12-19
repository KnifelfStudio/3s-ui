<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Skeleton } from '@/components/ui/skeleton'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import type { HistoryRange } from '../api/traffic'
import { useTrafficHistory } from '../composables/useTrafficHistory'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { chartColor } from '../utils/tone'
import {
  axisTicks,
  bucketLabel,
  bucketTotals,
  DIMENSIONS,
  labelIndexes,
  niceMax,
  RANGES,
  stackedAreas,
  type Dimension,
} from '../utils/trafficHistory'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'

const { range, dimension, history, segments, loading, loadError } = useTrafficHistory()

// 单选的按钮组再点一次已选中的会得到空值，忽略它（范围与维度总得选一个）。
function pickRange(v: unknown) {
  if (typeof v === 'string' && v) range.value = v as HistoryRange
}
function pickDimension(v: unknown) {
  if (typeof v === 'string' && v) dimension.value = v as Dimension
}

// 只在切换范围、等新数据期间调暗旧图；每分钟一次的轮询刷新是静默的，否则图每分钟闪一下。
const switching = ref(false)
watch(range, () => (switching.value = true))
watch(loading, (l) => !l && (switching.value = false))
const stale = computed(() => switching.value || !!loadError.value)

const buckets = computed(() => history.value?.buckets ?? [])
const totals = computed(() => bucketTotals(segments.value, buckets.value.length))
const max = computed(() => niceMax(Math.max(0, ...totals.value)))
const areas = computed(() => stackedAreas(segments.value, buckets.value.length, max.value))
const ticks = computed(() => axisTicks(max.value))
const labeled = computed(() => labelIndexes(buckets.value.length))

/** 悬停或点按的那一列；没有就显示整个范围的合计。 */
const active = ref<number | null>(null)
watch([range, dimension], () => (active.value = null))

const rangeTotals = computed(() => segments.value.map((s) => s.values.reduce((a, b) => a + b, 0)))
const shown = computed(() =>
  segments.value.map((s, i) => ({
    ...s,
    value: active.value === null ? rangeTotals.value[i] : (s.values[active.value] ?? 0),
  })),
)
const heading = computed(() => (active.value === null ? t('traffic.total') : (buckets.value[active.value] ?? '')))

const summary = computed(
  () => `${heading.value}${t('common.colon')}${shown.value.map((s) => `${s.label} ${formatBytes(s.value)}`).join(t('traffic.summarySep'))}`,
)

// 横轴标签：首尾贴着图的边缘，中间的居中在各自的列下（类名必须是完整字面量，Tailwind 才会生成）。
const labelClass = (i: number) => (i === 0 ? 'left-0' : i === buckets.value.length - 1 ? 'right-0' : 'left-1/2 -translate-x-1/2')
</script>

<template>
  <SectionCard :title="t('traffic.title')">
    <div class="flex flex-col gap-4">
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <ToggleGroup type="single" variant="outline" size="sm" :spacing="1" :model-value="dimension" :aria-label="t('traffic.dimension')" @update:model-value="pickDimension">
          <ToggleGroupItem v-for="d in DIMENSIONS" :key="d" :value="d">{{ t(`traffic.dimensions.${d}`) }}</ToggleGroupItem>
        </ToggleGroup>
        <ToggleGroup type="single" variant="outline" size="sm" :spacing="1" :model-value="range" :aria-label="t('traffic.range')" @update:model-value="pickRange">
          <ToggleGroupItem v-for="r in RANGES" :key="r" :value="r">{{ t(`traffic.ranges.${r}`) }}</ToggleGroupItem>
        </ToggleGroup>
      </div>

      <div v-if="history" :class="stale && 'opacity-50'">
        <p v-if="max === 0" class="py-8 text-center text-sm text-muted-foreground">{{ t('traffic.empty') }}</p>
        <template v-else>
          <!-- 悬停/点按某一列看它的明细；平时显示合计。图本身对读屏软件是一张图，数字在下面的文字里。 -->
          <div class="mb-3 flex flex-wrap items-center gap-x-4 gap-y-1" aria-live="polite">
            <span class="min-w-20 text-muted-foreground tabular-nums">{{ heading }}</span>
            <span v-for="s in shown" :key="s.key" class="inline-flex items-center gap-2">
              <span class="size-3 rounded-sm" :style="{ background: chartColor(s.color) }" />
              {{ s.label }} <strong class="font-medium tabular-nums">{{ formatBytes(s.value) }}</strong>
            </span>
          </div>

          <div class="flex" role="img" :aria-label="summary">
            <div class="flex h-40 min-w-18 shrink-0 flex-col justify-between pr-2 text-right text-xs text-muted-foreground tabular-nums">
              <span v-for="(tick, i) in ticks" :key="i">{{ tick }}</span>
            </div>
            <div class="min-w-0 flex-1">
              <div class="relative h-40" @mouseleave="active = null">
                <!-- 刻度线对应纵轴的最大值、一半与 0；面积在它们上面 -->
                <div class="pointer-events-none absolute inset-0 flex flex-col justify-between" aria-hidden="true">
                  <div class="border-t border-border/50" />
                  <div class="border-t border-border/50" />
                  <div class="border-t border-border" />
                </div>
                <!-- 悬停列在最底下，面积盖在上面（不接收指针）。触摸屏上点一下会先合成 mouseenter 再 click：click 若是切换，
                     刚选上就被取消，明细永远出不来。所以 click 只管选中，取消靠 mouseleave（桌面移开、触屏点图外）或换范围、维度 -->
                <div class="relative flex h-full">
                  <div
                    v-for="(b, i) in buckets"
                    :key="b"
                    class="h-full min-w-0 flex-1 basis-0 cursor-pointer"
                    :class="active === i && 'bg-muted'"
                    @mouseenter="active = i"
                    @click="active = i"
                  />
                </div>
                <!-- 每个桶的点落在它那一列的正中（viewBox 从 -0.5 起）。层之间的缝是每层描一圈卡片色的细线，
                     相邻两层颜色接近也能分开；线宽不随横向拉伸变形 -->
                <svg class="pointer-events-none absolute inset-0 size-full" :viewBox="`-0.5 0 ${buckets.length} 100`" preserveAspectRatio="none" aria-hidden="true">
                  <path
                    v-for="(d, k) in areas"
                    :key="segments[k].key"
                    :d="d"
                    class="stroke-card"
                    stroke-width="1"
                    vector-effect="non-scaling-stroke"
                    :style="{ fill: chartColor(segments[k].color) }"
                  />
                </svg>
              </div>
              <div class="mt-1 flex h-6 gap-px text-xs text-muted-foreground">
                <div v-for="(b, i) in buckets" :key="b" class="relative flex-1 basis-0">
                  <span v-if="labeled.has(i)" class="absolute whitespace-nowrap" :class="labelClass(i)">{{ bucketLabel(b, history.unit) }}</span>
                </div>
              </div>
            </div>
          </div>
        </template>
      </div>
      <!-- 高度与载入后的内容一致，数据回来时卡片不跳 -->
      <Skeleton v-else-if="!loadError" class="h-55 w-full" />

      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    </div>
  </SectionCard>
</template>
