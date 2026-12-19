<script setup lang="ts">
import { Cpu, HardDrive, MemoryStick } from '@lucide/vue'
import { computed, ref, watch, type Component } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Skeleton } from '@/components/ui/skeleton'
import BackupPanel from '../components/BackupPanel.vue'
import ConnectionsCard from '../components/ConnectionsCard.vue'
import CoreVersionsCard from '../components/CoreVersionsCard.vue'
import InboundHealthAlert from '../components/InboundHealthAlert.vue'
import LogsPanel from '../components/LogsPanel.vue'
import Notice from '../components/Notice.vue'
import OverviewActionBar from '../components/OverviewActionBar.vue'
import PanelDialog from '../components/PanelDialog.vue'
import PanelVersionCard from '../components/PanelVersionCard.vue'
import SystemStrip from '../components/SystemStrip.vue'
import ThroughputCard from '../components/ThroughputCard.vue'
import TrafficHistoryCard from '../components/TrafficHistoryCard.vue'
import VitalTile from '../components/VitalTile.vue'
import { useCore } from '../composables/useCore'
import { usePanelVersion } from '../composables/usePanelVersion'
import { useServerStatus } from '../composables/useServerStatus'
import type { Metric } from '../api/system'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { OVERVIEW_DIALOGS, parseOpen, type OverviewDialog } from '../utils/overview'
import { percentOf } from '../utils/vitals'

const route = useRoute()
const router = useRouter()

// 核心与服务器状态在这里取一次，操作栏、磁贴、系统信息带共用。
const { status: core, loadError: coreError, busy, actionError, run } = useCore()
const { status: server, series, loadError: serverError } = useServerStatus()
// 面板版本由外壳（AppLayout）取一次，这里只读，给操作栏的红点用。
const { view: panel } = usePanelVersion()

// 弹窗：同时只开一个。命令面板、旧路径（/logs、/backup）与「去更新」都只是带 `?open=` 的路由，这里处理后把参数去掉，刷新不会再弹出来。
const DIALOGS: Record<OverviewDialog, Component> = { logs: LogsPanel, backup: BackupPanel, versions: CoreVersionsCard, update: PanelVersionCard }
const open = ref<OverviewDialog | null>(null)
watch(
  () => route.query.open,
  (q) => {
    if (q === undefined) return
    open.value = parseOpen(q) ?? open.value
    void router.replace({ query: { ...route.query, open: undefined } })
  },
  { immediate: true },
)
const close = (visible: boolean) => !visible && (open.value = null)

/** 后端读不出来的指标：磁贴显示"读取失败"，它的 0 不是读数。 */
const unavailable = computed(() => new Set(server.value?.unavailable ?? []))

const tiles = computed<{ key: Metric; label: string; icon: Component; percent: number; detail: string; series: number[] }[]>(() => {
  const s = server.value
  if (!s) return []
  const usage = (u: { used_bytes: number; total_bytes: number }) => `${formatBytes(u.used_bytes)} / ${formatBytes(u.total_bytes)}`
  return [
    { key: 'cpu', label: 'CPU', icon: Cpu, percent: s.cpu_percent, detail: '', series: series.value.cpu },
    { key: 'memory', label: t('server.memory'), icon: MemoryStick, percent: percentOf(s.memory.used_bytes, s.memory.total_bytes), detail: usage(s.memory), series: series.value.memory },
    { key: 'disk', label: t('server.disk'), icon: HardDrive, percent: percentOf(s.disk.used_bytes, s.disk.total_bytes), detail: usage(s.disk), series: series.value.disk },
  ]
})
</script>

<template>
  <div class="flex flex-col gap-4 p-4 md:p-6">
    <InboundHealthAlert />

    <OverviewActionBar :core="core" :busy="busy" :update-available="!!panel?.newer" @run="run" @open="open = $event" />
    <Notice v-if="core?.state === 'not_installed'" tone="info">{{ t('core.notInstalled') }}</Notice>
    <Notice v-if="core?.last_error" tone="warning">
      <div class="text-sm opacity-80">{{ t('core.lastError') }}</div>
      <code class="break-all">{{ core.last_error }}</code>
    </Notice>
    <Notice v-if="actionError" tone="error">{{ actionError }}</Notice>
    <Notice v-if="coreError" tone="error">{{ coreError }}</Notice>
    <Notice v-if="serverError" tone="error">{{ serverError }}</Notice>

    <!-- 最近一次刷新失败时，服务器的数字是上一次的：调暗，别让人当成当前值。 -->
    <div v-if="server" class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3" :class="serverError && 'opacity-50'">
      <VitalTile v-for="tile in tiles" :key="tile.key" :label="tile.label" :icon="tile.icon" :percent="tile.percent" :detail="tile.detail" :series="tile.series" :failed="unavailable.has(tile.key)" />
    </div>
    <!-- 骨架的格子数与高度跟磁贴一致，数据回来时页面不跳 -->
    <div v-else-if="!serverError" class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
      <Skeleton v-for="i in 3" :key="i" class="h-51 rounded-4xl" />
    </div>
    <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <ThroughputCard :class="serverError && 'opacity-50'" :network="server?.network ?? null" :failed="unavailable.has('network')" :tx="series.tx" :rx="series.rx" />
      <ConnectionsCard />
    </div>

    <SystemStrip :server="server" :core="core" />
    <TrafficHistoryCard />

    <PanelDialog v-for="d in OVERVIEW_DIALOGS" :key="d" :model-value="open === d" :title="t(`overview.dialogs.${d}`)" @update:model-value="close">
      <component :is="DIALOGS[d]" />
    </PanelDialog>
  </div>
</template>
