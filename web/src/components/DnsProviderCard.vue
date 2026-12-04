<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import type { DnsProvider } from '../api/certs'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import { clearProviderErrorText, credentialsBody, credentialsReady, providerHint } from '../utils/certs'
import { dangerGhostClass } from '../utils/tone'

/** 一家 DNS 提供商的凭据表单，字段来自后端的注册表，新增提供商不用改这里。 */
const props = defineProps<{
  provider: DnsProvider
  /** 保存凭据；抛出的错误显示在卡片里。 */
  save: (id: string, credentials: Record<string, string>) => Promise<void>
  clear: (id: string) => Promise<void>
}>()

// 凭据只在输入框里短暂存在：后端不回显，保存成功就清空，不放进 composable。
const values = reactive<Record<string, string>>({})
const canSave = computed(() => credentialsReady(props.provider.fields, values))
const hint = computed(() => providerHint(props.provider.id))

const busy = ref(false)
const error = ref('')
const notice = ref('')

function resetValues() {
  for (const k of Object.keys(values)) delete values[k]
}

async function submit() {
  busy.value = true
  error.value = notice.value = ''
  try {
    await props.save(props.provider.id, credentialsBody(values))
    resetValues()
    notice.value = t('dnsProvider.saved')
  } catch (e) {
    error.value = errorText(e) // 输入保留，方便改正（如粘贴时带进来的换行）
  } finally {
    busy.value = false
  }
}

// 清除要先确认；还有 dns-01 证书引用时服务端 409，原因（clearProviderErrorText）留在确认对话框里。
const confirmClear = ref(false)
async function submitClear() {
  error.value = notice.value = ''
  await props.clear(props.provider.id)
  resetValues()
  notice.value = t('dnsProvider.cleared')
}
</script>

<template>
  <SectionCard :title="t('dnsProvider.title', { name: provider.name })">
    <template #extra>
      <StatusTag :tone="provider.configured ? 'success' : 'default'">{{ provider.configured ? t('dnsProvider.configured') : t('dnsProvider.unconfigured') }}</StatusTag>
    </template>

    <form @submit.prevent="submit">
      <FieldGroup>
        <p class="text-sm text-muted-foreground">
          {{ t('dnsProvider.help') }}
          <template v-if="hint"><br />{{ hint }}</template>
        </p>

        <FormField v-for="f in provider.fields" :key="f.id" v-slot="{ id }" :label="f.required ? f.label : t('dnsProvider.optional', { label: f.label })">
          <!-- 只回显用户这一次输入的内容；已保存的凭据后端从不返回，f.set 只决定占位提示 -->
          <PasswordInput v-if="f.secret" :id="id" v-model="values[f.id]" :placeholder="f.set ? t('dnsProvider.keep') : ''" :disabled="busy" autocomplete="new-password" />
          <Input v-else :id="id" v-model="values[f.id]" :placeholder="f.set ? t('dnsProvider.keep') : ''" :disabled="busy" autocomplete="off" />
        </FormField>

        <Notice v-if="error" tone="error">{{ error }}</Notice>
        <Notice v-if="notice" tone="success" closable @close="notice = ''">{{ notice }}</Notice>

        <div class="flex flex-wrap items-center justify-end gap-2">
          <Button v-if="provider.configured" type="button" variant="ghost" :class="dangerGhostClass" :disabled="busy" @click="confirmClear = true">{{ t('dnsProvider.clear') }}</Button>
          <Button type="submit" :disabled="!canSave || busy">
            <Spinner v-if="busy" data-icon="inline-start" />
            {{ t('common.save') }}
          </Button>
        </div>
      </FieldGroup>
    </form>
  </SectionCard>

  <ConfirmDeleteDialog
    :open="confirmClear"
    :title="t('dnsProvider.clearTitle', { name: provider.name })"
    :action="t('dnsProvider.clearSubmit')"
    :confirm="submitClear"
    :describe="clearProviderErrorText"
    @close="confirmClear = false"
  >
    {{ t('dnsProvider.clearText') }}
  </ConfirmDeleteDialog>
</template>
