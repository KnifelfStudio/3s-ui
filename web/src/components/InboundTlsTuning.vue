<script setup lang="ts">
import { computed } from 'vue'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { TlsTuning } from '../api/inbounds'
import { t } from '../i18n'
import { TLS_ALPNS, TLS_CIPHER_SUITES, TLS_VERSIONS, type Draft } from '../utils/inbounds'
import FormField from './FormField.vue'
import OptionalSelect from './OptionalSelect.vue'

// 证书 TLS 的调节项（3x-ui 的 TLS 设置页）：SNI、ALPN、版本范围、密码套件。
// 这种协议调不了的项（tuning 里为假）不显示，服务端也会清掉；全空就是 sing-box 的缺省，不用管。
const props = defineProps<{ tuning: TlsTuning; busy: boolean }>()
const draft = defineModel<Draft>({ required: true })

const versionItems = TLS_VERSIONS.map((v) => ({ label: `TLS ${v}`, value: v }))
// 最低版本是 1.3 时套件不起作用（1.3 的套件不可配置），不再给选。
const showSuites = computed(() => props.tuning.versions && draft.value.minVersion !== '1.3')
</script>

<template>
  <FormField v-if="tuning.sni" v-slot="{ id, describedby }" :label="t('inbounds.sni')" :description="t('inbounds.sniHint')">
    <Input :id="id" v-model="draft.tlsServerName" :placeholder="t('inbounds.sniAuto')" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
  </FormField>

  <!-- 多选：空数组就是缺省，触发器上显示占位（已选的按顺序列出，选项里再点一次取消） -->
  <FormField v-if="tuning.alpn" v-slot="{ id, describedby }" :label="t('inbounds.alpn')" :description="t('inbounds.alpnHint')">
    <Select multiple :model-value="draft.alpn" :disabled="busy" @update:model-value="draft.alpn = $event as string[]">
      <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('inbounds.alpnDefault')" /></SelectTrigger>
      <SelectContent>
        <SelectItem v-for="a in TLS_ALPNS" :key="a" :value="a">{{ a }}</SelectItem>
      </SelectContent>
    </Select>
  </FormField>

  <template v-if="tuning.versions">
    <FormField v-slot="{ id }" :label="t('inbounds.minVersion')">
      <OptionalSelect :id="id" v-model="draft.minVersion" :items="versionItems" :empty-label="t('inbounds.versionDefault', { v: '1.2' })" :disabled="busy" />
    </FormField>
    <FormField v-slot="{ id, describedby }" :label="t('inbounds.maxVersion')" :description="draft.protocol === 'vless' ? t('inbounds.maxVersionVisionHint') : undefined">
      <OptionalSelect :id="id" v-model="draft.maxVersion" :items="versionItems" :empty-label="t('inbounds.versionDefault', { v: '1.3' })" :disabled="busy" :aria-describedby="describedby" />
    </FormField>
    <FormField v-if="showSuites" v-slot="{ id, describedby }" :label="t('inbounds.cipherSuites')" :description="t('inbounds.cipherSuitesHint')">
      <Select multiple :model-value="draft.cipherSuites" :disabled="busy" @update:model-value="draft.cipherSuites = $event as string[]">
        <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('inbounds.cipherSuitesDefault')" /></SelectTrigger>
        <SelectContent>
          <SelectItem v-for="c in TLS_CIPHER_SUITES" :key="c" :value="c">{{ c }}</SelectItem>
        </SelectContent>
      </Select>
    </FormField>
  </template>
</template>
