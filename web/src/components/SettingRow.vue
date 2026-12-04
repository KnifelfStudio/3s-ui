<script setup lang="ts">
import { useId } from 'vue'
import { Field, FieldContent, FieldDescription, FieldLabel } from '@/components/ui/field'

/**
 * 设置表单的一行：左边名称与说明，右边控件（默认插槽）。版式照官方 Field 的 responsive：
 * 所在容器放得下两栏时并排，放不下时上下排；断点看的是外层 FieldGroup 的宽度，不是视口，侧栏展开收起时也对，
 * 所以必须放在 FieldGroup 里。控件靠插槽给的 id 连到标签，describedby 连到说明（与 FormField 同一约定）。
 * 没有错误文字的位置：这里的设置项没有逐项校验；要校验的表单用 FormField。
 * 不直接用 orientation="responsive"：它在容器 ≥28rem 就并排，而控件列定宽 20rem，文字列只剩 8rem 上下，窄到读不下去；
 * 所以用默认的竖排，自己在 @xl（36rem）才改成并排：文字列不小于 15rem，与旧版 584px 的断点相当。
 */
defineProps<{ label: string; description?: string }>()
defineSlots<{ default(props: { id: string; describedby: string | undefined }): unknown }>()

const id = useId()
const descriptionId = `${id}-description`
</script>

<template>
  <Field class="@xl/field-group:flex-row @xl/field-group:items-start @xl/field-group:*:w-auto">
    <FieldContent>
      <FieldLabel :for="id">{{ label }}</FieldLabel>
      <FieldDescription v-if="description" :id="descriptionId">{{ description }}</FieldDescription>
    </FieldContent>
    <!-- 并排时控件列定宽，开关靠右与上下的输入框右缘对齐；上下排时开关靠左。
         用 basis 不用 w-*：Field 的竖排给每个直接子项设了 w-full，并排时上面的 *:w-auto 把它改回去，w-80 压不过它，flex-basis 不受影响。 -->
    <div class="flex justify-start @xl/field-group:basis-80 @xl/field-group:shrink-0 @xl/field-group:justify-end">
      <slot :id="id" :describedby="description ? descriptionId : undefined" />
    </div>
  </Field>
</template>
