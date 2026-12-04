<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { useHealth } from '../composables/useHealth'
import { t } from '../i18n'
import { problems } from '../utils/health'
import Notice from './Notice.vue'

// 总览只在有入站端口出问题时才出现；细节与外部验证的方法在入站页。
const { report } = useHealth()
const bad = computed(() => problems(report.value))
const router = useRouter()
</script>

<template>
  <Notice v-if="bad.length" tone="error">
    {{ t('healthAlert.text', { names: bad.map((i) => i.name).join(t('common.listSep')) }) }}
    <template #action>
      <Button type="button" variant="outline" size="xs" @click="router.push({ name: 'inbounds' })">{{ t('healthAlert.view') }}</Button>
    </template>
  </Notice>
</template>
