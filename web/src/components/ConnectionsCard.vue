<script setup lang="ts">
import { computed } from 'vue'
import { Skeleton } from '@/components/ui/skeleton'
import { useConnections } from '../composables/useConnections'
import { t } from '../i18n'
import { countNetworks } from '../utils/connections'
import { chartColor } from '../utils/tone'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'
import Sparkline from './Sparkline.vue'

/** 总览的连接数：此刻有几条、TCP 与 UDP 各几条，以及本页打开以来的曲线。核心没运行或不带接口时给原因，不显示成 0。 */
const { report, series, loadError } = useConnections({ names: false })

const TCP = chartColor('primary')
const UDP = chartColor('warning')

// 核心没运行（或不带接口）时卡片只有一条提示：别被总览网格拉成和旁边的网络速率卡一样高、留下一大块空白。
// 还在载入、或有数据时保持等高，免得数据回来时卡片忽高忽矮。
const idle = computed(() => !!report.value && !report.value.available)
const total = computed(() => report.value?.connections.length ?? 0)
const counts = computed(() => countNetworks(report.value?.connections ?? []))
const lines = computed(() => [
  { values: series.value.tcp, color: TCP },
  { values: series.value.udp, color: UDP },
])
</script>

<template>
  <SectionCard :title="t('connections.title')" :class="idle && 'self-start'">
    <div class="flex flex-col gap-4">
      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
      <template v-if="report">
        <Notice v-if="report.reason === 'unsupported'" tone="warning">
          <i18n-t keypath="connections.unsupported" tag="span" scope="global">
            <template #tag><code>with_clash_api</code></template>
            <template #make><code>make core</code></template>
          </i18n-t>
        </Notice>
        <Notice v-else-if="!report.available" tone="info">{{ t('connections.notRunning') }}</Notice>
        <template v-else>
          <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <strong class="text-3xl font-medium tabular-nums">{{ total }}</strong>
            <span class="text-sm text-muted-foreground">{{ t('overview.connectionUnit', { n: total }, total) }}</span>
            <!-- ml-auto：图例靠右，放不下时换行也留在行尾 -->
            <div class="ml-auto flex items-center gap-x-4">
              <span class="inline-flex items-center gap-1"><span class="size-2 rounded-full" :style="{ background: TCP }" />TCP <strong class="font-medium tabular-nums">{{ counts.tcp }}</strong></span>
              <span class="inline-flex items-center gap-1"><span class="size-2 rounded-full" :style="{ background: UDP }" />UDP <strong class="font-medium tabular-nums">{{ counts.udp }}</strong></span>
            </div>
          </div>
          <div class="h-30"><Sparkline :lines="lines" /></div>
        </template>
      </template>
      <!-- 高度与载入后的内容一致，数据回来时卡片不跳 -->
      <Skeleton v-else-if="!loadError" class="h-43 w-full" />
    </div>
  </SectionCard>
</template>
