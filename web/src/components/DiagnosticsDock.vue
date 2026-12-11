<script setup lang="ts">
import { X } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { useDiagnostics } from '../composables/useDiagnostics'
import { useIsMobile } from '../composables/useMediaQuery'
import { t } from '../i18n'
import DiagnosticsPanel from './DiagnosticsPanel.vue'

// 宽屏停靠在内容区右边（挤窄它、不遮挡，可以照着结果改）；手机上是抽屉。
const { open } = useDiagnostics()
const isMobile = useIsMobile()
</script>

<template>
  <Sheet v-if="isMobile" v-model:open="open">
    <SheetContent class="gap-0 data-[side=right]:w-full">
      <SheetHeader class="border-b">
        <SheetTitle>{{ t('diag.title') }}</SheetTitle>
        <SheetDescription class="sr-only">{{ t('diag.description') }}</SheetDescription>
      </SheetHeader>
      <DiagnosticsPanel @navigate="open = false" />
    </SheetContent>
  </Sheet>
  <aside v-else-if="open" :aria-label="t('diag.title')" class="bg-background sticky top-0 flex h-svh w-96 shrink-0 flex-col border-l">
    <div class="flex h-14 shrink-0 items-center justify-between border-b px-4">
      <h2 class="font-semibold">{{ t('diag.title') }}</h2>
      <Button type="button" variant="ghost" size="icon-sm" :aria-label="t('ui.close')" :title="t('ui.close')" @click="open = false"><X /></Button>
    </div>
    <DiagnosticsPanel />
  </aside>
</template>
