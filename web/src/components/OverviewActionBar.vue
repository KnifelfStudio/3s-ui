<script setup lang="ts">
import { CloudDownload, Ellipsis, FileText, Play, RefreshCw, Save, Square, Tags } from '@lucide/vue'
import { computed, type Component } from 'vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Separator } from '@/components/ui/separator'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import type { CoreState, CoreStatus } from '../api/core'
import type { CoreAction } from '../composables/useCore'
import { useIsMobile } from '../composables/useMediaQuery'
import { t, tOr } from '../i18n'
import type { OverviewDialog } from '../utils/overview'
import { toneDotClass } from '../utils/tone'
import StatusTag from './StatusTag.vue'

/**
 * 总览顶部的操作栏：核心状态与版本 ｜ 启动或停止、重启 ｜ 日志、备份与恢复、核心版本、面板更新（有新版本时带红点）。
 * 本身不取数也不执行，只把点击抛给总览（run 是核心启停，open 是打开某个弹窗）；手机宽度除状态外都收进「更多」。
 */
const props = defineProps<{
  /** 还没取到时是 null。 */
  core: CoreStatus | null
  /** 正在执行的核心操作；执行期间所有核心按钮禁用。 */
  busy: CoreAction | null
  updateAvailable: boolean
}>()
const emit = defineEmits<{ run: [action: CoreAction]; open: [dialog: OverviewDialog] }>()

const isMobile = useIsMobile()

const STATE_TONES: Record<CoreState, string> = {
  not_installed: 'secondary',
  stopped: 'secondary',
  starting: 'warning',
  running: 'success',
  failed: 'error',
}

interface Action {
  key: string
  label: string
  icon: Component
  primary?: boolean
  loading?: boolean
  disabled?: boolean
  /** 红点：有新版本。 */
  alert?: boolean
  run: () => void
}

// 按钮的启用规则与原来的核心卡片一致：停止的、启动失败的能启动；运行中与启动中的能停止；装了核心就能重启。
const state = computed(() => props.core?.state)
const canStart = computed(() => state.value === 'stopped' || state.value === 'failed')
const canStop = computed(() => state.value === 'running' || state.value === 'starting')
const canRestart = computed(() => state.value !== undefined && state.value !== 'not_installed')
const idle = computed(() => props.busy === null)

const coreActions = computed<Action[]>(() => {
  // 启动与停止互斥，合成一个按钮：能停就是停止，否则是启动（核心没装时它是灰的）。
  const stop = canStop.value
  const toggle: Action = stop
    ? { key: 'stop', label: t('core.stop'), icon: Square, loading: props.busy === 'stop', disabled: !idle.value, run: () => emit('run', 'stop') }
    : { key: 'start', label: t('core.start'), icon: Play, primary: true, loading: props.busy === 'start', disabled: !canStart.value || !idle.value, run: () => emit('run', 'start') }
  return [
    toggle,
    { key: 'restart', label: t('core.restart'), icon: RefreshCw, loading: props.busy === 'restart', disabled: !canRestart.value || !idle.value, run: () => emit('run', 'restart') },
  ]
})

const dialog = (key: OverviewDialog, icon: Component, alert = false): Action => ({
  key,
  label: t(`overview.dialogs.${key}`),
  icon,
  alert,
  run: () => emit('open', key),
})
const dialogActions = computed<Action[]>(() => [
  dialog('logs', FileText),
  dialog('backup', Save),
  dialog('versions', Tags),
  dialog('update', CloudDownload, props.updateAvailable),
])

const groups = computed(() => [coreActions.value, dialogActions.value])
const all = computed(() => groups.value.flat())
</script>

<template>
  <Card>
    <CardContent class="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
      <div class="flex flex-wrap items-center gap-2">
        <template v-if="core">
          <StatusTag :tone="STATE_TONES[core.state]">{{ tOr(`core.states.${core.state}`, core.state) }}</StatusTag>
          <Badge v-if="core.version" variant="secondary">{{ core.version }}</Badge>
        </template>
        <Skeleton v-else class="h-5 w-36" />
      </div>

      <DropdownMenu v-if="isMobile">
        <DropdownMenuTrigger as-child>
          <Button type="button" variant="outline">
            <Ellipsis />
            {{ t('common.more') }}
            <span v-if="updateAvailable" class="size-2 rounded-full" :class="toneDotClass('error')" role="img" :aria-label="t('nav.updateAvailable')" :title="t('nav.updateAvailable')" />
          </Button>
        </DropdownMenuTrigger>
        <!-- 官方内容宽度与触发钮等宽，六项的文字（英文更长）放不下，让它按内容撑开 -->
        <DropdownMenuContent align="end" class="w-auto min-w-48">
          <DropdownMenuItem v-for="a in all" :key="a.key" :disabled="a.disabled" @select="a.run()">
            <component :is="a.icon" />
            {{ a.label }}
            <span v-if="a.alert" class="size-2 rounded-full" :class="toneDotClass('error')" role="img" :aria-label="t('nav.updateAvailable')" :title="t('nav.updateAvailable')" />
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <div v-else class="flex flex-wrap items-center justify-end gap-2">
        <template v-for="(group, i) in groups" :key="i">
          <Separator v-if="i > 0" orientation="vertical" class="mx-1 h-5 self-center" />
          <Button v-for="a in group" :key="a.key" type="button" :variant="a.primary ? 'default' : 'outline'" :disabled="a.disabled || a.loading" @click="a.run()">
            <Spinner v-if="a.loading" data-icon="inline-start" />
            <component :is="a.icon" v-else />
            {{ a.label }}
            <span v-if="a.alert" class="size-2 rounded-full" :class="toneDotClass('error')" role="img" :aria-label="t('nav.updateAvailable')" :title="t('nav.updateAvailable')" />
          </Button>
        </template>
      </div>
    </CardContent>
  </Card>
</template>
