<script setup lang="ts">
import { NumberField, NumberFieldContent, NumberFieldInput } from '@/components/ui/number-field'

/**
 * 数字输入框（不带步进按钮），表单里的所有数字项都用它。
 * 模型是 number | null："没填"是 null；reka 的 NumberField 清空时给 undefined，在这里转换，调用方不用再写。
 * 缺省按整数：不分千位（端口显示 8080 而不是 8,080）、按步长 1 吸附；要小数（如配额 2.5 GB）就传 stepSnapping=false 与自己的 formatOptions。
 * id、aria-* 等属性落在 input 上（FormField 给的 id 靠它连到标签与说明）。
 * suffix 插槽放单位，只适合一两个字的短单位（秒、s）：input 右侧只留了 2rem。
 */
defineOptions({ inheritAttrs: false })
withDefaults(
  defineProps<{
    min?: number
    max?: number
    placeholder?: string
    disabled?: boolean
    stepSnapping?: boolean
    formatOptions?: Intl.NumberFormatOptions
  }>(),
  { stepSnapping: true, formatOptions: () => ({ useGrouping: false, maximumFractionDigits: 0 }) },
)
defineSlots<{ suffix?(): unknown }>()
const model = defineModel<number | null>({ default: null })

// NaN 来自对空值做步进之类的操作，同样算"没填"。
const onUpdate = (v: number | undefined) => (model.value = v === undefined || Number.isNaN(v) ? null : v)
</script>

<template>
  <NumberField :model-value="model ?? undefined" :min="min" :max="max" :step-snapping="stepSnapping" :format-options="formatOptions" :disabled="disabled" @update:model-value="onUpdate">
    <NumberFieldContent>
      <NumberFieldInput v-bind="$attrs" :placeholder="placeholder" class="text-left" :class="$slots.suffix && 'pr-8'" />
      <span v-if="$slots.suffix" class="pointer-events-none absolute inset-y-0 right-2.5 flex items-center text-sm text-muted-foreground"><slot name="suffix" /></span>
    </NumberFieldContent>
  </NumberField>
</template>
