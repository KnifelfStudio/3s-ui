<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import * as api from '../api/customRules'
import { useSavedText } from '../composables/useSavedText'
import { t } from '../i18n'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'

// 语法只由后端校验（错误里带行号），前端不再实现一遍解析。保存只影响之后拉取的订阅，不碰核心，所以不用确认。
const { saved, error, saving, save } = useSavedText(
  async () => (await api.getCustomRules()).rules,
  async (text) => (await api.setCustomRules(text)).rules,
)

const draft = ref('')
watch(
  saved,
  (s) => {
    if (s !== null) draft.value = s
  },
  { immediate: true },
)
const dirty = computed(() => saved.value !== null && draft.value.trim() !== saved.value)

const example = '# DOMAIN-SUFFIX,example.com,DIRECT\n# DOMAIN-KEYWORD,ads,REJECT\n# IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n# PROCESS-NAME,Telegram Desktop,PROXY'

const notice = ref('')
async function submit() {
  notice.value = ''
  if (await save(draft.value)) notice.value = t('customRules.saved')
}
</script>

<template>
  <SectionCard :title="t('customRules.title')">
    <div class="flex flex-col gap-4">
      <div class="flex flex-col gap-2 text-sm text-muted-foreground">
        <p>{{ t('customRules.intro') }}</p>
        <p>{{ t('customRules.syntax') }}</p>
      </div>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice && !dirty" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
      <div v-if="saved === null && !error" class="flex flex-col gap-3">
        <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
      </div>
      <template v-else-if="saved !== null">
        <Textarea
          v-model="draft"
          class="max-h-150 min-h-48 font-mono"
          :placeholder="example"
          :disabled="saving"
          spellcheck="false"
          :aria-label="t('customRules.label')"
        />
        <div class="flex flex-wrap items-center gap-2">
          <Button type="button" :disabled="!dirty || saving" @click="submit">
            <Spinner v-if="saving" data-icon="inline-start" />
            {{ t('common.save') }}
          </Button>
          <Button type="button" variant="outline" :disabled="!draft || saving" @click="draft = ''">{{ t('coreTemplate.clear') }}</Button>
        </div>
      </template>
    </div>
  </SectionCard>
</template>
