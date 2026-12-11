<script setup lang="ts">
import { X } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { useDiagnostics } from '../composables/useDiagnostics'
import { useMediaQuery } from '../composables/useMediaQuery'
import { t } from '../i18n'
import DiagnosticsPanel from './DiagnosticsPanel.vue'

// 宽屏停靠在内容区右边（挤窄它、不遮挡，可以照着结果改）；更窄时是抽屉。
// 界限比手机宽度（768px）高得多：侧栏 16rem 加面板 24rem，1280px 以下留给内容区的不到 640px。
const { open } = useDiagnostics()
const docked = useMediaQuery('(min-width: 1280px)')
</script>

<template>
  <Sheet v-if="!docked" v-model:open="open">
    <SheetContent class="gap-0 data-[side=right]:w-full">
      <SheetHeader class="border-b">
        <SheetTitle>{{ t('diag.title') }}</SheetTitle>
        <SheetDescription class="sr-only">{{ t('diag.description') }}</SheetDescription>
      </SheetHeader>
      <DiagnosticsPanel @navigate="open = false" />
    </SheetContent>
  </Sheet>
  <!-- data-diag-dock：停靠时弹窗让出这一栏（见 styles/globals.css） -->
  <aside v-else-if="open" data-diag-dock :aria-label="t('diag.title')" class="bg-background sticky top-0 flex h-svh w-96 shrink-0 flex-col border-l">
    <div class="flex h-14 shrink-0 items-center justify-between border-b px-4">
      <h2 class="font-semibold">{{ t('diag.title') }}</h2>
      <Button type="button" variant="ghost" size="icon-sm" :aria-label="t('ui.close')" :title="t('ui.close')" @click="open = false"><X /></Button>
    </div>
    <DiagnosticsPanel />
  </aside>
</template>
