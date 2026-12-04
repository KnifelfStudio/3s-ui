<script setup lang="ts">
import * as api from '../api/subscriptionCustom'
import { t } from '../i18n'
import SavedTextCard from './SavedTextCard.vue'

// 设置页「订阅模板」标签：自定义规则与两种格式的模板，三张卡片各自保存。
const templates: { format: api.TemplateFormat; key: 'singBox' | 'clash'; placeholder: string }[] = [
  { format: 'clash', key: 'clash', placeholder: 'mixed-port: 7891\nallow-lan: true\nrules:\n  - DOMAIN-SUFFIX,example.com,DIRECT' },
  {
    format: 'sing-box',
    key: 'singBox',
    placeholder: '{\n  "log": { "level": "warn" },\n  "inbounds": [\n    { "type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 2080 }\n  ]\n}',
  },
]
</script>

<template>
  <div class="flex flex-col gap-4">
    <SavedTextCard
      :title="t('subscriptionCustom.rules.title')"
      :intro="[t('subscriptionCustom.rules.intro'), t('subscriptionCustom.rules.syntax')]"
      :label="t('subscriptionCustom.rules.label')"
      :placeholder="'# DOMAIN-SUFFIX,example.com,DIRECT\n# DOMAIN-KEYWORD,ads,REJECT\n# IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n# PROCESS-NAME,Telegram Desktop,PROXY'"
      :saved="t('subscriptionCustom.saved')"
      :load="async () => (await api.getCustomRules()).rules"
      :save="async (text) => (await api.setCustomRules(text)).rules"
    />
    <SavedTextCard
      v-for="x in templates"
      :key="x.format"
      :title="t(`subscriptionCustom.${x.key}.title`)"
      :intro="[t(`subscriptionCustom.${x.key}.intro`), t('subscriptionCustom.merge')]"
      :label="t(`subscriptionCustom.${x.key}.label`)"
      :placeholder="x.placeholder"
      :saved="t('subscriptionCustom.saved')"
      :load="async () => (await api.getTemplate(x.format)).template"
      :save="async (text) => (await api.setTemplate(x.format, text)).template"
    />
  </div>
</template>
