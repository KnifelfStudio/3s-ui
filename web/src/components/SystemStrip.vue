<script setup lang="ts">
import { computed } from 'vue'
import type { CoreStatus } from '../api/core'
import type { SystemStatus } from '../api/system'
import { usePanelVersion } from '../composables/usePanelVersion'
import { t } from '../i18n'
import { formatDuration } from '../utils/time'
import StatStrip from './StatStrip.vue'

/** 总览底部的系统信息带：服务器运行多久，核心的运行时间、进程与重启次数，面板版本。取不到的显示「—」，读不出的显示读取失败。 */
const props = defineProps<{
  /** 还没取到时是 null。 */
  server: SystemStatus | null
  core: CoreStatus | null
}>()

// 面板版本由外壳（AppLayout）取一次，这里只读。
const { view } = usePanelVersion()

const DASH = '—'

const items = computed(() => {
  const s = props.server
  const c = props.core
  return [
    {
      key: 'system',
      label: t('overview.systemUptime'),
      value: !s ? DASH : s.unavailable?.includes('uptime') ? t('common.loadFailed') : formatDuration(s.uptime_seconds),
    },
    { key: 'core', label: t('overview.coreUptime'), value: c?.state === 'running' ? formatDuration(c.uptime_seconds) : DASH },
    { key: 'pid', label: t('core.pid'), value: c && c.pid > 0 ? String(c.pid) : DASH },
    { key: 'restarts', label: t('core.restarts'), value: c ? t('core.restartCount', { n: c.restarts }, c.restarts) : DASH },
    { key: 'panel', label: t('panelVersion.title'), value: view.value?.version || DASH },
  ]
})
</script>

<template>
  <StatStrip :items="items" />
</template>
