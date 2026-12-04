<script setup lang="ts">
// 改动：加 indicatorClass，让指示条的颜色能按语义色（utils/tone.ts 的 toneDotClass）变；生成物的指示条写死了 bg-primary，
// 外面又没有插槽可以改它。重新生成本组件时要把它带回来（Progress.test.ts 守着）。
import type { ProgressRootProps } from 'reka-ui'
import type { HTMLAttributes } from 'vue'
import { reactiveOmit } from '@vueuse/core'
import { cn } from 'cn'
import {
  ProgressIndicator,
  ProgressRoot,
} from 'reka-ui'

const props = withDefaults(
  defineProps<ProgressRootProps & { class?: HTMLAttributes['class'], indicatorClass?: HTMLAttributes['class'] }>(),
  {
    modelValue: 0,
  },
)

const delegatedProps = reactiveOmit(props, 'class', 'indicatorClass')
</script>

<template>
  <ProgressRoot
    data-slot="progress"
    v-bind="delegatedProps"
    :class="
      cn(
        'bg-muted h-1 rounded-full relative flex w-full items-center overflow-x-hidden',
        props.class,
      )
    "
  >
    <ProgressIndicator
      data-slot="progress-indicator"
      :class="cn('bg-primary size-full flex-1 transition-all', props.indicatorClass)"
      :style="`transform: translateX(-${100 - (props.modelValue ?? 0)}%);`"
    />
  </ProgressRoot>
</template>
