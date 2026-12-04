<script setup lang="ts">
import { X } from '@lucide/vue'
import { computed, nextTick, ref, watch } from 'vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FieldGroup, FieldLegend, FieldSeparator, FieldSet } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { t } from '../i18n'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import SwitchField from './SwitchField.vue'
import { useTgBot } from '../composables/useTgBot'
import { addId, formFrom, parseChatId, tgbotCanSave, tgbotDirty, tgbotErrorText, tgbotProblem, tgbotStatus, type TgBotForm } from '../utils/tgbot'
import { formatDateTime } from '../utils/time'

/** 设置页的「Telegram Bot」：开关、白名单、运行状态。Token 复用「通知」里的 Telegram 通道。独立保存。 */
const { saved, loadError, load, save } = useTgBot()
// 「通知」保存了 Token 之后由设置页调用，免得这里还显示没有 Token。
defineExpose({ load })

// 表单在第一次读到、保存成功后按服务端重置。
const form = ref<TgBotForm | null>(null)
watch(saved, (s) => s && (form.value = formFrom(s)), { immediate: true })

const newId = ref('')
const parsed = computed(() => parseChatId(newId.value))
const full = computed(() => !!saved.value && !!form.value && form.value.ids.length >= saved.value.max_allowed)
function add() {
  if (!form.value || !parsed.value.id || full.value) return
  form.value.ids = addId(form.value.ids, parsed.value.id)
  newId.value = ''
}
const addInput = ref<{ $el: HTMLElement } | null>(null)
function remove(id: number, e: MouseEvent) {
  if (!form.value) return
  form.value.ids = form.value.ids.filter((x) => x !== id)
  // 被按的按钮随标签一起消失，焦点会掉到 body：键盘（click 的 detail 为 0）操作时交给添加框。
  // 鼠标、触屏不这么做：触屏上聚焦输入框会弹出软键盘。
  if (e.detail === 0) void nextTick(() => addInput.value?.$el.focus())
}

const status = computed(() => (saved.value ? tgbotStatus(saved.value) : null))
const problem = computed(() => (saved.value && form.value ? tgbotProblem(saved.value, form.value) : ''))
const canSave = computed(() => !!saved.value && !!form.value && tgbotCanSave(saved.value, form.value))
// 没有改动也能保存时（开着却没在正常轮询），保存就是重试一次。
const retry = computed(() => canSave.value && !!saved.value && !!form.value && !tgbotDirty(saved.value, form.value))

const saving = ref(false)
const error = ref('')
const notice = ref('')

async function submit() {
  if (!form.value) return
  saving.value = true
  error.value = notice.value = ''
  try {
    await save(form.value.enabled, form.value.ids)
    notice.value = form.value.enabled ? t('tgbot.savedOn') : t('tgbot.savedOff')
  } catch (e) {
    error.value = tgbotErrorText(e) // 输入保留，方便改正
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <SectionCard title="Telegram Bot">
    <template #extra>
      <StatusTag v-if="status" :tone="status.color">{{ status.label }}</StatusTag>
    </template>
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <div v-else-if="!saved || !form" class="flex flex-col gap-2">
      <Skeleton class="h-4 w-full" />
      <Skeleton class="h-4 w-2/3" />
    </div>
    <form v-else @submit.prevent="submit">
      <FieldGroup>
        <p class="text-sm text-muted-foreground">{{ t('tgbot.intro') }}</p>
        <Notice v-if="status?.detail" tone="error">{{ status.detail }}</Notice>
        <Notice v-if="!saved.token_ready" tone="info">{{ t('tgbot.needToken') }}</Notice>
        <div v-if="saved.enabled && (saved.status.last_poll_at || saved.status.last_command_at)" class="flex flex-col gap-1 text-sm text-muted-foreground">
          <div v-if="saved.status.last_poll_at">{{ t('tgbot.lastPoll', { time: formatDateTime(saved.status.last_poll_at) }) }}</div>
          <div v-if="saved.status.last_command_at">{{ t('tgbot.lastCommand', { time: formatDateTime(saved.status.last_command_at) }) }}</div>
        </div>

        <SwitchField v-model="form.enabled" :label="t('tgbot.enable')" :disabled="saving" />

        <FieldSeparator />

        <FieldSet>
          <FieldLegend>{{ t('tgbot.allowlist') }}</FieldLegend>
          <p class="text-sm text-muted-foreground">{{ t('tgbot.allowlistHelp', { max: saved.max_allowed }) }}</p>
          <div class="flex flex-wrap items-center gap-2">
            <!-- 标签 h-7、按钮 size-6：移除按钮的点按区至少 24px（WCAG 2.2），在标签里四周各留 2px -->
            <Badge v-for="id in form.ids" :key="id" variant="secondary" class="h-7 pr-0.5">
              {{ id }}
              <button
                type="button"
                class="inline-flex size-6 items-center justify-center rounded-full outline-none hover:bg-foreground/10 focus-visible:ring-3 focus-visible:ring-ring/50 disabled:pointer-events-none disabled:opacity-50"
                :disabled="saving"
                :aria-label="t('tgbot.removeId', { id })"
                :title="t('tgbot.removeId', { id })"
                @click="remove(id, $event)"
              >
                <X class="size-3" />
              </button>
            </Badge>
            <span v-if="form.ids.length === 0" class="text-sm text-muted-foreground">{{ t('tgbot.empty') }}</span>
          </div>
          <!-- 「已满」只是说明，不是错误：说明与错误互斥，输入有问题时只显示问题 -->
          <FormField
            v-slot="{ id, invalid, describedby }"
            :label="t('tgbot.addLabel')"
            :description="!parsed.error && full ? t('tgbot.full', { max: saved.max_allowed }) : undefined"
            :error="parsed.error"
            class="sm:max-w-90"
          >
            <div class="flex gap-2">
              <Input
                :id="id"
                ref="addInput"
                v-model="newId"
                inputmode="numeric"
                :disabled="saving || full"
                :aria-invalid="invalid"
                :aria-describedby="describedby"
                @keydown.enter.prevent="add"
              />
              <Button type="button" variant="outline" :disabled="saving || full || !parsed.id" @click="add">{{ t('common.add') }}</Button>
            </div>
          </FormField>
        </FieldSet>

        <Notice tone="warning">{{ t('tgbot.warning') }}</Notice>

        <FieldSet>
          <FieldLegend>{{ t('tgbot.commands') }}</FieldLegend>
          <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
          <i18n-t keypath="tgbot.commandsHelp" tag="p" scope="global" class="text-sm text-muted-foreground">
            <template #status><code>/status</code></template>
            <template #traffic><code>{{ t('tgbot.cmdTraffic') }}</code></template>
            <template #users><code>/users</code></template>
            <template #disable><code>{{ t('tgbot.cmdDisable') }}</code></template>
            <template #enable><code>{{ t('tgbot.cmdEnable') }}</code></template>
            <template #confirm><code>{{ t('tgbot.cmdConfirm') }}</code></template>
          </i18n-t>
        </FieldSet>

        <Notice v-if="problem" tone="info">{{ problem }}</Notice>
        <Notice v-if="error" tone="error">{{ error }}</Notice>
        <Notice v-if="notice" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
        <div class="flex justify-end">
          <Button type="submit" :disabled="!canSave || saving">
            <Spinner v-if="saving" data-icon="inline-start" />
            {{ retry ? t('common.retry') : t('common.save') }}
          </Button>
        </div>
      </FieldGroup>
    </form>
  </SectionCard>
</template>
