<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { FieldGroup, FieldSeparator } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import type { Settings } from '../api/settings'
import { errorText } from '../api/errors'
import { useSettings } from '../composables/useSettings'
import { t } from '../i18n'
import Notice from './Notice.vue'
import PanelHttpsCard from './PanelHttpsCard.vue'
import RestartPanelButton from './RestartPanelButton.vue'
import SectionCard from './SectionCard.vue'
import SettingRow from './SettingRow.vue'

const { saved, loadError, load, save } = useSettings()
void load()

// 占位文字放脚本里：模板里写在带作用域插槽内的组件上、含 // 的静态属性会让 vue-tsc 认不出插槽变量。
const PUBLIC_URL_PLACEHOLDER = 'https://panel.example.com'

// 表单的草稿：服务端的设置一到（或保存成功）就同步过来，"有改动"就是草稿与它不同；
// 保存失败时 saved 不变，所以仍是有改动，保存栏的按钮仍可点。
const draft = reactive<Settings>({ node_address: '', public_url: '', panel_path: '', proxy_protocol: false, core_binary_path: '' })
watch(
  saved,
  (s) => {
    if (s) Object.assign(draft, s)
  },
  { immediate: true },
)

const dirty = computed(() => !!saved.value && (Object.keys(draft) as (keyof Settings)[]).some((k) => draft[k] !== saved.value![k]))

const saving = ref(false)
const error = ref('')
const notice = ref('')

async function submit() {
  if (!saved.value) return
  saving.value = true
  error.value = notice.value = ''
  // 提示要在保存前比较：保存成功后 saved 就是新值了。
  const proxyChanged = draft.proxy_protocol !== saved.value.proxy_protocol
  // 与服务端的整理一致（去掉空白与前后斜杠），只多打了斜杠不算改了路径。
  const pathChanged = draft.panel_path.trim().replace(/^\/+|\/+$/g, '') !== saved.value.panel_path
  const binaryChanged = draft.core_binary_path.trim() !== saved.value.core_binary_path
  try {
    await save({ ...draft, core_binary_path: draft.core_binary_path.trim() })
    // 英文的后两句自带前导空格，所以两种语言都直接拼接。
    const hints = [t('settings.saved')]
    if (proxyChanged) hints.push(t('settings.proxyChanged'))
    if (pathChanged) hints.push(t('settings.panelPathChanged'))
    if (binaryChanged) hints.push(t('settings.binaryChanged'))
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

    <!-- 保存栏在表单里面：吸顶只在表单的范围内，滚到下面独立保存的「面板 HTTPS」时它就随表单滚走，不会让人以为它也管那张卡片。
         吸在顶栏下面（--shell-header-height 由 AppLayout 给）；这要求外壳里没有任何祖先设了 overflow。 -->
    <form v-else class="flex flex-col gap-4" @submit.prevent="submit">
      <Card class="sticky top-(--shell-header-height) z-10 flex-row flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
        <Button type="submit" :disabled="!dirty || saving">
          <Spinner v-if="saving" data-icon="inline-start" />
          {{ t('common.save') }}
        </Button>
        <span class="text-sm text-muted-foreground">{{ t('settings.saveHint') }}</span>
        <!-- 面板路径、PROXY protocol 与面板 HTTPS 都要重启面板才生效 -->
        <div class="ms-auto"><RestartPanelButton /></div>
      </Card>

      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice && !dirty" tone="success" closable @close="notice = ''">{{ notice }}</Notice>

      <SectionCard :title="t('settings.address')">
        <FieldGroup>
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.nodeAddress')" :description="t('settings.nodeAddressHint')">
            <Input :id="id" v-model="draft.node_address" placeholder="node.example.com" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
          <FieldSeparator />
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.publicUrl')" :description="t('settings.publicUrlHint')">
            <Input :id="id" v-model="draft.public_url" :placeholder="PUBLIC_URL_PLACEHOLDER" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
          <FieldSeparator />
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.panelPath')" :description="t('settings.panelPathHint')">
            <Input :id="id" v-model="draft.panel_path" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
        </FieldGroup>
      </SectionCard>

      <SectionCard :title="t('common.advanced')">
        <FieldGroup>
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.proxyProtocol')" :description="t('settings.proxyProtocolHint')">
            <Switch :id="id" v-model="draft.proxy_protocol" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
          <Notice v-if="draft.proxy_protocol" tone="warning">
            <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
            <i18n-t keypath="settings.proxyWarning" tag="span" scope="global">
              <template #key><code>panel.proxy_protocol</code></template>
            </i18n-t>
          </Notice>
          <FieldSeparator />
          <SettingRow v-slot="{ id, describedby }" :label="t('settings.coreBinary')" :description="t('settings.coreBinaryHint')">
            <Input :id="id" v-model="draft.core_binary_path" placeholder="/usr/local/bin/sing-box" :disabled="saving" :aria-describedby="describedby" />
          </SettingRow>
        </FieldGroup>
      </SectionCard>
    </form>

    <!-- 面板 HTTPS 卡片独立保存，重启面板后生效。 -->
    <PanelHttpsCard />
  </div>
</template>
