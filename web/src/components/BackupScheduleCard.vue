<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import type { BackupTargetField } from '../api/backup'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import SwitchField from './SwitchField.vue'
import { useBackupSchedule } from '../composables/useBackupSchedule'
import { formatBytes } from '../utils/bytes'
import {
  formFrom,
  initialValues,
  problemsClear,
  runErrorText,
  scheduleBody,
  scheduleChip,
  scheduleDirty,
  scheduleProblems,
  type ScheduleForm,
} from '../utils/backupSchedule'
import { formatDateTime } from '../utils/time'
import { toneTextClass } from '../utils/tone'

/** 「备份与恢复」页的定时备份：计划、目标（表单按后端的字段定义渲染）、口令与最近一次的结果。 */

const { saved, loadError, save, runNow } = useBackupSchedule()

// 表单只在第一次读到、保存成功后按服务端重置；备份进行中的轮询不覆盖正在填的内容。
const form = ref<ScheduleForm | null>(null)
watch(saved, (s) => s && !form.value && (form.value = formFrom(s)), { immediate: true })

const target = computed(() => saved.value?.targets.find((t) => t.id === form.value?.target))
const problems = computed(() => (saved.value && form.value && target.value ? scheduleProblems(saved.value, form.value, target.value) : null))
const canSave = computed(() => {
  if (!saved.value || !form.value || !target.value || !problems.value) return false
  return problemsClear(problems.value) && scheduleDirty(saved.value, form.value, target.value)
})
const chip = computed(() => (saved.value ? scheduleChip(saved.value) : null))
/** 秘密字段已为这个目标设置过：可以留空保持。 */
const secretSet = (f: BackupTargetField) => !!saved.value?.configured && saved.value.target === form.value?.target && !!saved.value.set[f.id]
const passphraseKept = computed(() => !!saved.value?.passphrase_set && !form.value?.clearPassphrase)

// 换目标：字段换成新目标的初值（v-model 已先把 target 改过来）。
function onTarget(id: unknown) {
  const next = saved.value?.targets.find((x) => x.id === id)
  if (form.value && next && saved.value) form.value.values = initialValues(next, saved.value)
}

const clearId = useId()
const saving = ref(false)
const error = ref('')
const notice = ref('')

async function submit() {
  if (!form.value || !target.value) return
  saving.value = true
  error.value = notice.value = ''
  try {
    await save(scheduleBody(form.value, target.value))
    form.value = saved.value ? formFrom(saved.value) : null // 清掉输入过的口令与凭据
    notice.value = t(saved.value?.enabled ? 'backupSchedule.savedEnabled' : 'backupSchedule.saved')
  } catch (e) {
    error.value = errorText(e) // 输入保留，方便改正
  } finally {
    saving.value = false
  }
}

const runError = ref('')
async function submitRun() {
  runError.value = notice.value = ''
  try {
    await runNow()
  } catch (e) {
    runError.value = runErrorText(e)
  }
}
</script>

<template>
  <SectionCard :title="t('backupSchedule.title')">
    <template #extra>
      <StatusTag v-if="chip" :tone="chip.color">{{ chip.label }}</StatusTag>
    </template>
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <div v-else-if="!saved || !form || !target || !problems" class="flex flex-col gap-2">
      <Skeleton class="h-4 w-full" />
      <Skeleton class="h-4 w-2/3" />
    </div>
    <div v-else class="flex flex-col gap-4">
      <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
      <i18n-t keypath="backupSchedule.intro" tag="p" scope="global" class="text-sm text-muted-foreground">
        <template #cmd><code>cantabox restore</code></template>
      </i18n-t>

      <div v-if="saved.configured" class="flex flex-col gap-1 text-sm">
        <div v-if="saved.status.last_run_at">
          {{ t('backupSchedule.lastRun', { time: formatDateTime(saved.status.last_run_at) }) }}<span :class="toneTextClass(saved.status.last_error ? 'error' : 'success')">{{
            saved.status.last_error ? t('common.failed') : t('common.success')
          }}</span>
        </div>
        <div v-else>{{ t('backupSchedule.never') }}</div>
        <div v-if="saved.status.last_ok_at && saved.status.last_file" class="text-muted-foreground">
          {{ t('backupSchedule.lastOk', { time: formatDateTime(saved.status.last_ok_at) }) }}<code class="wrap-anywhere">{{ saved.status.last_file }}</code>
          {{ t('backupSchedule.size', { size: formatBytes(saved.status.last_size), files: saved.status.files ? t('backupSchedule.files', { n: saved.status.files }) : '' }) }}
        </div>
        <div v-if="saved.next_run_at" class="text-muted-foreground">{{ t('backupSchedule.next', { time: formatDateTime(saved.next_run_at) }) }}</div>
        <Notice v-if="saved.status.last_error" tone="error" class="mt-1">{{ saved.status.last_error }}</Notice>
      </div>

      <form @submit.prevent="submit">
        <FieldGroup>
          <Notice tone="warning">
            <i18n-t keypath="backupSchedule.warning" tag="span" scope="global">
              <template #key><code>secret.key</code></template>
              <template #lost><strong>{{ t('backupSchedule.lost') }}</strong></template>
            </i18n-t>
          </Notice>
          <SwitchField v-model="form.enabled" :label="t('backupSchedule.enable')" :disabled="saving" />
          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <FormField v-slot="{ id, invalid, describedby }" :label="t('backupSchedule.every')" :description="t('backupSchedule.everyHint')" :error="problems.every">
              <NumberInput :id="id" v-model="form.every_hours" :disabled="saving" :aria-invalid="invalid" :aria-describedby="describedby">
                <template #suffix>{{ t('backupSchedule.hours') }}</template>
              </NumberInput>
            </FormField>
            <FormField v-slot="{ id, invalid, describedby }" :label="t('backupSchedule.keep')" :error="problems.keep">
              <NumberInput :id="id" v-model="form.keep" :disabled="saving" :aria-invalid="invalid" :aria-describedby="describedby">
                <template #suffix>{{ t('backupSchedule.copies') }}</template>
              </NumberInput>
            </FormField>
          </div>
          <FormField v-slot="{ id }" :label="t('backupSchedule.target')">
            <Select v-model="form.target" :disabled="saving" @update:model-value="onTarget">
              <SelectTrigger :id="id" class="w-full"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="x in saved.targets" :key="x.id" :value="x.id">{{ x.name }}</SelectItem>
              </SelectContent>
            </Select>
          </FormField>
          <FormField
            v-for="f in target.fields"
            :key="`${target.id}.${f.id}`"
            v-slot="{ id, invalid, describedby }"
            :label="f.required ? f.label : t('common.optional', { label: f.label })"
            :error="problems.fields[f.id]"
          >
            <!-- 选项字段的值读到空时触发器显示占位，而不是一片空白 -->
            <Select v-if="f.options.length" :model-value="form.values[f.id] || undefined" :disabled="saving" @update:model-value="form.values[f.id] = String($event)">
              <SelectTrigger :id="id" class="w-full" :aria-invalid="invalid" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="o in f.options" :key="o" :value="o">{{ o }}</SelectItem>
              </SelectContent>
            </Select>
            <PasswordInput
              v-else-if="f.secret"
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

          <FormField
            v-slot="{ id, invalid, describedby }"
            :label="target.remote ? t('backupSchedule.passphrase') : t('backupSchedule.passphraseSuggested')"
            :description="t('backupSchedule.passphraseHint')"
            :error="problems.passphrase || problems.encryption"
          >
            <PasswordInput
              :id="id"
              v-model="form.passphrase"
              :placeholder="passphraseKept ? t('common.keepSecret') : ''"
              autocomplete="new-password"
              :disabled="saving"
              :aria-invalid="invalid"
              :aria-describedby="describedby"
            />
          </FormField>
          <FormField v-if="form.passphrase" v-slot="{ id, invalid, describedby }" :label="t('backup.confirmPassphrase')" :error="form.confirm ? problems.confirm : ''">
            <PasswordInput :id="id" v-model="form.confirm" autocomplete="new-password" :disabled="saving" :aria-invalid="invalid" :aria-describedby="describedby" />
          </FormField>
          <Field v-if="saved.passphrase_set && !target.remote && !form.passphrase" orientation="horizontal">
            <Checkbox :id="clearId" v-model="form.clearPassphrase" :disabled="saving" />
            <FieldLabel :for="clearId" class="font-normal">{{ t('backupSchedule.clearPassphrase') }}</FieldLabel>
          </Field>

          <Notice v-if="error" tone="error">{{ error }}</Notice>
          <Notice v-if="runError" tone="error">{{ runError }}</Notice>
          <Notice v-if="notice" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
          <div class="flex flex-wrap justify-end gap-2">
            <Button type="button" variant="outline" :disabled="!saved.configured || saved.running || saving" @click="submitRun">
              <Spinner v-if="saved.running" data-icon="inline-start" />
              {{ t('backupSchedule.runNow') }}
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
