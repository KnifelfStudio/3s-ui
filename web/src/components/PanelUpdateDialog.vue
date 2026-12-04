<script setup lang="ts">
import { ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import FormDialog from './FormDialog.vue'
import Notice from './Notice.vue'

/** 面板自更新的确认：说明会发生什么（它让面板下载并运行一个新的二进制）。 */
const props = defineProps<{
  modelValue: boolean
  from: string
  to: string
  /** 抛出的错误显示在对话框里，成功则关闭。 */
  submit: () => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const formId = useId()
const busy = ref(false)
const error = ref('')
watch(
  () => props.modelValue,
  () => (error.value = ''),
)

async function confirm() {
  busy.value = true
  error.value = ''
  try {
    await props.submit()
    emit('update:modelValue', false)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog
    :model-value="modelValue"
    :title="t('panelVersion.dialogTitle')"
    :description="t('panelVersion.dialogFromTo', { from, to })"
    :busy="busy"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <form :id="formId" class="flex flex-col gap-4" @submit.prevent="confirm">
      <ul class="flex list-disc flex-col gap-2 pl-5 text-sm text-muted-foreground">
        <li>{{ t('panelVersion.dialogStep1') }}</li>
        <li>{{ t('panelVersion.dialogStep2') }}</li>
        <li>{{ t('panelVersion.dialogStep3', { from }) }}</li>
      </ul>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ t('panelVersion.dialogSubmit') }}
      </Button>
    </template>
  </FormDialog>
</template>
