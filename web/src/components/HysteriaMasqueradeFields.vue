<script setup lang="ts">
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { t } from '../i18n'
import { MASQUERADE_TYPES, masqueradeTypeLabel, type Draft } from '../utils/inbounds'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import OptionalSelect from './OptionalSelect.vue'
import SwitchField from './SwitchField.vue'

// Hysteria2 对认证失败的请求（浏览器、扫描器）怎么应答，让这个端口看起来像个普通的 HTTP/3 网站。
// 三种类型各用各的字段：反向代理、文件服务、固定应答；不选就是核心的缺省（404）。
defineProps<{ busy: boolean }>()
const draft = defineModel<Draft>({ required: true })

const typeItems = MASQUERADE_TYPES.map((m) => ({ label: masqueradeTypeLabel(m), value: m }))

// 模板里写字面量 "https://…" 会让 vue-tsc 把同一行后面的插槽作用域变量当成未定义（把 // 当成了注释），所以放在脚本里。
const URL_PLACEHOLDER = 'https://example.com'
</script>

<template>
  <FormField v-slot="{ id, describedby }" :label="t('inbounds.masquerade')" :description="t('inbounds.masqueradeHint')">
    <OptionalSelect :id="id" v-model="draft.masqueradeType" :items="typeItems" :empty-label="t('inbounds.masqueradeTypes.none')" :disabled="busy" :aria-describedby="describedby" />
  </FormField>

  <template v-if="draft.masqueradeType === 'proxy'">
    <FormField v-slot="{ id, describedby }" :label="t('inbounds.masqueradeUrl')" :description="t('inbounds.masqueradeUrlHint')">
      <Input :id="id" v-model="draft.masqueradeUrl" :placeholder="URL_PLACEHOLDER" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
    </FormField>
    <SwitchField v-model="draft.masqueradeRewriteHost" :label="t('inbounds.masqueradeRewriteHost')" :description="t('inbounds.masqueradeRewriteHostHint')" :disabled="busy" />
  </template>

  <template v-else-if="draft.masqueradeType === 'file'">
    <FormField v-slot="{ id }" :label="t('inbounds.masqueradeDirectory')">
      <Input :id="id" v-model="draft.masqueradeDirectory" placeholder="/var/www/html" autocomplete="off" :disabled="busy" />
    </FormField>
    <Notice tone="warning">{{ t('inbounds.masqueradeDirectoryWarn') }}</Notice>
  </template>

  <template v-else-if="draft.masqueradeType === 'string'">
    <FormField v-slot="{ id }" :label="t('inbounds.masqueradeStatus')">
      <NumberInput :id="id" v-model="draft.masqueradeStatus" :min="100" :max="599" placeholder="200" :disabled="busy" />
    </FormField>
    <FormField v-slot="{ id, describedby }" :label="t('inbounds.masqueradeHeaders')" :description="t('inbounds.masqueradeHeadersHint')">
      <Textarea :id="id" v-model="draft.masqueradeHeaders" class="max-h-40 min-h-14" placeholder="Content-Type: text/html" :disabled="busy" :aria-describedby="describedby" />
    </FormField>
    <FormField v-slot="{ id }" :label="t('inbounds.masqueradeContent')">
      <Textarea :id="id" v-model="draft.masqueradeContent" class="max-h-60 min-h-20" maxlength="8192" :disabled="busy" />
    </FormField>
  </template>
</template>
