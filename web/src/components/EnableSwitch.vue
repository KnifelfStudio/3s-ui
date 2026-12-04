<script setup lang="ts">
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { t } from '../i18n'

/** 列表里启用/停用的开关：转圈表示请求在途，失败时由页面刷新列表，开关回到服务端的真实状态。 */
defineProps<{
  name: string
  enabled: boolean
  loading: boolean
  disabled: boolean
}>()
defineEmits<{ toggle: [enabled: boolean] }>()
</script>

<template>
  <!-- 受控：点击只发出 toggle，开关的状态始终是 enabled 说了算。 -->
  <Switch
    size="sm"
    :model-value="enabled"
    :disabled="disabled || loading"
    :aria-busy="loading"
    :aria-label="t('inbounds.toggle', { action: enabled ? t('inbounds.disable') : t('inbounds.enable'), name })"
    @update:model-value="$emit('toggle', $event)"
  >
    <!-- 滑块在亮暗两种底上都是浅或深色，只有中性灰的小圈两边都看得清 -->
    <template v-if="loading" #thumb><Spinner class="size-full text-muted-foreground" /></template>
  </Switch>
</template>
