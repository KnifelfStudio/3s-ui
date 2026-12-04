<script setup lang="ts">
// DNS 设置：兜底服务器、解析策略，以及收进"高级"的接管客户端查询与 FakeIP。保存会让核心重启，失败把原因留在对话框里，成功才关。
import { ChevronDown } from '@lucide/vue'
import { computed, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import type { DnsSettings, DnsSettingsView } from '../api/dns'
import { t } from '../i18n'
import { dnsSettingsErrorText, settingsDirty, strategyLabel } from '../utils/dns'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import OptionalSelect from './OptionalSelect.vue'
import SwitchField from './SwitchField.vue'

const props = defineProps<{
  modelValue: boolean
  /** 服务端现在的设置，加上可选的服务器与策略。 */
  settings: DnsSettingsView
  submit: (settings: DnsSettings) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const copy = (s: DnsSettings): DnsSettings => ({ final: s.final, strategy: s.strategy, hijack_dns: s.hijack_dns, fakeip: { ...s.fakeip } })
const form = ref<DnsSettings>(copy(props.settings))
const busy = ref(false)
const error = ref('')
const formId = useId()

// 每次打开都从服务端现在的值开始。
watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    form.value = copy(props.settings)
    error.value = ''
  },
)
// FakeIP 只有接管客户端 DNS 时才起作用，关掉接管就一并关掉。
watch(
  () => form.value.hijack_dns,
  (on) => {
    if (!on) form.value.fakeip.enabled = false
  },
)

// fakeip 是内置的、不能当兜底（sing-box 拒绝）。
const finalItems = computed(() => props.settings.servers.filter((s) => s !== 'fakeip'))
// 缺省策略（空）是"不指定"一项，其余是服务端给的策略
const strategyItems = computed(() => props.settings.strategies.map((s) => ({ label: strategyLabel(s), value: s })))
const dirty = computed(() => settingsDirty(form.value, props.settings))

async function save() {
  busy.value = true
  error.value = ''
  try {
    await props.submit(form.value)
    emit('update:modelValue', false)
  } catch (e) {
    error.value = dnsSettingsErrorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog :model-value="modelValue" :title="t('dns.settings')" :description="t('dns.settingsHelp')" :busy="busy" @update:model-value="emit('update:modelValue', $event)">
    <form :id="formId" @submit.prevent="save">
      <FieldGroup>
        <Notice v-if="error" tone="error">{{ error }}</Notice>

        <FormField v-slot="{ id, describedby }" :label="t('dns.final')" :description="t('dns.finalHint')">
          <!-- 兜底服务器没有"不选"：读到的值是空时触发器显示占位，而不是一片空白 -->
          <Select :model-value="form.final || undefined" :disabled="busy" @update:model-value="form.final = String($event)">
            <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby">
              <SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('routing.form.pick')" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem v-for="s in finalItems" :key="s" :value="s">{{ s }}</SelectItem>
            </SelectContent>
          </Select>
        </FormField>

        <FormField v-slot="{ id, describedby }" :label="t('dns.strategy')" :description="t('dns.strategyHint')">
          <OptionalSelect :id="id" v-model="form.strategy" :items="strategyItems" :empty-label="strategyLabel('')" :disabled="busy" :aria-describedby="describedby" />
        </FormField>

        <Collapsible>
          <!-- -ml-2.5 抵掉按钮自己的左内边距，「高级」二字与上面的表单项左对齐 -->
          <CollapsibleTrigger as-child>
            <Button type="button" variant="ghost" size="sm" class="-ml-2.5">
              {{ t('common.advanced') }}
              <ChevronDown data-icon="inline-end" class="transition-transform group-aria-expanded/button:rotate-180" />
            </Button>
          </CollapsibleTrigger>
          <CollapsibleContent>
            <FieldGroup class="pt-4">
              <SwitchField v-model="form.hijack_dns" :label="t('dns.hijack')" :description="t('dns.hijackHint')" :disabled="busy" />
              <SwitchField v-model="form.fakeip.enabled" label="FakeIP" :description="t('dns.fakeipHint')" :disabled="busy || !form.hijack_dns" />
              <template v-if="form.fakeip.enabled">
                <FormField v-slot="{ id, describedby }" :label="t('dns.v4Range')" :description="t('dns.defaultValue', { value: '198.18.0.0/15' })">
                  <Input :id="id" v-model="form.fakeip.inet4_range" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
                </FormField>
                <FormField v-slot="{ id, describedby }" :label="t('dns.v6Range')" :description="t('dns.defaultValue', { value: 'fc00::/18' })">
                  <Input :id="id" v-model="form.fakeip.inet6_range" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
                </FormField>
              </template>
            </FieldGroup>
          </CollapsibleContent>
        </Collapsible>
      </FieldGroup>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!dirty || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ t('common.save') }}
      </Button>
    </template>
  </FormDialog>
</template>
