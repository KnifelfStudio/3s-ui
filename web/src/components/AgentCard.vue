<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import { useAgentSettings } from '../composables/useAgentSettings'
import { t } from '../i18n'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'

// 占位文字放脚本里，理由见 GeneralPanel。
const URL_PLACEHOLDER = 'https://api.openai.com/v1'

const { status, error: loadError, load, save, clear } = useAgentSettings()
void load()

const form = reactive({ baseUrl: '', model: '', apiKey: '' })
function reset() {
  const s = status.value
  if (s) Object.assign(form, { baseUrl: s.base_url, model: s.model, apiKey: '' }) // Key 只写不读：不回填
}
// 只在保存的内容真变了时同步表单：打开诊断助手也会重新读一次设置，不能冲掉正在填的。
watch(() => status.value && [status.value.base_url, status.value.model, status.value.key_set].join('\n'), reset, { immediate: true })

// 与后端的整理一致（去掉空白与尾部斜杠），只多打了斜杠不算换了地址。
const addressChanged = computed(() => form.baseUrl.trim().replace(/\/+$/, '') !== status.value?.base_url)
const keyHint = computed(() => {
  if (!status.value?.key_set) return t('agent.apiKeyHint')
  return addressChanged.value ? t('agent.apiKeyNewHost') : t('agent.apiKeyKept')
})

const saving = ref(false)
const error = ref('')
const saved = ref(false)
const clearOpen = ref(false)

async function submit() {
  saving.value = true
  error.value = ''
  saved.value = false
  try {
    await save(form.baseUrl, form.model, form.apiKey)
    reset() // 只换了 Key 时上面的 watch 不会动
    saved.value = true
  } catch (e) {
    error.value = errorText(e)
  } finally {
    saving.value = false
  }
}

async function remove() {
  await clear()
  saved.value = false
}
</script>

<template>
  <SectionCard :title="t('agent.title')">
    <template #extra>
      <StatusTag v-if="status" :tone="status.enabled ? 'primary' : 'default'">{{ status.enabled ? t('agent.on') : t('agent.off') }}</StatusTag>
    </template>
    <form @submit.prevent="submit">
      <FieldGroup>
        <p class="text-sm text-muted-foreground">{{ t('agent.help') }}</p>
        <Notice tone="info">{{ t('agent.privacy') }}</Notice>
        <Notice v-if="saved" tone="success">{{ t('agent.saved') }}</Notice>
        <Notice v-if="error || loadError" tone="error">{{ error || loadError }}</Notice>
        <FormField v-slot="{ id }" :label="t('agent.baseUrl')" :description="t('agent.baseUrlHint')">
          <Input :id="id" v-model="form.baseUrl" :placeholder="URL_PLACEHOLDER" autocomplete="off" spellcheck="false" :disabled="saving || !status" />
        </FormField>
        <FormField v-slot="{ id }" :label="t('agent.model')">
          <Input :id="id" v-model="form.model" autocomplete="off" spellcheck="false" :disabled="saving || !status" />
        </FormField>
        <FormField v-slot="{ id }" :label="t('agent.apiKey')" :description="keyHint">
          <PasswordInput :id="id" v-model="form.apiKey" autocomplete="off" :disabled="saving || !status" />
        </FormField>
        <div class="flex justify-end gap-2">
          <Button v-if="status?.enabled" type="button" variant="outline" :disabled="saving" @click="clearOpen = true">{{ t('agent.clear') }}</Button>
          <Button type="submit" :disabled="saving || !status || !form.baseUrl || !form.model">
            <Spinner v-if="saving" data-icon="inline-start" />
            {{ t('common.save') }}
          </Button>
        </div>
      </FieldGroup>
    </form>
  </SectionCard>

  <ConfirmDeleteDialog :open="clearOpen" :title="t('agent.clearTitle')" :action="t('agent.clear')" :confirm="remove" @close="clearOpen = false">
    {{ t('agent.clearHelp') }}
  </ConfirmDeleteDialog>
</template>
