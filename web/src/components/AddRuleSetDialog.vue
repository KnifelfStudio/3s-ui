<script setup lang="ts">
import { ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import type { CatalogItem } from '../api/subscriptionRules'
import { t, tOr } from '../i18n'
import FormDialog from './FormDialog.vue'
import Notice from './Notice.vue'

/**
 * 从目录里添加一个规则集到分流表（落在兜底之前，可再拖动）。点一个就加一个，对话框不关：
 * 一次想加 gfw 与 tld-not-cn 两个时不用开两次；加过的从列表里消失，都加完了显示提示。
 */
const props = defineProps<{ modelValue: boolean; available: CatalogItem[]; add: (set: string) => Promise<void> }>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const adding = ref('')
const error = ref('')
watch(
  () => props.modelValue,
  (open) => {
    if (open) error.value = ''
  },
)

async function pick(name: string) {
  adding.value = name
  error.value = ''
  try {
    await props.add(name)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    adding.value = ''
  }
}
const description = (name: string) => tOr(`subscriptionRules.sets.${name}`, '')
</script>

<template>
  <FormDialog :model-value="modelValue" :title="t('subscriptionRules.addTitle')" :description="t('subscriptionRules.addIntro')" :busy="adding !== ''" @update:model-value="emit('update:modelValue', $event)">
    <div class="flex flex-col gap-3">
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <p v-if="!available.length" class="text-sm text-muted-foreground">{{ t('subscriptionRules.addEmpty') }}</p>
      <ul v-else class="divide-y">
        <li v-for="c in available" :key="c.name" class="flex items-center gap-3 py-3 first:pt-0 last:pb-0">
          <div class="flex min-w-0 flex-1 flex-col gap-0.5">
            <div class="font-medium wrap-anywhere">{{ c.name }}</div>
            <div class="text-sm text-muted-foreground wrap-anywhere">{{ description(c.name) }} · {{ t('subscriptionRules.defaultTarget', { target: t(`subscriptionRules.target.${c.target}`) }) }}</div>
          </div>
          <Button type="button" variant="outline" size="sm" :disabled="adding !== ''" :aria-label="t('subscriptionRules.addName', { name: c.name })" @click="pick(c.name)">
            <Spinner v-if="adding === c.name" data-icon="inline-start" />
            {{ t('subscriptionRules.add') }}
          </Button>
        </li>
      </ul>
    </div>
    <template #footer>
      <Button type="button" variant="outline" @click="emit('update:modelValue', false)">{{ t('common.close') }}</Button>
    </template>
  </FormDialog>
</template>
