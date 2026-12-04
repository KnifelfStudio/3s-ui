<script setup lang="ts">
import { nextTick, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import type { TwoFactorSetup } from '../api/twofactor'
import { errorText } from '../api/errors'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import CopyButton from './CopyButton.vue'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import QrCode from './QrCode.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import { useTwoFactor } from '../composables/useTwoFactor'
import { codeFieldProps } from '../utils/otp'
import { t } from '../i18n'

const { enabled, loadError, load, setup, enable, disable } = useTwoFactor()
void load()

const loading = ref(false)
const error = ref('')
const enableFormId = useId()

// 开启流程分两步：点「启用」就换来待确认的密钥；再扫码并输入验证码，才真正开启。
const enableOpen = ref(false)
const pending = ref<TwoFactorSetup | null>(null)
const enableCode = ref('')
const codeInput = ref<{ $el: HTMLElement } | null>(null)
// 待确认的密钥不能在对话框关了以后还留在响应式状态里。可也不能在关闭的那一刻就清：对话框还要淡出一会儿，
// 内容先变空，淡出的是个空壳。所以等表单随对话框内容一起卸载（淡出结束）时再清；函数引用在卸载时收到 null。
function dropPendingOnUnmount(form: unknown) {
  if (!form) pending.value = null
}
// 第二步的验证码框是密钥换回来之后才出现的，对话框打开时聚焦不到它：出现后自己聚焦。
const focusCode = () => nextTick(() => codeInput.value?.$el.focus())
watch(pending, (p) => p && void focusCode())

async function openEnable() {
  error.value = ''
  enableCode.value = ''
  pending.value = null
  enableOpen.value = true
  loading.value = true
  try {
    pending.value = await setup()
  } catch (e) {
    error.value = errorText(e)
  } finally {
    loading.value = false
  }
}

async function submitEnable() {
  loading.value = true
  error.value = ''
  try {
    await enable(enableCode.value)
    enableOpen.value = false
  } catch (e) {
    error.value = errorText(e)
    enableCode.value = ''
    void focusCode() // 提交时输入框被禁用而失去了焦点：清空后接着输入
  } finally {
    loading.value = false
  }
}

// 停用：确认一下就行，失败的原因留在确认对话框里。
const disableOpen = ref(false)
</script>

<template>
  <SectionCard :title="t('twoFactor.title')">
    <template #extra>
      <StatusTag v-if="enabled !== null" :tone="enabled ? 'primary' : 'default'">{{ enabled ? t('twoFactor.on') : t('twoFactor.off') }}</StatusTag>
    </template>
    <div class="flex flex-col gap-4">
      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
      <p class="text-sm text-muted-foreground">{{ t('twoFactor.help') }}</p>
      <div class="flex justify-end">
        <Button v-if="enabled === false" type="button" @click="openEnable">{{ t('twoFactor.enable') }}</Button>
        <Button v-else-if="enabled" type="button" variant="destructive" @click="disableOpen = true">{{ t('twoFactor.disable') }}</Button>
      </div>
    </div>
  </SectionCard>

  <FormDialog v-model="enableOpen" :title="t('twoFactor.enableTitle')" :description="t('twoFactor.scan')" :busy="loading">
    <form :id="enableFormId" :ref="dropPendingOnUnmount" @submit.prevent="submitEnable">
      <FieldGroup>
        <Notice v-if="error" tone="error">{{ error }}</Notice>
        <template v-if="pending">
          <div class="flex justify-center"><QrCode :value="pending.uri" :label="t('twoFactor.qrLabel')" /></div>
          <div class="flex flex-col gap-2">
            <p class="text-sm text-muted-foreground">{{ t('twoFactor.manual') }}</p>
            <div class="flex items-center justify-between gap-2">
              <code class="wrap-anywhere">{{ pending.secret }}</code>
              <CopyButton :text="pending.secret" />
            </div>
          </div>
          <FormField v-slot="{ id }" :label="t('common.code')">
            <Input :id="id" ref="codeInput" v-model="enableCode" v-bind="codeFieldProps" :disabled="loading" />
          </FormField>
        </template>
        <div v-else-if="loading" class="flex min-h-20 items-center justify-center"><Spinner class="size-6 text-muted-foreground" /></div>
      </FieldGroup>
    </form>
    <template #footer>
      <Button type="button" variant="outline" :disabled="loading" @click="enableOpen = false">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="enableFormId" :disabled="!pending || !enableCode || loading">
        <Spinner v-if="loading && pending" data-icon="inline-start" />
        {{ t('twoFactor.confirmEnable') }}
      </Button>
    </template>
  </FormDialog>

  <ConfirmDeleteDialog
    :open="disableOpen"
    :title="t('twoFactor.disableTitle')"
    :action="t('twoFactor.disable')"
    :confirm="disable"
    @close="disableOpen = false"
  >
    {{ t('twoFactor.disableHelp') }}
  </ConfirmDeleteDialog>
</template>
