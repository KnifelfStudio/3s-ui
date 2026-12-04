<script setup lang="ts">
// 改动：无障碍与默认文字改走 t()，不用生成物里写死的英文（界面文案一律来自 locales）；
// reka-ui 自带的英文 aria-label 会盖住槽里的文字，所以按钮本身也要带 aria-label。
import type { PaginationPrevProps } from 'reka-ui'

import type { HTMLAttributes } from 'vue'
import type { ButtonVariants } from '@/components/ui/button'
import { ChevronLeftIcon } from '@lucide/vue'
import { reactiveOmit } from '@vueuse/core'
import { cn } from 'cn'
import { PaginationPrev, useForwardProps } from 'reka-ui'
import { buttonVariants } from '@/components/ui/button'
import { t } from '@/i18n'

const props = withDefaults(defineProps<PaginationPrevProps & {
  size?: ButtonVariants['size']
  class?: HTMLAttributes['class']
}>(), {
  size: 'default',
})

const delegatedProps = reactiveOmit(props, 'class', 'size')
const forwarded = useForwardProps(delegatedProps)
</script>

<template>
  <PaginationPrev
    :aria-label="t('ui.previous')"
    data-slot="pagination-previous"
    :class="cn(buttonVariants({ variant: 'ghost', size }), 'pl-1.5!', props.class)"
    v-bind="forwarded"
  >
    <slot>
      <ChevronLeftIcon data-icon="inline-start" class="cn-rtl-flip" />
      <span class="hidden sm:block">{{ t('ui.previous') }}</span>
    </slot>
  </PaginationPrev>
</template>
