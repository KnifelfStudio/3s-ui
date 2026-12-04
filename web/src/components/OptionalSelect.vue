<script setup lang="ts" generic="T extends string">
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'

/**
 * 可以"不选"的下拉：reka 的 Select 不收空字符串值，所以空用一个哨兵值表示，对外的 v-model 仍是 ''。
 * emptyLabel 是"不选"那一项的文字（如"缺省（1.2）"），选中它时触发器上显示的也是它；
 * id、aria-* 等属性落在触发器上（FormField 给的 id 靠它连到标签）。
 */
defineOptions({ inheritAttrs: false })
defineProps<{ items: { label: string; value: T }[]; emptyLabel: string; disabled?: boolean }>()
const model = defineModel<T | ''>({ required: true })

// 不会与任何真实选项撞车：选项值都是协议、版本这类字面量。
const EMPTY = '__empty__'
</script>

<template>
  <Select :model-value="model || EMPTY" :disabled="disabled" @update:model-value="model = $event === EMPTY ? '' : ($event as T)">
    <SelectTrigger v-bind="$attrs" class="w-full"><SelectValue /></SelectTrigger>
    <SelectContent>
      <SelectItem :value="EMPTY">{{ emptyLabel }}</SelectItem>
      <SelectItem v-for="i in items" :key="i.value" :value="i.value">{{ i.label }}</SelectItem>
    </SelectContent>
  </Select>
</template>
