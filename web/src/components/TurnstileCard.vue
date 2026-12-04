<script setup lang="ts">
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { ApiError } from '../api/client'
import { clearTurnstile, getTurnstile, saveTurnstile, type TurnstileStatus } from '../api/turnstile'
import { errorText } from '../api/errors'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import { t } from '../i18n'

/** null 表示还在加载。 */
const status = ref<TurnstileStatus | null>(null)
const form = ref({ siteKey: '', secret: '' })
const loading = ref(false)
const error = ref('')
const saved = ref(false)
const disableOpen = ref(false)

/** 还没开启、前提又不满足时，整张表单不可用，只显示要先做什么。 */
const blocked = computed(() => !!status.value && !status.value.enabled && status.value.missing.length > 0)

function apply(s: TurnstileStatus) {
  status.value = s
  form.value = { siteKey: s.site_key, secret: '' } // 秘密密钥只写不读：保存后清空，不回填
}

async function load() {
  try {
    apply(await getTurnstile())
  } catch (e) {
    error.value = errorText(e)
  }
}
void load()

async function submit() {
  loading.value = true
  error.value = ''
  saved.value = false
  try {
    apply(await saveTurnstile(form.value.siteKey, form.value.secret))
    saved.value = true
  } catch (e) {
    error.value = errorText(e)
    // 前提是在别处改的（面板 HTTPS、面板对外地址）：页面上的"还缺什么"可能已经过时，重新取一次。
    if (e instanceof ApiError && e.code === 'turnstile_prerequisites') void load()
  } finally {
    loading.value = false
  }
}

async function disable() {
  await clearTurnstile()
  saved.value = false
  await load() // 关掉之后，还缺什么照旧要显示
}
</script>

<template>
  <SectionCard :title="t('turnstile.title')">
    <template #extra>
      <StatusTag v-if="status" :tone="status.enabled ? 'primary' : 'default'">{{ status.enabled ? t('turnstile.on') : t('turnstile.off') }}</StatusTag>
    </template>
    <form @submit.prevent="submit">
      <FieldGroup>
        <p class="text-sm text-muted-foreground">{{ t('turnstile.help') }}</p>
        <Notice v-if="blocked" tone="info">
          {{ t('turnstile.needFirst') }}
          <ul class="mt-1 list-disc pl-5">
            <li v-for="m in status?.missing" :key="m">{{ t(`turnstile.missing.${m}`) }}</li>
          </ul>
        </Notice>
        <Notice v-if="saved" tone="success">{{ t('turnstile.saved') }}</Notice>
        <Notice v-if="error" tone="error">{{ error }}</Notice>
        <FormField v-slot="{ id }" :label="t('turnstile.siteKey')">
          <Input :id="id" v-model="form.siteKey" autocomplete="off" spellcheck="false" :disabled="loading || !status || blocked" />
        </FormField>
        <FormField v-slot="{ id }" :label="t('turnstile.secret')" :description="status?.enabled ? t('turnstile.secretKept') : t('turnstile.secretHint')">
          <PasswordInput :id="id" v-model="form.secret" autocomplete="off" :disabled="loading || !status || blocked" />
        </FormField>
        <div class="flex justify-end gap-2">
          <Button v-if="status?.enabled" type="button" variant="outline" :disabled="loading" @click="disableOpen = true">{{ t('turnstile.disable') }}</Button>
          <Button type="submit" :disabled="loading || !status || blocked || !form.siteKey || (!status.enabled && !form.secret)">
            <Spinner v-if="loading" data-icon="inline-start" />
            {{ t('common.save') }}
          </Button>
        </div>
      </FieldGroup>
    </form>
  </SectionCard>

  <ConfirmDeleteDialog :open="disableOpen" :title="t('turnstile.disableTitle')" :action="t('turnstile.disable')" :confirm="disable" @close="disableOpen = false">
    {{ t('turnstile.disableHelp') }}
  </ConfirmDeleteDialog>
</template>
