<script setup lang="ts">
import { computed, useId } from 'vue'
import { Field, FieldDescription, FieldError, FieldLabel } from '@/components/ui/field'

/**
 * 表单项的统一版式：标签、控件、说明、错误。控件放默认插槽，必须带上插槽给的 id（`<Input :id="id" />`），
 * 标签才能点到它、读屏器才能把两者连起来。
 * 插槽还给 invalid（有错误）与 describedby（说明与错误两个元素 id 的空格连接，两者都没有时是 undefined）：
 * 带 error 的调用处要在控件上绑 `:aria-invalid="invalid"` 与 `:aria-describedby="describedby"`，读屏器才会把错误读给聚焦到控件的人；
 * 只用 id 的调用处不受影响。aria-required 仍由调用方按需加。
 */
const props = defineProps<{ label: string; description?: string; error?: string; required?: boolean }>()
defineSlots<{ default(props: { id: string; invalid: boolean; describedby: string | undefined }): unknown }>()

const id = useId()
const descriptionId = `${id}-description`
const errorId = `${id}-error`
const invalid = computed(() => Boolean(props.error))
// 只列出真正渲染出来的元素：指向不存在的 id 对读屏器没有意义。
const describedby = computed(() => [props.description && descriptionId, props.error && errorId].filter(Boolean).join(' ') || undefined)
</script>

<template>
  <Field :data-invalid="invalid ? 'true' : undefined">
    <!-- gap-0.5：标签是 flex，缺省的 gap-2 会把必填星号推得离文字太远 -->
    <FieldLabel :for="id" class="gap-0.5">
      {{ label }}
      <span v-if="required" aria-hidden="true" class="text-destructive">*</span>
    </FieldLabel>
    <slot :id="id" :invalid="invalid" :describedby="describedby" />
    <FieldDescription v-if="description" :id="descriptionId">{{ description }}</FieldDescription>
    <FieldError v-if="error" :id="errorId">{{ error }}</FieldError>
  </Field>
</template>
