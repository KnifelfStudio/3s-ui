<script setup lang="ts">
import { Upload, X } from '@lucide/vue'
import { computed, reactive, ref, useId } from 'vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'
import type { Restored } from '../api/backup'
import { errorText } from '../api/errors'
import BackupScheduleCard from './BackupScheduleCard.vue'
import CopyButton from './CopyButton.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import { useBackup } from '../composables/useBackup'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { importErrorText, MAX_BACKUP_BYTES, passphraseProblems, restoredPanelUrl } from '../utils/backup'
import { formatDateTime } from '../utils/time'

const { exportNow, importNow } = useBackup()

// 导出
const exp = reactive({ passphrase: '', confirm: '' })
const expProblems = computed(() => passphraseProblems(exp.passphrase, exp.confirm))
const canExport = computed(() => !expProblems.value.passphrase && !expProblems.value.confirm)
const exporting = ref(false)
const exportError = ref('')
const exportNotice = ref('')

async function submitExport() {
  exporting.value = true
  exportError.value = exportNotice.value = ''
  try {
    const name = await exportNow(exp.passphrase)
    exportNotice.value = t(exp.passphrase ? 'backup.exportedEncrypted' : 'backup.exportedPlain', { name })
  } catch (e) {
    exportError.value = errorText(e)
  } finally {
    exporting.value = false
  }
}

// 导入
const imp = reactive({ file: null as File | null, passphrase: '', confirmed: false })
const fileProblem = computed(() => (imp.file && imp.file.size > MAX_BACKUP_BYTES ? t('backup.fileTooLarge', { size: formatBytes(MAX_BACKUP_BYTES) }) : ''))
const canImport = computed(() => !!imp.file && !fileProblem.value && imp.confirmed)
const importing = ref(false)
const importError = ref('')
const restored = ref<Restored | null>(null)
const restoredUrl = computed(() => (restored.value ? restoredPanelUrl(location.origin, restored.value.panel_path) : ''))

// 隐藏的文件框只用来选文件（不自动上传）：上传由「导入并重启」发起。
const fileInput = ref<HTMLInputElement>()
function pickFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 清掉再选同一个文件也会触发 change；重选就换掉，不累加
  if (file) imp.file = file
}

async function submitImport() {
  if (!imp.file) return
  importing.value = true
  importError.value = ''
  try {
    restored.value = await importNow(imp.file, imp.passphrase)
  } catch (e) {
    importError.value = importErrorText(e)
  } finally {
    importing.value = false
  }
}

const confirmId = useId()
</script>

<template>
  <div class="flex flex-col gap-4">
    <!-- 导入成功后面板马上重启、这个会话随之失效，页面上只留下怎么回来。 -->
    <SectionCard v-if="restored" :title="t('backup.restoredTitle')">
      <div class="flex flex-col gap-3">
        <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
        <i18n-t keypath="backup.restoredText" tag="p" scope="global">
          <template #time>{{ formatDateTime(restored.created_at) }}</template>
          <template #user><strong>{{ restored.username }}</strong></template>
        </i18n-t>
        <div class="flex flex-col gap-1">
          <p class="text-sm text-muted-foreground">{{ t('backup.restoredUrl') }}</p>
          <div class="flex flex-wrap items-center gap-2">
            <a :href="restoredUrl" class="text-primary wrap-anywhere underline-offset-4 hover:underline">{{ restoredUrl }}</a>
            <CopyButton :text="restoredUrl" />
          </div>
        </div>
        <i18n-t v-if="restored.pre_restore" keypath="backup.preRestore" tag="p" scope="global" class="text-sm text-muted-foreground">
          <template #path><code class="wrap-anywhere">{{ restored.pre_restore }}</code></template>
        </i18n-t>
      </div>
    </SectionCard>

    <template v-else>
      <SectionCard :title="t('backup.export')">
        <form @submit.prevent="submitExport">
          <FieldGroup>
            <p class="text-sm text-muted-foreground">{{ t('backup.exportHelp') }}</p>
            <FormField v-slot="{ id, invalid, describedby }" :label="t('backup.passphraseOptional')" :description="t('backup.passphraseHint')" :error="expProblems.passphrase">
              <PasswordInput :id="id" v-model="exp.passphrase" autocomplete="new-password" :disabled="exporting" :aria-invalid="invalid" :aria-describedby="describedby" />
            </FormField>
            <FormField
              v-if="exp.passphrase"
              v-slot="{ id, invalid, describedby }"
              :label="t('backup.confirmPassphrase')"
              :error="exp.confirm ? expProblems.confirm : ''"
            >
              <PasswordInput :id="id" v-model="exp.confirm" autocomplete="new-password" :disabled="exporting" :aria-invalid="invalid" :aria-describedby="describedby" />
            </FormField>
            <Notice v-if="exportError" tone="error">{{ exportError }}</Notice>
            <Notice v-if="exportNotice" tone="success" closable @close="exportNotice = ''">{{ exportNotice }}</Notice>
            <div class="flex justify-end">
              <Button type="submit" :disabled="!canExport || exporting">
                <Spinner v-if="exporting" data-icon="inline-start" />
                {{ t('backup.export') }}
              </Button>
            </div>
          </FieldGroup>
        </form>
      </SectionCard>

      <SectionCard :title="t('backup.import')">
        <form @submit.prevent="submitImport">
          <FieldGroup>
            <Notice tone="warning">
              <i18n-t keypath="backup.importWarning" tag="span" scope="global">
                <template #all><strong>{{ t('backup.replaceAll') }}</strong></template>
                <template #dir><code>backups/</code></template>
              </i18n-t>
            </Notice>
            <FormField v-slot="{ id, describedby }" :label="t('backup.file')" :error="fileProblem">
              <div class="flex flex-wrap items-center gap-2">
                <input ref="fileInput" type="file" accept=".gz,.enc" hidden @change="pickFile" />
                <Button :id="id" type="button" variant="outline" :disabled="importing" :aria-describedby="describedby" @click="fileInput?.click()">
                  <Upload data-icon="inline-start" />
                  {{ t('backup.file') }}
                </Button>
                <template v-if="imp.file">
                  <span class="wrap-anywhere">{{ imp.file.name }}</span>
                  <span class="text-muted-foreground">{{ formatBytes(imp.file.size) }}</span>
                  <Button type="button" variant="ghost" size="icon-xs" :disabled="importing" :title="t('common.delete')" :aria-label="t('common.delete')" @click="imp.file = null">
                    <X />
                  </Button>
                </template>
              </div>
            </FormField>
            <FormField v-slot="{ id, describedby }" :label="t('backup.passphrase')" :description="t('backup.importPassphraseHint')">
              <PasswordInput :id="id" v-model="imp.passphrase" autocomplete="new-password" :disabled="importing" :aria-describedby="describedby" />
            </FormField>
            <Field orientation="horizontal">
              <Checkbox :id="confirmId" v-model="imp.confirmed" :disabled="importing" />
              <FieldLabel :for="confirmId" class="font-normal">{{ t('backup.understand') }}</FieldLabel>
            </Field>
            <Notice v-if="importError" tone="error">{{ importError }}</Notice>
            <div class="flex justify-end">
              <Button type="submit" variant="destructive" :disabled="!canImport || importing">
                <Spinner v-if="importing" data-icon="inline-start" />
                {{ t('backup.importSubmit') }}
              </Button>
            </div>
          </FieldGroup>
        </form>
      </SectionCard>

      <BackupScheduleCard />
    </template>
  </div>
</template>
