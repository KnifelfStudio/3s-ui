<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { useSavedText } from '../composables/useSavedText'
import { t } from '../i18n'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'

// 设置里一段整体保存的文本（订阅的自定义规则与各格式的模板）。内容只由后端校验（错误里带原因与行号），前端不再解析一遍；
// 保存只影响之后拉取的订阅、不碰核心，所以不用确认。诊断助手的记忆也用它：top 插槽在文本框之前，actions 在按钮那一行。
const props = defineProps<{
  title: string
  /** 卡片顶部的说明，一项一段。 */
  intro: string[]
  label: string
  placeholder: string
  saved: string
  load: () => Promise<string>
  save: (text: string) => Promise<string>
}>()

const { saved, error, saving, save } = useSavedText(props.load, props.save)

const draft = ref('')
watch(
  saved,
  (s) => {
    if (s !== null) draft.value = s
  },
  { immediate: true },
)
const dirty = computed(() => saved.value !== null && draft.value.trim() !== saved.value)

const notice = ref('')
async function submit() {
  notice.value = ''
  if (await save(draft.value)) notice.value = props.saved
}
</script>

<template>
  <SectionCard :title="title">
    <div class="flex flex-col gap-4">
      <div class="flex flex-col gap-2 text-sm text-muted-foreground">
        <p v-for="(p, i) in intro" :key="i">{{ p }}</p>
      </div>
      <slot name="top" />
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice && !dirty" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
      <div v-if="saved === null && !error" class="flex flex-col gap-3">
        <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
      </div>
      <template v-else-if="saved !== null">
        <!-- 规则与模板要按缩进看才对得齐，所以用等宽字体（与日志页一致）；行数随内容长，到上限后自己滚动 -->
        <Textarea
          v-model="draft"
          class="max-h-150 min-h-48 font-mono"
          :placeholder="placeholder"
          :disabled="saving"
          spellcheck="false"
          :aria-label="label"
        />
        <div class="flex flex-wrap items-center gap-2">
          <Button type="button" :disabled="!dirty || saving" @click="submit">
            <Spinner v-if="saving" data-icon="inline-start" />
            {{ t('common.save') }}
          </Button>
          <Button type="button" variant="outline" :disabled="!draft || saving" @click="draft = ''">{{ t('subscriptionCustom.clear') }}</Button>
          <slot name="actions" />
        </div>
      </template>
    </div>
  </SectionCard>
</template>
