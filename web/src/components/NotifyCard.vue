<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup, FieldLegend, FieldSeparator, FieldSet } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { InputGroup, InputGroupAddon, InputGroupInput, InputGroupText } from '@/components/ui/input-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import type { NotifyField } from '../api/notify'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import SwitchField from './SwitchField.vue'
import { useNotify } from '../composables/useNotify'
import {
  formFrom,
  initialValues,
  notifyBody,
  notifyChip,
  notifyDirty,
  notifyProblems,
  problemsClear,
  testErrorText,
  type NotifyForm,
} from '../utils/notify'
import { formatDateTime } from '../utils/time'

/** 设置页的「通知」：通道（表单按后端的字段定义渲染）、事件开关与阈值、冷却、测试消息与最近的发送状态。独立保存。 */
/** 保存成功：Telegram Bot 复用这里的 Token，它的卡片要重读一次。 */
const emit = defineEmits<{ saved: [] }>()

const { saved, loadError, load, save, test } = useNotify()

// 表单只在第一次读到、保存成功后按服务端重置。
const form = ref<NotifyForm | null>(null)
watch(saved, (s) => s && !form.value && (form.value = formFrom(s)), { immediate: true })

const channel = computed(() => saved.value?.channels.find((c) => c.id === form.value?.channel))
const problems = computed(() => (saved.value && form.value && channel.value ? notifyProblems(saved.value, form.value, channel.value) : null))
const canSave = computed(() => {
  if (!saved.value || !form.value || !channel.value || !problems.value) return false
  return problemsClear(problems.value) && notifyDirty(saved.value, form.value, channel.value)
})
const chip = computed(() => (saved.value ? notifyChip(saved.value) : null))
/** 秘密字段已为这个通道设置过：可以留空保持。 */
const secretSet = (f: NotifyField) => !!saved.value?.configured && saved.value.channel === form.value?.channel && !!saved.value.set[f.id]

function onChannel(value: unknown) {
  const c = saved.value?.channels.find((x) => x.id === value)
  if (form.value && c && saved.value) {
    form.value.channel = c.id
    form.value.values = initialValues(c, saved.value)
  }
}

const saving = ref(false)
const error = ref('')
const notice = ref('')

async function submit() {
  if (!saved.value || !form.value || !channel.value) return
  saving.value = true
  error.value = notice.value = ''
  try {
    await save(notifyBody(form.value, saved.value, channel.value))
    form.value = saved.value ? formFrom(saved.value) : null // 清掉输入过的凭据
    notice.value = t('notify.saved')
    emit('saved')
  } catch (e) {
    error.value = errorText(e) // 输入保留，方便改正
  } finally {
    saving.value = false
  }
}

const testing = ref(false)
const testError = ref('')
async function submitTest() {
  testing.value = true
  testError.value = notice.value = ''
  try {
    await test()
    notice.value = t('notify.testSent')
  } catch (e) {
    testError.value = testErrorText(e)
    await load() // 失败原因也记进了状态
  } finally {
    testing.value = false
  }
}
</script>

<template>
  <SectionCard :title="t('notify.title')">
    <template #extra>
      <StatusTag v-if="chip" :tone="chip.color">{{ chip.label }}</StatusTag>
    </template>
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <div v-else-if="!saved || !form || !channel || !problems" class="flex flex-col gap-2">
      <Skeleton class="h-4 w-full" />
      <Skeleton class="h-4 w-2/3" />
    </div>
    <div v-else class="flex flex-col gap-4">
      <p class="text-sm text-muted-foreground">{{ t('notify.intro') }}</p>

      <div v-if="saved.configured" class="flex flex-col gap-1 text-sm">
        <div v-if="saved.status.last_sent_at">{{ t('notify.lastSent', { time: formatDateTime(saved.status.last_sent_at) }) }}</div>
        <div v-else class="text-muted-foreground">{{ t('notify.noneSent') }}</div>
        <div v-if="saved.status.sent || saved.status.suppressed || saved.status.dropped" class="text-muted-foreground">
          {{ t('notify.sent', { n: saved.status.sent }, saved.status.sent)
          }}<template v-if="saved.status.suppressed">{{ t('notify.suppressed', { n: saved.status.suppressed }) }}</template
          ><template v-if="saved.status.dropped">{{ t('notify.dropped', { n: saved.status.dropped }) }}</template>{{ t('notify.countsNote') }}
        </div>
        <Notice v-if="saved.status.last_error" tone="error" class="mt-1">
          {{ saved.status.last_error_at ? t('notify.errorAt', { time: formatDateTime(saved.status.last_error_at), error: saved.status.last_error }) : saved.status.last_error }}
        </Notice>
      </div>

      <form @submit.prevent="submit">
        <FieldGroup>
          <FieldSet>
            <FieldLegend>{{ t('notify.sectionChannel') }}</FieldLegend>
            <FieldGroup>
              <SwitchField v-model="form.enabled" :label="t('notify.enable')" :disabled="saving" />
              <FormField v-if="saved.channels.length > 1" v-slot="{ id }" :label="t('notify.channel')" class="sm:max-w-90">
                <Select :model-value="form.channel" :disabled="saving" @update:model-value="onChannel">
                  <SelectTrigger :id="id" class="w-full"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="c in saved.channels" :key="c.id" :value="c.id">{{ c.name }}</SelectItem>
                  </SelectContent>
                </Select>
              </FormField>
              <p v-if="channel.help" class="text-sm text-muted-foreground wrap-anywhere">{{ channel.help }}</p>
              <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,20rem),1fr))] gap-x-6 gap-y-4">
                <FormField
                  v-for="f in channel.fields"
                  :key="`${channel.id}.${f.id}`"
                  v-slot="{ id, invalid, describedby }"
                  :label="f.required ? f.label : t('common.optional', { label: f.label })"
                  :error="problems.fields[f.id]"
                >
                  <PasswordInput
                    v-if="f.secret"
                    :id="id"
                    v-model="form.values[f.id]"
                    :placeholder="secretSet(f) ? t('common.keepSecret') : f.hint"
                    autocomplete="new-password"
                    :disabled="saving"
                    :aria-invalid="invalid"
                    :aria-describedby="describedby"
                  />
                  <Input v-else :id="id" v-model="form.values[f.id]" :placeholder="f.hint" autocomplete="off" :disabled="saving" :aria-invalid="invalid" :aria-describedby="describedby" />
                </FormField>
              </div>
            </FieldGroup>
          </FieldSet>

          <FieldSeparator />

          <FieldSet>
            <FieldLegend>{{ t('notify.events') }}</FieldLegend>
            <!-- 同一行的卡片等高，阈值输入贴卡片下沿（mt-auto）：说明文字长短不一，输入框仍然对齐。 -->
            <div class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,18.75rem),1fr))] gap-3">
              <div v-for="k in saved.kinds" :key="k.id" class="flex flex-col gap-3 rounded-lg border p-3">
                <SwitchField v-model="form.events[k.id].enabled" :label="k.name" :description="k.description" :disabled="saving" />
                <FormField
                  v-if="k.threshold && form.events[k.id].enabled"
                  v-slot="{ id, invalid, describedby }"
                  :label="k.threshold.label"
                  :description="k.threshold.multi ? t('notify.multiHint') : undefined"
                  :error="problems.events[k.id]"
                  class="mt-auto max-w-70"
                >
                  <InputGroup>
                    <InputGroupInput :id="id" v-model="form.events[k.id].threshold" :disabled="saving" :aria-invalid="invalid" :aria-describedby="describedby" />
                    <InputGroupAddon v-if="k.threshold.unit" align="inline-end"><InputGroupText>{{ k.threshold.unit }}</InputGroupText></InputGroupAddon>
                  </InputGroup>
                </FormField>
              </div>
            </div>
          </FieldSet>

          <FieldSeparator />

          <FieldSet>
            <FieldLegend>{{ t('notify.sectionDelivery') }}</FieldLegend>
            <FieldGroup>
              <FormField v-slot="{ id, invalid, describedby }" :label="t('notify.cooldown')" :description="t('notify.cooldownHint')" :error="problems.cooldown" class="sm:max-w-90">
                <NumberInput :id="id" v-model="form.cooldown" :disabled="saving" :aria-invalid="invalid" :aria-describedby="describedby">
                  <template #suffix>{{ t('notify.minutes') }}</template>
                </NumberInput>
              </FormField>
              <SwitchField v-model="form.recovery" :label="t('notify.recovery')" :description="t('notify.recoveryHint')" :disabled="saving" />
            </FieldGroup>
          </FieldSet>

          <Notice v-if="error" tone="error">{{ error }}</Notice>
          <Notice v-if="testError" tone="error">{{ testError }}</Notice>
          <Notice v-if="notice" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
          <div class="flex flex-wrap justify-end gap-2">
            <Button type="button" variant="outline" :disabled="!saved.configured || testing || saving" @click="submitTest">
              <Spinner v-if="testing" data-icon="inline-start" />
              {{ t('notify.test') }}
            </Button>
            <Button type="submit" :disabled="!canSave || saving">
              <Spinner v-if="saving" data-icon="inline-start" />
              {{ t('common.save') }}
            </Button>
          </div>
        </FieldGroup>
      </form>
    </div>
  </SectionCard>
</template>
