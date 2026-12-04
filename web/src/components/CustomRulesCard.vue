<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import * as api from '../api/routeRules'
import { useSavedText } from '../composables/useSavedText'
import { t } from '../i18n'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'

// 语法只由后端校验（错误里带行号），前端不再实现一遍解析。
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

const example = '# DOMAIN-SUFFIX,openai.com,warp\n# GEOSITE,category-ads-all,REJECT\n# IP-CIDR,10.0.0.0/8,DIRECT,no-resolve'

const notice = ref('')
const confirming = ref(false)

async function confirm() {
  notice.value = ''
  if (await save(draft.value)) notice.value = t('customRules.saved')
  confirming.value = false
}

function onOpenChange(open: boolean) {
  if (!open && !saving.value) confirming.value = false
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
          <Button type="button" :disabled="!dirty" @click="confirming = true">{{ t('common.save') }}</Button>
          <Button type="button" variant="outline" :disabled="!draft || saving" @click="draft = ''">{{ t('coreTemplate.clear') }}</Button>
          <span class="text-sm text-muted-foreground">{{ t('coreTemplate.saveHint') }}</span>
        </div>
      </template>
    </div>
  </SectionCard>

  <AlertDialog :open="confirming" @update:open="onOpenChange">
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{{ t('coreTemplate.restartTitle') }}</AlertDialogTitle>
        <AlertDialogDescription>
          <i18n-t keypath="customRules.restartText" tag="span" scope="global">
            <template #restart><strong>{{ t('coreTemplate.restartCore') }}</strong></template>
          </i18n-t>
        </AlertDialogDescription>
      </AlertDialogHeader>
      <AlertDialogFooter>
        <AlertDialogCancel :disabled="saving">{{ t('common.cancel') }}</AlertDialogCancel>
        <Button type="button" :disabled="saving" @click="confirm">
          <Spinner v-if="saving" data-icon="inline-start" />
          {{ t('coreTemplate.restartSubmit') }}
        </Button>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
