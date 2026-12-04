<script setup lang="ts">
import { Card, CardContent } from '@/components/ui/card'
import { toneDotClass } from '../utils/tone'

/**
 * 列表页顶部的统计带：一排数字，可兼作单选筛选（点一格只看这一类，再点一次取消）。
 * value 是数字才可点；字符串（如「—」）表示取不到，选它没有意义，也不会被选中；note 是值下面的一行小字，用来说明取不到的原因。
 */
const props = defineProps<{
  items: { key: string; label: string; value: string | number; tone?: string; note?: string }[]
  /** 选中的 key；没有选中是 null。 */
  modelValue?: string | null
  selectable?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [key: string | null] }>()

const clickable = (item: { value: string | number }) => !!props.selectable && typeof item.value === 'number'
const selected = (item: { key: string; value: string | number }) => clickable(item) && props.modelValue === item.key
const toggle = (key: string) => emit('update:modelValue', props.modelValue === key ? null : key)
</script>

<template>
  <Card>
    <CardContent class="grid grid-cols-[repeat(auto-fit,minmax(7.5rem,1fr))] gap-2">
      <component
        :is="clickable(item) ? 'button' : 'div'"
        v-for="item in items"
        :key="item.key"
        class="flex min-w-0 flex-col items-start gap-1 rounded-lg border px-3 py-2 text-left outline-none"
        :class="[
          clickable(item) && 'cursor-pointer hover:bg-muted focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50',
          selected(item) ? 'border-primary bg-muted' : 'border-transparent',
        ]"
        :type="clickable(item) ? 'button' : undefined"
        :aria-pressed="clickable(item) ? selected(item) : undefined"
        @click="clickable(item) && toggle(item.key)"
      >
        <span class="inline-flex items-center gap-1.5 text-sm text-muted-foreground">
          <span v-if="item.tone" class="size-2 shrink-0 rounded-full" :class="toneDotClass(item.tone)" />
          {{ item.label }}
        </span>
        <span class="text-2xl leading-8 font-medium tabular-nums">{{ item.value }}</span>
        <span v-if="item.note" class="text-xs text-muted-foreground">{{ item.note }}</span>
      </component>
    </CardContent>
  </Card>
</template>
