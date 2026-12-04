<script setup lang="ts">
// 改动：无障碍与默认文字改走 t()，不用生成物里写死的英文（界面文案一律来自 locales）。
import type { HTMLAttributes } from 'vue'

import { PanelLeftIcon } from '@lucide/vue'
import { cn } from 'cn'
import { Button } from '@/components/ui/button'
import { t } from '@/i18n'
import { useSidebar } from './utils'

const props = defineProps<{
  class?: HTMLAttributes['class']
}>()

const { toggleSidebar } = useSidebar()
</script>

<template>
  <Button
    data-sidebar="trigger"
    data-slot="sidebar-trigger"
    variant="ghost"
    size="icon-sm"
    :class="cn('', props.class)"
    @click="toggleSidebar"
  >
    <PanelLeftIcon class="cn-rtl-flip" />
    <span class="sr-only">{{ t('ui.toggleSidebar') }}</span>
  </Button>
</template>
