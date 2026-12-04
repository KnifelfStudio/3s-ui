<script setup lang="ts">
import { computed } from 'vue'
import { SERIES_MAX, sparkPaths } from '../utils/series'

/**
 * 迷你曲线：内联 SVG，宽高跟着容器（容器要给高度）。一条或几条线共用同一个纵轴，
 * 最新的点在右边，没攒满时左边留空。纯装饰：数字另有文字，所以对读屏软件隐藏。
 */
const props = withDefaults(
  defineProps<{
    lines: { values: number[]; /** CSS 颜色：图表色用 chartColor() 给的变量，要跟着外层文字色走就传 currentColor。 */ color: string }[]
    /** 纵轴上限；缺省取各线的最大值（百分比之类有固定上限的传它）。 */
    yMax?: number
    /** 横轴有几个点的位置。 */
    slots?: number
  }>(),
  { yMax: undefined, slots: SERIES_MAX },
)

const top = computed(() => props.yMax ?? Math.max(...props.lines.flatMap((l) => l.values), 0))
const drawn = computed(() => props.lines.map((l) => ({ color: l.color, ...sparkPaths(l.values, props.slots, top.value) })))
</script>

<template>
  <svg class="spark" :viewBox="`0 0 ${slots - 1} 100`" preserveAspectRatio="none" aria-hidden="true">
    <template v-for="(l, i) in drawn" :key="i">
      <polygon v-if="l.area" class="spark__area" :points="l.area" :style="{ fill: l.color }" />
      <polyline v-if="l.line" class="spark__line" :points="l.line" :style="{ stroke: l.color }" />
    </template>
  </svg>
</template>

<style scoped>
.spark {
  display: block;
  width: 100%;
  height: 100%;
  overflow: hidden;
}
.spark__line {
  fill: none;
  stroke-width: 1.5;
  stroke-linejoin: round;
  /* 横向被拉伸时线宽不变形 */
  vector-effect: non-scaling-stroke;
}
.spark__area {
  opacity: 0.12;
}
</style>
