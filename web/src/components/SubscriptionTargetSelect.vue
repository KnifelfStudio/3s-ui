<script setup lang="ts">
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { RuleTarget } from '../api/subscriptionRules'
import { t } from '../i18n'

/** 订阅分流规则命中之后的去向：代理、直连、拒绝。规则行与兜底行共用。 */
defineProps<{ modelValue: RuleTarget; disabled: boolean; name: string }>()
defineEmits<{ 'update:modelValue': [target: RuleTarget] }>()
const targets: RuleTarget[] = ['direct', 'proxy', 'reject']
</script>

<template>
  <Select :model-value="modelValue" :disabled="disabled" @update:model-value="$emit('update:modelValue', $event as RuleTarget)">
    <SelectTrigger size="sm" class="w-24" :aria-label="t('subscriptionRules.targetOf', { name })">
      <SelectValue />
    </SelectTrigger>
    <SelectContent>
      <SelectItem v-for="x in targets" :key="x" :value="x">{{ t(`subscriptionRules.target.${x}`) }}</SelectItem>
    </SelectContent>
  </Select>
</template>
