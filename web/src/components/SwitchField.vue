<script setup lang="ts">
import { useId } from 'vue'
import { Field, FieldContent, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Switch } from '@/components/ui/switch'

/**
 * 开关项的统一版式：左边是标签与说明，右边是开关（官方 shadcn 的开关表单写法）。
 * 标签点得到开关，说明用 aria-describedby 连到开关；disabled 时整项（含标签）淡出。
 */
defineProps<{ label: string; description?: string; disabled?: boolean }>()
const model = defineModel<boolean>({ required: true })

const id = useId()
const descriptionId = `${id}-description`
</script>

<template>
  <Field orientation="horizontal" :data-disabled="disabled ? 'true' : undefined">
    <FieldContent>
      <FieldLabel :for="id">{{ label }}</FieldLabel>
      <FieldDescription v-if="description" :id="descriptionId">{{ description }}</FieldDescription>
    </FieldContent>
    <Switch :id="id" v-model="model" :disabled="disabled" :aria-describedby="description ? descriptionId : undefined" />
  </Field>
</template>
