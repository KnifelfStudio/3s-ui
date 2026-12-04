<script setup lang="ts">
import { ArrowDown, ArrowUp } from '@lucide/vue'
import { computed } from 'vue'
import { Skeleton } from '@/components/ui/skeleton'
import type { SystemStatus } from '../api/system'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { chartColor } from '../utils/tone'
import SectionCard from './SectionCard.vue'
import Sparkline from './Sparkline.vue'

/** 网络的实时上下行速率（本页打开以来的曲线）与开机以来的累计。 */
const props = defineProps<{
  /** 还没取到时是 null。 */
  network: SystemStatus['network'] | null
  /** 后端读不出网络指标。 */
  failed: boolean
  /** 字节每秒。 */
  tx: number[]
  rx: number[]
}>()

const UP = chartColor('primary')
const DOWN = chartColor('info')
const lines = computed(() => [
  { values: props.tx, color: UP },
  { values: props.rx, color: DOWN },
])
</script>

<template>
  <SectionCard :title="t('overview.throughput')">
    <p v-if="failed" class="text-sm text-muted-foreground">{{ t('server.readFailed') }}</p>
    <div v-else-if="network" class="flex flex-col gap-4">
      <!-- 上行与下行各占一半、标签在上数值在下：数值位数变化（9.9 → 10.1 MB/s）时不会把另一项推着走，窄屏也不会一项换行一项不换 -->
      <div class="grid grid-cols-2 gap-x-4">
        <div class="flex flex-col">
          <span class="inline-flex items-center gap-1 text-muted-foreground"><ArrowUp :style="{ color: UP }" />{{ t('traffic.up') }}</span>
          <strong class="text-lg font-medium tabular-nums">{{ formatBytes(network.tx_bytes_per_sec) }}/s</strong>
        </div>
        <div class="flex flex-col">
          <span class="inline-flex items-center gap-1 text-muted-foreground"><ArrowDown :style="{ color: DOWN }" />{{ t('traffic.down') }}</span>
          <strong class="text-lg font-medium tabular-nums">{{ formatBytes(network.rx_bytes_per_sec) }}/s</strong>
        </div>
      </div>
      <div class="h-30"><Sparkline :lines="lines" /></div>
      <p class="text-sm text-muted-foreground">
        {{ t('server.sinceBoot', { up: formatBytes(network.tx_total_bytes), down: formatBytes(network.rx_total_bytes) }) }}
        · {{ t('overview.curveNote') }}
      </p>
    </div>
    <!-- 高度与载入后的内容一致，数据回来时卡片不跳 -->
    <Skeleton v-else class="h-61 w-full" />
  </SectionCard>
</template>
