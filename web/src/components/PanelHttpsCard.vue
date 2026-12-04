<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { basePath } from '../base'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import CopyButton from './CopyButton.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import RestartPanelButton from './RestartPanelButton.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import { useCerts } from '../composables/useCerts'
import { usePanelHttps } from '../composables/usePanelHttps'
import { bindableCerts, expiryText, statusChip } from '../utils/certs'
import { panelHttpsCanSave, panelHttpsStatus, panelHttpsUrl, viaPanelHttps } from '../utils/panelHttps'

const { saved, loadError, load, save } = usePanelHttps()
void load()
const { certs, loadError: certsError } = useCerts()

// 草稿：证书 0 表示关闭；服务端的设置一到（或保存成功）就同步过来。
const certId = ref(0)
const port = ref<number | null>(null)
watch(
  saved,
  (s) => {
    if (!s) return
    certId.value = s.cert_id
    port.value = s.port
  },
  { immediate: true },
)

const certItems = computed(() => [
  { label: t('panelHttps.off'), value: 0, subtitle: '' },
  ...bindableCerts(certs.value, saved.value?.cert_id ?? null).map((c) => ({
    label: c.domain,
    value: c.id,
    subtitle: c.status === 'issued' ? t('panelHttps.expires', { time: expiryText(c.not_after) }) : statusChip(c.status).label,
  })),
])
const hasIssued = computed(() => certs.value.some((c) => c.status === 'issued'))
const selected = computed(() => certs.value.find((c) => c.id === certId.value))
const url = computed(() => (selected.value && port.value ? panelHttpsUrl(selected.value.domain, port.value, basePath) : null))
const status = computed(() => (saved.value ? panelHttpsStatus(saved.value) : null))
// 正经由面板的 HTTPS 端口访问时关掉它，重启后这个地址就没了（页面会转到 HTTP），要事先说清楚。
const viaThisHttps = computed(() => !!saved.value && viaPanelHttps(saved.value, location))

const canSave = computed(() => !!saved.value && panelHttpsCanSave(saved.value, certId.value, port.value))

const saving = ref(false)
const error = ref('')
const notice = ref('')

async function submit() {
  saving.value = true
  error.value = notice.value = ''
  try {
    await save(certId.value, certId.value === 0 ? (saved.value?.port ?? 443) : port.value!)
    notice.value = t('panelHttps.saved')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <SectionCard :title="t('panelHttps.title')">
    <template #extra>
      <StatusTag v-if="status" :tone="status.color">{{ status.label }}</StatusTag>
    </template>
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <div v-else-if="!saved" class="flex flex-col gap-3">
      <Skeleton v-for="i in 2" :key="i" class="h-5 w-full" />
    </div>
    <form v-else class="flex flex-col gap-4" @submit.prevent="submit">
      <p class="text-sm text-muted-foreground">{{ t('panelHttps.intro') }}</p>
      <Notice v-if="status?.detail" :tone="saved.state === 'error' ? 'error' : 'warning'">{{ status.detail }}</Notice>
      <FormField v-slot="{ id, describedby }" :label="t('panelHttps.cert')" :description="t('panelHttps.certHint')">
        <!-- 证书 id 是数字，reka 的 Select 只收字符串：进出各转一次；0 是「关闭」这一项，不是空值 -->
        <Select :model-value="String(certId)" :disabled="saving" @update:model-value="certId = Number($event)">
          <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem v-for="c in certItems" :key="c.value" :value="String(c.value)">
              {{ c.label }}<span v-if="c.subtitle" class="text-muted-foreground"> · {{ c.subtitle }}</span>
            </SelectItem>
          </SelectContent>
        </Select>
      </FormField>
      <FormField v-if="certId !== 0" v-slot="{ id, describedby }" :label="t('panelHttps.port')" :description="t('panelHttps.portHint')">
        <NumberInput :id="id" v-model="port" :min="1" :max="65535" placeholder="443" :disabled="saving" :aria-describedby="describedby" />
      </FormField>
      <Notice v-if="certsError" tone="error">{{ certsError }}</Notice>
      <Notice v-else-if="!hasIssued" tone="info">
        <i18n-t keypath="panelHttps.noCerts" tag="span" scope="global">
          <template #link><router-link :to="{ name: 'certs' }" class="underline underline-offset-4">{{ t('inbounds.certsPage') }}</router-link></template>
        </i18n-t>
      </Notice>
      <div v-if="url" class="flex flex-col gap-1 text-sm">
        <div class="text-muted-foreground">{{ t('panelHttps.url') }}</div>
        <div class="flex items-center gap-2">
          <code class="wrap-anywhere">{{ url.url }}</code>
          <CopyButton v-if="url.exact" :text="url.url" />
        </div>
        <div class="text-muted-foreground">
          <template v-if="!url.exact">{{ t('panelHttps.wildcard') }}</template>
          {{ t('panelHttps.forward') }}
        </div>
      </div>
      <Notice v-if="viaThisHttps && certId === 0" tone="warning">{{ t('panelHttps.viaThis') }}</Notice>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice && !canSave" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
      <Notice v-else-if="saved.restart_required" tone="warning">{{ t('panelHttps.pending') }}</Notice>
      <div class="flex flex-wrap justify-end gap-2">
        <!-- 等着重启生效时它是主要的操作 -->
        <RestartPanelButton :variant="saved.restart_required ? 'default' : 'outline'" />
        <Button type="submit" :variant="saved.restart_required ? 'outline' : 'default'" :disabled="!canSave || saving">
          <Spinner v-if="saving" data-icon="inline-start" />
          {{ t('common.save') }}
        </Button>
      </div>
    </form>
  </SectionCard>
</template>
