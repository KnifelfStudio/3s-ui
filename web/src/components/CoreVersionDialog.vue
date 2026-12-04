<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import FormDialog from './FormDialog.vue'
import Notice from './Notice.vue'

/** 会运行新核心的操作（安装、上传、切换、回滚）的确认：说明、缺统计时的接受勾选。 */
const props = defineProps<{
  modelValue: boolean
  title: string
  /** 一句话说明要做什么。 */
  summary: string
  /**
   * 新核心带不带 with_v2ray_api：true 带；false 不带（必须勾选接受才能确认）；
   * null 下载或上传之后才知道（勾选可选，不勾时不带统计的核心只安装、不切换）。
   */
  stats: boolean | null
  /** 来源是官方仓库：它的发行版不带统计，要说得更显眼。 */
  official?: boolean
  /** 提交。抛出的错误显示在对话框里，成功则关闭。 */
  submit: (acceptNoStats: boolean) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const formId = useId()
const acceptId = useId()
const accept = ref(false)
const busy = ref(false)
const error = ref('')
watch(
  () => props.modelValue,
  () => {
    error.value = ''
    accept.value = false
  },
)

const canSubmit = computed(() => props.stats !== false || accept.value)

async function confirm() {
  busy.value = true
  error.value = ''
  try {
    await props.submit(accept.value)
    emit('update:modelValue', false)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog :model-value="modelValue" :title="title" :description="summary" :busy="busy" @update:model-value="emit('update:modelValue', $event)">
    <form :id="formId" class="flex flex-col gap-4" @submit.prevent="confirm">
      <p class="text-sm text-muted-foreground">{{ t('coreVersions.dialogHelp') }}</p>
      <Notice v-if="stats === false" tone="warning">
        <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
        <i18n-t keypath="coreVersions.dialogNoStats" tag="span" scope="global">
          <template #flag><code>with_v2ray_api</code></template>
        </i18n-t>
      </Notice>
      <Notice v-else-if="stats === null" :tone="official ? 'warning' : 'info'">
        <i18n-t :keypath="official ? 'coreVersions.dialogOfficial' : 'coreVersions.dialogUnknown'" tag="span" scope="global">
          <template #flag><code>with_v2ray_api</code></template>
          <template #make><code>make core</code></template>
        </i18n-t>
        {{ t('coreVersions.dialogNoAccept') }}
      </Notice>
      <Field v-if="stats !== true" orientation="horizontal">
        <Checkbox :id="acceptId" v-model="accept" :disabled="busy" />
        <FieldLabel :for="acceptId" class="font-normal">{{ stats === false ? t('coreVersions.acceptNoStats') : t('coreVersions.switchAnyway') }}</FieldLabel>
      </Field>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSubmit || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ t('common.confirm') }}
      </Button>
    </template>
  </FormDialog>
</template>
