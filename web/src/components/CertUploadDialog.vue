<script setup lang="ts">
import { Upload } from '@lucide/vue'
import { computed, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import type { Cert, CertUpload } from '../api/certs'
import { t } from '../i18n'
import { pemHint, uploadErrorText } from '../utils/certs'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'

const props = defineProps<{
  modelValue: boolean
  /** 要替换的证书（只能是上传的）；null 表示上传一张新证书。 */
  target: Cert | null
  /** 提交。抛出的错误显示在对话框里，成功则清空并关闭。 */
  submit: (body: CertUpload) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const certificate = ref('')
const privateKey = ref('')
const formId = useId()
const certId = `${formId}-certificate`
const keyId = `${formId}-key`
const busy = ref(false)
const error = ref('')

// 私钥只在这个对话框里短暂停留：打开和关闭时都清空（后端从不返回它，这里也从不回显）。
watch(
  () => props.modelValue,
  () => {
    certificate.value = privateKey.value = error.value = ''
  },
)

const certHint = computed(() => pemHint(certificate.value, 'certificate'))
const keyHint = computed(() => pemHint(privateKey.value, 'key'))
const canSubmit = computed(() => !!certificate.value.trim() && !!privateKey.value.trim() && !certHint.value && !keyHint.value)

// 选文件只是在浏览器里把文本读进框里，文件本身不上传；证书与私钥文件只有几 KB，与后端的请求体上限一致地拦掉大文件。
const MAX_FILE_BYTES = 64 * 1024
const certInput = ref<HTMLInputElement>()
const keyInput = ref<HTMLInputElement>()
async function pick(e: Event, field: 'certificate' | 'key') {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 同一个文件可以再选一次
  if (!file) return
  if (file.size > MAX_FILE_BYTES) {
    error.value = t('certs.fileTooLarge')
    return
  }
  const text = await file.text()
  if (field === 'certificate') certificate.value = text
  else privateKey.value = text
  error.value = ''
}

async function save() {
  busy.value = true
  error.value = ''
  try {
    await props.submit({ certificate: certificate.value, private_key: privateKey.value })
    emit('update:modelValue', false)
  } catch (e) {
    error.value = uploadErrorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog
    :model-value="modelValue"
    :title="target ? t('certs.replaceTitle') : t('certs.upload')"
    :description="target ? t('certs.replaceHelp') : t('certs.uploadHelp')"
    :busy="busy"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <form :id="formId" @submit.prevent="save">
      <FieldGroup>
        <Notice v-if="error" tone="error">{{ error }}</Notice>

        <FormField v-if="target" v-slot="{ id }" :label="t('certs.domain')">
          <Input :id="id" :model-value="target.domain" readonly />
        </FormField>

        <!-- 标签行右边放「从文件读取」（text-foreground：别从无效的 Field 继承 text-destructive），所以不用 FormField（它的标签独占一行），说明与错误的关联照它的做法自己接 -->
        <Field :data-invalid="certHint ? 'true' : undefined">
          <div class="flex items-center justify-between gap-2">
            <FieldLabel :for="certId">{{ t('certs.chain') }}</FieldLabel>
            <Button type="button" variant="ghost" size="sm" class="text-foreground" :disabled="busy" @click="certInput?.click()">
              <Upload data-icon="inline-start" />
              {{ t('certs.fromFile') }}
            </Button>
            <input ref="certInput" type="file" accept=".pem,.crt,.cer,.txt" hidden @change="pick($event, 'certificate')" />
          </div>
          <Textarea
            :id="certId"
            v-model="certificate"
            class="max-h-56 min-h-36 font-mono"
            placeholder="-----BEGIN CERTIFICATE-----"
            spellcheck="false"
            autocomplete="off"
            :disabled="busy"
            :aria-invalid="certHint ? true : undefined"
            :aria-describedby="certHint ? `${certId}-error ${certId}-hint` : `${certId}-hint`"
          />
          <FieldDescription :id="`${certId}-hint`">{{ t('certs.chainHint') }}</FieldDescription>
          <FieldError v-if="certHint" :id="`${certId}-error`">{{ certHint }}</FieldError>
        </Field>

        <Field :data-invalid="keyHint ? 'true' : undefined">
          <div class="flex items-center justify-between gap-2">
            <FieldLabel :for="keyId">{{ t('certs.privateKey') }}</FieldLabel>
            <Button type="button" variant="ghost" size="sm" class="text-foreground" :disabled="busy" @click="keyInput?.click()">
              <Upload data-icon="inline-start" />
              {{ t('certs.fromFile') }}
            </Button>
            <input ref="keyInput" type="file" accept=".pem,.key,.txt" hidden @change="pick($event, 'key')" />
          </div>
          <Textarea
            :id="keyId"
            v-model="privateKey"
            class="max-h-56 min-h-36 font-mono"
            placeholder="-----BEGIN PRIVATE KEY-----"
            spellcheck="false"
            autocomplete="off"
            :disabled="busy"
            :aria-invalid="keyHint ? true : undefined"
            :aria-describedby="keyHint ? `${keyId}-error ${keyId}-hint` : `${keyId}-hint`"
          />
          <FieldDescription :id="`${keyId}-hint`">{{ t('certs.keyHint') }}</FieldDescription>
          <FieldError v-if="keyHint" :id="`${keyId}-error`">{{ keyHint }}</FieldError>
        </Field>
      </FieldGroup>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSubmit || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ target ? t('certs.replace') : t('certs.uploadSubmit') }}
      </Button>
    </template>
  </FormDialog>
</template>
