<script setup lang="ts">
import { CircleCheck, CircleX, Info, TriangleAlert, X } from '@lucide/vue'
import { Alert, AlertAction, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { t } from '../i18n'
import { toneSurfaceClass } from '../utils/tone'

/**
 * 提示条：颜色由语义色名决定（见 utils/tone.ts），正文是默认插槽，`action` 插槽放右侧的操作按钮。
 * closable 只负责显示关闭按钮并发出 close：是否消失由父组件决定（它们都靠 v-if 清掉自己的状态）。
 * 要做成通栏的横幅，调用方自己传 class（如 rounded-none border-x-0）。
 */
withDefaults(defineProps<{ tone?: 'error' | 'warning' | 'info' | 'success'; title?: string; closable?: boolean }>(), { tone: 'info' })
defineEmits<{ close: [] }>()

const ICONS = { error: CircleX, warning: TriangleAlert, info: Info, success: CircleCheck }
</script>

<template>
  <!-- 右侧只有一个关闭小按钮时，不必留出 Alert 为文字按钮预留的宽度。 -->
  <!-- data-tone：给 FormDialog 认「错误」用——只有错误色的提示条才会被它滚进可视范围，信息、警告不会。 -->
  <!-- 实底：语义色的浅底（10%）原本是半透明的，后台内容区顶部铺着节点网络，透过去字就压在线上了。
       改成卡片色打底、同样 10% 的语义色（取文字色 currentColor）作为图层叠在上面：卡片与弹窗里看起来和原来一样。 -->
  <Alert
    :data-tone="tone"
    :class="[toneSurfaceClass(tone), 'bg-card bg-linear-to-r from-current/10 to-current/10', !$slots.action && 'has-data-[slot=alert-action]:pr-10']"
  >
    <component :is="ICONS[tone]" />
    <AlertTitle v-if="title">{{ title }}</AlertTitle>
    <!-- AlertDescription 默认是弱化的灰字；提示条的正文要跟着语义色走。 -->
    <AlertDescription class="text-current"><slot /></AlertDescription>
    <AlertAction v-if="closable || $slots.action">
      <slot name="action" />
      <Button v-if="closable" type="button" variant="ghost" size="icon-xs" :aria-label="t('common.close')" @click="$emit('close')">
        <X />
      </Button>
    </AlertAction>
  </Alert>
</template>
