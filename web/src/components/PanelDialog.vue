<script setup lang="ts">
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { useIsMobile } from '../composables/useMediaQuery'
import { t } from '../i18n'

/**
 * 总览上放整块内容（日志、备份、核心版本、面板更新）的弹窗：宽屏 900px，手机铺满；
 * 关闭时卸载内容，所以里面的日志流与轮询随弹窗关闭而停止。内容里自己的确认对话框是它之上的二级弹窗。
 * 里面可能有填了一半的表单，所以点遮罩不关（Esc 与右上角的关闭钮照常）。
 */
defineProps<{ modelValue: boolean; title: string }>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const isMobile = useIsMobile()
</script>

<template>
  <Dialog :open="modelValue" @update:open="emit('update:modelValue', $event)">
    <DialogContent
      class="flex flex-col"
      :class="isMobile ? 'inset-0 h-dvh max-w-none translate-x-0 translate-y-0 rounded-none' : 'max-h-[calc(100dvh-2rem)] sm:max-w-[min(900px,calc(100vw-2rem))]'"
      @interact-outside.prevent
    >
      <!-- pr-8：给右上角的关闭按钮留位置，长标题不会压在它下面 -->
      <DialogHeader class="pr-8">
        <DialogTitle>{{ title }}</DialogTitle>
        <DialogDescription class="sr-only">{{ t('ui.panelDialogDescription') }}</DialogDescription>
      </DialogHeader>
      <!-- 滚动区向两侧、上下各外扩一圈再用内边距补回（同 FormDialog）：里面卡片的 1px 描边在容器外沿，不外扩会被滚动区裁掉，版面不变 -->
      <div class="-mx-4 -my-1 min-h-0 flex-1 overflow-y-auto px-4 py-1"><slot /></div>
    </DialogContent>
  </Dialog>
</template>
