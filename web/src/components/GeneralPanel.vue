<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { FieldGroup, FieldSeparator } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import type { SettingsInput } from '../api/settings'
import { errorText } from '../api/errors'
import { basePath } from '../base'
import { useSettings } from '../composables/useSettings'
import { t } from '../i18n'
import { httpsStatus, panelUrl, validPort } from '../utils/panelHttps'
import CopyButton from './CopyButton.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import RestartPanelButton from './RestartPanelButton.vue'
import SectionCard from './SectionCard.vue'
import SettingRow from './SettingRow.vue'
import StatusTag from './StatusTag.vue'

const { saved, loadError, load, save } = useSettings()
void load()

// 占位文字放脚本里：模板里写在带作用域插槽内的组件上、含 // 的静态属性会让 vue-tsc 认不出插槽变量。
const DOMAIN_PLACEHOLDER = 'panel.example.com'

// 表单的草稿：服务端的设置一到（或保存成功）就同步过来，"有改动"就是草稿与它不同；
// 保存失败时 saved 不变，所以仍是有改动，保存栏的按钮仍可点。端口输入框可以清空，所以草稿里它可以是 null。
type Draft = Omit<SettingsInput, 'port'> & { port: number | null }
const draft = reactive<Draft>({ node_address: '', domain: '', port: null, panel_path: '' })
const FIELDS = ['node_address', 'domain', 'port', 'panel_path'] as const
watch(
  saved,
  (s) => {
    if (s) Object.assign(draft, { node_address: s.node_address, domain: s.domain, port: s.port, panel_path: s.panel_path })
  },
  { immediate: true },
)

const dirty = computed(() => !!saved.value && FIELDS.some((k) => draft[k] !== saved.value![k]))
const canSave = computed(() => dirty.value && validPort(draft.port))

const status = computed(() => (saved.value ? httpsStatus(saved.value.https) : null))
// 访问地址按已保存的基础域名与这次启动在用的端口算：证书是现找的，所以只有 HTTPS 真在用时才写 https。
const url = computed(() => (saved.value?.domain ? panelUrl(saved.value.domain, saved.value.active_port, basePath, saved.value.https.state === 'on') : ''))

const saving = ref(false)
const error = ref('')
const notice = ref('')

async function submit() {
  if (!saved.value || !validPort(draft.port)) return
  saving.value = true
  error.value = notice.value = ''
  // 提示要在保存前比较：保存成功后 saved 就是新值了。
  const portChanged = !saved.value.port_locked && draft.port !== saved.value.active_port
  // 与服务端的整理一致（去掉空白与前后斜杠），只多打了斜杠不算改了路径。
  const pathChanged = draft.panel_path.trim().replace(/^\/+|\/+$/g, '') !== saved.value.panel_path
  try {
    await save({ node_address: draft.node_address, domain: draft.domain, port: draft.port, panel_path: draft.panel_path })
    // 英文的后两句自带前导空格，所以两种语言都直接拼接。
    const hints = [t('settings.saved')]
    if (portChanged) hints.push(t('settings.portChanged'))
    if (pathChanged) hints.push(t('settings.panelPathChanged'))
    notice.value = hints.join('')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <div v-else-if="!saved" class="flex flex-col gap-3">
      <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
    </div>

    <!-- 吸在顶栏下面（--shell-header-height 由 AppLayout 给）；这要求外壳里没有任何祖先设了 overflow。 -->
    <form v-else class="flex flex-col gap-4" @submit.prevent="submit">
      <Card class="sticky top-(--shell-header-height) z-10 flex-row flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
        <Button type="submit" :disabled="!canSave || saving">
          <Spinner v-if="saving" data-icon="inline-start" />
          {{ t('common.save') }}
        </Button>
        <span class="text-sm text-muted-foreground">{{ t('settings.saveHint') }}</span>
        <!-- 面板端口与面板路径要重启面板才生效 -->
        <div class="ms-auto"><RestartPanelButton :variant="saved.restart_required ? 'default' : 'outline'" /></div>
      </Card>

      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice && !dirty" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
      <Notice v-else-if="saved.restart_required && !dirty" tone="warning">{{ t('settings.pending') }}</Notice>

      <SectionCard :title="t('settings.address')">
        <template #extra>
          <StatusTag v-if="status" :tone="status.color">{{ status.label }}</StatusTag>
        </template>
        <FieldGroup>
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.nodeAddress')" :description="t('settings.nodeAddressHint')">
            <Input :id="id" v-model="draft.node_address" placeholder="node.example.com" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
          <FieldSeparator />
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.domain')" :description="t('settings.domainHint')">
            <Input :id="id" v-model="draft.domain" :placeholder="DOMAIN_PLACEHOLDER" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
          <FieldSeparator />
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.port')" :description="saved.port_locked ? t('settings.portLockedHint') : t('settings.portHint')">
            <NumberInput :id="id" v-model="draft.port" :min="1" :max="65535" placeholder="9527" :disabled="saving || saved.port_locked" :aria-describedby="describedby" />
          </SettingRow>
          <FieldSeparator />
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.panelPath')" :description="t('settings.panelPathHint')">
            <Input :id="id" v-model="draft.panel_path" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
        </FieldGroup>

        <!-- 面板 HTTPS 不再有单独的开关与端口：同一个面板端口上有证书就能用 HTTPS，证书按基础域名从证书页里找。 -->
        <div class="mt-4 flex flex-col gap-3">
          <div v-if="url" class="flex flex-col gap-1 text-sm">
            <div class="text-muted-foreground">{{ t('settings.url') }}</div>
            <div class="flex items-center gap-2">
              <code class="wrap-anywhere">{{ url }}</code>
              <CopyButton :text="url" />
            </div>
          </div>
          <Notice v-if="status?.detail" :tone="saved.https.state === 'error' ? 'error' : 'warning'">{{ status.detail }}</Notice>
          <Notice v-else-if="saved.https.state === 'no_cert'" tone="info">
            <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
            <i18n-t keypath="settings.https.noCert" tag="span" scope="global">
              <template #domain><code>{{ saved.domain }}</code></template>
              <template #link><router-link :to="{ name: 'certs' }" class="underline underline-offset-4">{{ t('inbounds.certsPage') }}</router-link></template>
            </i18n-t>
          </Notice>
          <Notice v-else-if="saved.https.state === 'on'" tone="info">{{ t('settings.https.onHint', { domain: saved.https.cert_domain }) }}</Notice>
          <Notice v-else-if="saved.https.state === 'off'" tone="info">{{ t('settings.https.offHint') }}</Notice>
        </div>
      </SectionCard>
    </form>
  </div>
</template>
