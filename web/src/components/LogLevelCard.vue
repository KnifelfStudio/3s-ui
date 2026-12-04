<script setup lang="ts">
import { ref } from 'vue'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'
import type { LogLevel } from '../api/logs'
import { useLogSettings } from '../composables/useLogSettings'
import { t } from '../i18n'
import { LEVEL_LABELS } from '../utils/logs'

const { settings, error, saving, save } = useLogSettings()

const notice = ref('')
/** 等待确认的核心级别；确认之前下拉框仍显示已保存的值。关闭对话框时不清它，淡出期间正文不会先变空。 */
const pendingCore = ref<LogLevel | null>(null)
const confirmOpen = ref(false)

async function setPanel(v: unknown) {
  const level = v as LogLevel
  if (!settings.value || level === settings.value.panel_level) return
  notice.value = ''
  if (await save(level, settings.value.core_level)) notice.value = t('logs.panelChanged', { level: LEVEL_LABELS[level] })
}

function askCore(v: unknown) {
  const level = v as LogLevel
  if (!settings.value || level === settings.value.core_level) return
  pendingCore.value = level
  confirmOpen.value = true
}

async function confirmCore() {
  const level = pendingCore.value
  if (!settings.value || !level) return
  notice.value = ''
  if (await save(settings.value.panel_level, level)) notice.value = t('logs.coreChanged', { level: LEVEL_LABELS[level] })
  confirmOpen.value = false
}

// 取消、Esc 都走这里；请求在途时不关，免得用户以为已经取消、其实重启仍在继续。
function onOpenChange(open: boolean) {
  if (!open && !saving.value) confirmOpen.value = false
}
</script>

<template>
  <SectionCard :title="t('logs.levelTitle')">
    <div class="flex flex-col gap-4">
      <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
      <i18n-t keypath="logs.levelHelp" tag="p" scope="global" class="text-sm text-muted-foreground">
        <template #produced><strong>{{ t('logs.produced') }}</strong></template>
      </i18n-t>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
      <div v-if="settings" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <FormField v-slot="{ id, describedby }" :label="t('logs.panelLevel')" :description="t('logs.panelLevelHint')">
          <Select :model-value="settings.panel_level" :disabled="saving" @update:model-value="setPanel">
            <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem v-for="l in settings.panel_levels" :key="l" :value="l">{{ LEVEL_LABELS[l] }}</SelectItem>
            </SelectContent>
          </Select>
        </FormField>
        <FormField v-slot="{ id, describedby }" :label="t('logs.coreLevel')" :description="t('logs.coreLevelHint')">
          <Select :model-value="settings.core_level" :disabled="saving" @update:model-value="askCore">
            <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem v-for="l in settings.core_levels" :key="l" :value="l">{{ LEVEL_LABELS[l] }}</SelectItem>
            </SelectContent>
          </Select>
        </FormField>
      </div>
    </div>
  </SectionCard>

  <AlertDialog :open="confirmOpen" @update:open="onOpenChange">
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{{ t('logs.restartTitle') }}</AlertDialogTitle>
        <AlertDialogDescription>
          <i18n-t keypath="logs.restartText" tag="span" scope="global">
            <template #level>{{ pendingCore && LEVEL_LABELS[pendingCore] }}</template>
            <template #restart><strong>{{ t('logs.restartCore') }}</strong></template>
          </i18n-t>
        </AlertDialogDescription>
      </AlertDialogHeader>
      <AlertDialogFooter>
        <AlertDialogCancel :disabled="saving">{{ t('common.cancel') }}</AlertDialogCancel>
        <!-- 不用 AlertDialogAction：它一点就关，而这里要等保存结束再关。 -->
        <Button :disabled="saving" @click="confirmCore">
          <Spinner v-if="saving" data-icon="inline-start" />
          {{ t('logs.restartSubmit') }}
        </Button>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
