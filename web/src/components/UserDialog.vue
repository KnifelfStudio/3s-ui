<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldDescription, FieldGroup, FieldLabel, FieldLegend, FieldSet } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { errorText } from '../api/errors'
import type { Inbound } from '../api/inbounds'
import type { User, UserInput } from '../api/users'
import { t } from '../i18n'
import { PROTOCOL_LABELS } from '../utils/inbounds'
import { CREDENTIAL_FIELDS, credentialsValid, emptyUserDraft, fromUser, isValidPassword, isValidUuid, toUserInput, type UserDraft } from '../utils/users'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'

const props = defineProps<{
  modelValue: boolean
  /** 要编辑的用户；null 表示新建。 */
  target: User | null
  /** 可供绑定的入站（含已停用的）。 */
  inbounds: Inbound[]
  /** 保存。抛出的错误显示在对话框里，成功则关闭。 */
  submit: (input: UserInput, id: number | null) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const editing = computed(() => props.target !== null)
const draft = ref<UserDraft>(emptyUserDraft([]))
const tab = ref('basic')
const busy = ref(false)
const error = ref('')
const formId = useId()

// 对话框打开时 reka 把焦点给内容里第一个可聚焦的元素，那是标签页的「基础」：名称输入框挂载时先一步聚焦它，
// reka 见焦点已经在内容里就不再抢（挂载时才会调用，不会在重新渲染时反复聚焦）。
function focusName(input: unknown) {
  ;(input as { $el?: HTMLElement } | null)?.$el?.focus()
}

// 每次打开都从头来过：编辑的从用户读出，新建的默认绑定所有入站。
watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    draft.value = props.target ? fromUser(props.target) : emptyUserDraft(props.inbounds.map((i) => i.id))
    tab.value = 'basic'
    error.value = ''
  },
)

// 数字框的 min 已经挡住了负号，这里是数据层自己的底线：负数与 NaN 不能保存。
const quotaInvalid = computed(() => draft.value.quotaGb !== null && !(draft.value.quotaGb >= 0))
const canSave = computed(() => draft.value.name.trim() !== '' && !quotaInvalid.value && credentialsValid(draft.value))

// 「高级」里逐个入站指定凭据：只列已勾选的。已绑定的入站（编辑时）没填就是不变，新绑定的没填则用默认密码或自动生成。
const credentialInbounds = computed(() => props.inbounds.filter((i) => draft.value.inboundIds.includes(i.id)))
const defaultPasswordInvalid = computed(() => draft.value.defaultPassword.trim() !== '' && !isValidPassword(draft.value.defaultPassword.trim()))
const isBound = (id: number) => props.target?.inbound_ids.includes(id) ?? false
const typed = (id: number, field: 'uuid' | 'password') => draft.value.credentials[id]?.[field] ?? ''
function setTyped(id: number, field: 'uuid' | 'password', value: string | number) {
  draft.value.credentials[id] = { ...draft.value.credentials[id], [field]: String(value) }
}
const placeholder = (id: number, field: 'uuid' | 'password') =>
  isBound(id) ? t('users.keepUnchanged') : field === 'password' && draft.value.defaultPassword.trim() ? t('users.useDefaultPassword') : t('users.autoGenerate')
const invalidTyped = (id: number, field: 'uuid' | 'password') => {
  const v = typed(id, field).trim()
  return v !== '' && !(field === 'uuid' ? isValidUuid(v) : isValidPassword(v))
}
const typedError = (id: number, field: 'uuid' | 'password') => (invalidTyped(id, field) ? t(field === 'uuid' ? 'users.uuidInvalid' : 'users.passwordInvalid') : undefined)

function setBound(id: number, on: boolean | 'indeterminate') {
  const rest = draft.value.inboundIds.filter((i) => i !== id)
  draft.value.inboundIds = on === true ? [...rest, id] : rest
}

// 0 = 不重置，1–31 = 每月几号。选项值就是数字，所以不存在「空值」让 reka 的 Select 拒绝。
const resetItems = computed(() => [
  { label: t('users.noReset'), value: 0 },
  ...Array.from({ length: 31 }, (_, i) => ({ label: t('users.monthlyDay', { day: i + 1 }), value: i + 1 })),
])

// 配额以 GB 填写，可以是小数：关掉步进吸附（缺省会把 2.5 吸到 3），也不要千分位（1000 而不是 1,000）。
const QUOTA_FORMAT = { useGrouping: false, maximumFractionDigits: 3 }

async function save() {
  busy.value = true
  error.value = ''
  try {
    await props.submit(toUserInput(draft.value), props.target?.id ?? null)
    emit('update:modelValue', false)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog :model-value="modelValue" :title="editing ? t('users.edit') : t('users.create')" :busy="busy" @update:model-value="emit('update:modelValue', $event)">
    <form :id="formId" class="flex flex-col gap-4" @submit.prevent="save">
      <Notice v-if="error" tone="error">{{ error }}</Notice>

      <Tabs v-model="tab">
        <TabsList class="w-full">
          <TabsTrigger value="basic">{{ t('common.basic') }}</TabsTrigger>
          <TabsTrigger value="advanced">{{ t('common.advanced') }}</TabsTrigger>
        </TabsList>

        <TabsContent value="basic" class="pt-2">
          <FieldGroup>
            <FormField v-slot="{ id, describedby }" :label="t('users.name')" :description="t('users.nameHint')">
              <Input :id="id" :ref="focusName" v-model="draft.name" maxlength="64" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
            </FormField>

            <FormField
              v-slot="{ id, invalid, describedby }"
              :label="t('users.defaultPassword')"
              :description="editing ? t('users.defaultPasswordHintEdit') : t('users.defaultPasswordHint')"
              :error="defaultPasswordInvalid ? t('users.passwordInvalid') : undefined"
            >
              <Input
                :id="id"
                v-model="draft.defaultPassword"
                :placeholder="t('users.autoGenerate')"
                autocomplete="off"
                :disabled="busy"
                :aria-invalid="invalid"
                :aria-describedby="describedby"
              />
            </FormField>

            <FieldSet>
              <FieldLegend variant="label">{{ t('users.inbounds') }}</FieldLegend>
              <p v-if="inbounds.length === 0" class="text-sm text-muted-foreground">{{ t('users.inboundsEmpty') }}</p>
              <FieldGroup class="gap-3">
                <Field v-for="inb in inbounds" :key="inb.id" orientation="horizontal" :data-disabled="busy ? 'true' : undefined">
                  <Checkbox :id="`${formId}-inbound-${inb.id}`" :model-value="draft.inboundIds.includes(inb.id)" :disabled="busy" @update:model-value="setBound(inb.id, $event)" />
                  <FieldLabel :for="`${formId}-inbound-${inb.id}`" class="flex-wrap gap-x-2 gap-y-1 font-normal">
                    <span class="wrap-anywhere">{{ inb.name }}</span>
                    <span class="text-muted-foreground">{{ PROTOCOL_LABELS[inb.protocol] }} · {{ inb.port }}</span>
                    <Badge v-if="!inb.enabled" variant="secondary">{{ t('users.inboundDisabled') }}</Badge>
                  </FieldLabel>
                </Field>
              </FieldGroup>
              <FieldDescription v-if="inbounds.length">{{ t('users.credentialsNote') }}</FieldDescription>
            </FieldSet>
          </FieldGroup>
        </TabsContent>

        <TabsContent value="advanced" class="pt-2">
          <FieldGroup>
            <Notice tone="info">{{ t('users.quotaInfo') }}</Notice>

            <FieldSet>
              <FieldLegend>{{ t('users.credentialsHeading') }}</FieldLegend>
              <FieldDescription>{{ t('users.credentialsAdvancedHint') }}</FieldDescription>
              <p v-if="!credentialInbounds.length" class="text-sm text-muted-foreground">{{ t('users.credentialsNone') }}</p>
              <!-- 每个入站一组，左边一道竖线把它的字段与别的入站分开 -->
              <FieldSet v-for="inb in credentialInbounds" :key="inb.id" class="gap-3 border-l-2 pl-3">
                <FieldLegend variant="label" class="mb-0">
                  {{ inb.name }}
                  <span class="font-normal text-muted-foreground">{{ PROTOCOL_LABELS[inb.protocol] }}</span>
                </FieldLegend>
                <FormField v-if="CREDENTIAL_FIELDS[inb.protocol].uuid" v-slot="{ id, invalid, describedby }" :label="t('users.uuid')" :error="typedError(inb.id, 'uuid')">
                  <Input
                    :id="id"
                    :model-value="typed(inb.id, 'uuid')"
                    :placeholder="placeholder(inb.id, 'uuid')"
                    autocomplete="off"
                    :disabled="busy"
                    :aria-label="`${inb.name} ${t('users.uuid')}`"
                    :aria-invalid="invalid"
                    :aria-describedby="describedby"
                    @update:model-value="setTyped(inb.id, 'uuid', $event)"
                  />
                </FormField>
                <FormField v-if="CREDENTIAL_FIELDS[inb.protocol].password" v-slot="{ id, invalid, describedby }" :label="t('users.password')" :error="typedError(inb.id, 'password')">
                  <Input
                    :id="id"
                    :model-value="typed(inb.id, 'password')"
                    :placeholder="placeholder(inb.id, 'password')"
                    autocomplete="off"
                    :disabled="busy"
                    :aria-label="`${inb.name} ${t('users.password')}`"
                    :aria-invalid="invalid"
                    :aria-describedby="describedby"
                    @update:model-value="setTyped(inb.id, 'password', $event)"
                  />
                </FormField>
              </FieldSet>
            </FieldSet>

            <FieldSet>
              <FieldLegend>{{ t('users.limitsHeading') }}</FieldLegend>
              <FieldGroup>
                <FormField v-slot="{ id, invalid, describedby }" :label="t('users.quota')" :description="t('users.quotaHint')" :error="quotaInvalid ? t('users.quotaNegative') : undefined">
                  <NumberInput :id="id" v-model="draft.quotaGb" :min="0" :step-snapping="false" :format-options="QUOTA_FORMAT" :placeholder="t('users.unlimited')" :disabled="busy" :aria-invalid="invalid" :aria-describedby="describedby" />
                </FormField>

                <FormField v-slot="{ id, describedby }" :label="t('users.resetLabel')" :description="t('users.resetHint')">
                  <Select :model-value="draft.resetDay" :disabled="busy" @update:model-value="draft.resetDay = Number($event)">
                    <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue :placeholder="t('users.noReset')" /></SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="o in resetItems" :key="o.value" :value="o.value">{{ o.label }}</SelectItem>
                    </SelectContent>
                  </Select>
                </FormField>

                <FormField v-slot="{ id, describedby }" :label="t('users.expires')" :description="t('users.expiresHint')">
                  <!-- 原生日期输入：值就是 YYYY-MM-DD，清空是空串（永不过期） -->
                  <Input :id="id" type="date" :model-value="draft.expiresOn" :disabled="busy" :aria-describedby="describedby" @update:model-value="draft.expiresOn = String($event)" />
                </FormField>
              </FieldGroup>
            </FieldSet>
          </FieldGroup>
        </TabsContent>
      </Tabs>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSave || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ editing ? t('common.save') : t('common.create') }}
      </Button>
    </template>
  </FormDialog>
</template>
