<script setup lang="ts">
// 添加 Warp（5.4）：一键注册（服务器在本机生成密钥对、向 Cloudflare 注册）或导入一份 wg-quick 配置。两条路得到的都是普通的 WireGuard 出站。
import { ExternalLink, Upload } from '@lucide/vue'
import { computed, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import type { OutboundInput } from '../api/outbounds'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import { parseWgQuick } from '../utils/wireguard'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'

const props = defineProps<{
  modelValue: boolean
  /** 一键注册。抛出的错误显示在对话框里，成功则关闭。 */
  register: (tag: string, acceptTerms: boolean) => Promise<void>
  /** 用导入的配置建出站。 */
  create: (input: OutboundInput) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const TERMS_URL = 'https://www.cloudflare.com/application/terms/'
const PLACEHOLDER = '[Interface]\nPrivateKey = …\nAddress = 172.16.0.2/32\n\n[Peer]\nPublicKey = …\nEndpoint = engage.cloudflareclient.com:2408'

const tab = ref('register')
const tag = ref('warp')
const accepted = ref(false)
const config = ref('')
const busy = ref(false)
const error = ref('')
const formId = useId()
const agreeId = useId()
const configId = useId()

// 配置里有私钥：打开和关闭时都清空，不在页面上多留。条款每次都要重新勾选。
watch(
  () => props.modelValue,
  () => {
    tab.value = 'register'
    tag.value = 'warp'
    accepted.value = false
    config.value = error.value = ''
  },
)
watch(tab, () => (error.value = ''))

const parsed = computed(() => (config.value.trim() ? parseWgQuick(config.value) : null))
const parseError = computed(() => (parsed.value && !parsed.value.ok ? parsed.value.error : ''))
const ignored = computed(() => (parsed.value?.ok ? parsed.value.ignored : []))
const canSubmit = computed(() => !!tag.value.trim() && (tab.value === 'register' ? accepted.value : parsed.value?.ok === true))

// 选文件只是在浏览器里把文本读进框里；wg-quick 配置只有几百字节。
const MAX_FILE_BYTES = 64 * 1024
const fileInput = ref<HTMLInputElement>()
async function pick(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > MAX_FILE_BYTES) {
    error.value = t('warp.fileTooLarge')
    return
  }
  config.value = await file.text()
  error.value = ''
}

async function save() {
  busy.value = true
  error.value = ''
  try {
    if (tab.value === 'register') await props.register(tag.value.trim(), accepted.value)
    else if (parsed.value?.ok) await props.create({ tag: tag.value.trim(), type: 'wireguard', options: parsed.value.options })
    emit('update:modelValue', false)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog :model-value="modelValue" :title="t('warp.title')" :busy="busy" @update:model-value="emit('update:modelValue', $event)">
    <form :id="formId" class="flex flex-col gap-4" @submit.prevent="save">
      <Notice v-if="error" tone="error">{{ error }}</Notice>

      <Tabs v-model="tab">
        <TabsList class="w-full">
          <TabsTrigger value="register" :disabled="busy">{{ t('warp.register') }}</TabsTrigger>
          <TabsTrigger value="import" :disabled="busy">{{ t('warp.import') }}</TabsTrigger>
        </TabsList>

        <!-- 标签在两个页签里是同一项，所以内容区只有一块：value 跟着当前页签走（始终是展开的），
             key 让它随页签重建，reka 才会把内容登记到新的页签上（否则页签的 aria-controls 停在旧值）。表单状态都在上面，重建不丢 -->
        <TabsContent :key="tab" :value="tab" class="pt-2">
          <FieldGroup>
            <FormField v-slot="{ id, describedby }" :label="t('routing.form.tag')" :description="t('warp.tagHint')">
              <Input :id="id" v-model="tag" maxlength="32" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
            </FormField>

            <template v-if="tab === 'register'">
              <p class="text-sm">{{ t('warp.registerHelp') }}</p>
              <p class="text-sm text-muted-foreground">{{ t('warp.registerNote') }}</p>
              <Field orientation="horizontal">
                <Checkbox :id="agreeId" v-model="accepted" :disabled="busy" />
                <FieldLabel :for="agreeId" class="font-normal">
                  <i18n-t keypath="warp.agree" tag="span" scope="global">
                    <template #terms>
                      <a :href="TERMS_URL" target="_blank" rel="noopener noreferrer" class="inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline">
                        {{ t('warp.terms') }}<ExternalLink class="size-3.5" />
                      </a>
                    </template>
                  </i18n-t>
                </FieldLabel>
              </Field>
            </template>

            <template v-else>
              <!-- 标签行右边放「从文件读取」，所以不用 FormField（它的标签独占一行），说明与错误的关联照它的做法自己接 -->
              <Field :data-invalid="parseError ? 'true' : undefined">
                <div class="flex items-center justify-between gap-2">
                  <FieldLabel :for="configId">{{ t('warp.config') }}</FieldLabel>
                  <Button type="button" variant="ghost" size="sm" class="text-foreground" :disabled="busy" @click="fileInput?.click()">
                    <Upload data-icon="inline-start" />
                    {{ t('certs.fromFile') }}
                  </Button>
                  <input ref="fileInput" type="file" accept=".conf,.txt" hidden @change="pick" />
                </div>
                <!-- 密钥是 base64，等宽才看得出有没有贴全 -->
                <Textarea
                  :id="configId"
                  v-model="config"
                  class="max-h-72 min-h-52 font-mono"
                  :placeholder="PLACEHOLDER"
                  spellcheck="false"
                  autocomplete="off"
                  :disabled="busy"
                  :aria-invalid="parseError ? true : undefined"
                  :aria-describedby="parseError ? `${configId}-error ${configId}-hint` : `${configId}-hint`"
                />
                <FieldDescription :id="`${configId}-hint`">{{ t('warp.configHint') }}</FieldDescription>
                <FieldError v-if="parseError" :id="`${configId}-error`">{{ parseError }}</FieldError>
              </Field>
              <p v-if="ignored.length" class="text-sm text-muted-foreground">{{ t('warp.ignored', { list: ignored.join(t('common.listSep')) }) }}</p>
            </template>
          </FieldGroup>
        </TabsContent>
      </Tabs>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSubmit || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ tab === 'register' ? t('warp.submitRegister') : t('warp.submitImport') }}
      </Button>
    </template>
  </FormDialog>
</template>
