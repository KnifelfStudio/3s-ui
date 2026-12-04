<script setup lang="ts">
// 改动：无障碍与默认文字改走 t()，不用生成物里写死的英文（界面文案一律来自 locales）；
// reka-ui 自带的英文 aria-label 会盖住槽里的文字，所以按钮本身也要带 aria-label。
import type { PaginationLastProps } from 'reka-ui'

import type { HTMLAttributes } from 'vue'
import type { ButtonVariants } from '@/components/ui/button'
import { ChevronsRightIcon } from '@lucide/vue'
import { reactiveOmit } from '@vueuse/core'
import { cn } from 'cn'
import { PaginationLast, useForwardProps } from 'reka-ui'
import { buttonVariants } from '@/components/ui/button'
import { t } from '@/i18n'

const props = withDefaults(defineProps<PaginationLastProps & {
  size?: ButtonVariants['size']
  class?: HTMLAttributes['class']
}>(), {
  size: 'default',
})

const delegatedProps = reactiveOmit(props, 'class', 'size')
const forwarded = useForwardProps(delegatedProps)
</script>

<template>
  <PaginationLast
    :aria-label="t('ui.last')"
    data-slot="pagination-last"
    :class="cn(buttonVariants({ variant: 'ghost', size }), '', props.class)"
    v-bind="forwarded"
  >
    <slot>
      <span class="hidden sm:block">{{ t('ui.last') }}</span>
      <ChevronsRightIcon data-icon="inline-end" />
    </slot>
  </PaginationLast>
</template>
