<script setup lang="ts">
import { Eye, EyeOff } from '@lucide/vue'
import { ref } from 'vue'
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group'
import { t } from '../i18n'

// id、aria-* 这类属性要落在 input 上（FormField 给的 id 靠它连到标签），所以不让它们落到外层的 InputGroup。
defineOptions({ inheritAttrs: false })
defineProps<{ autocomplete?: string; placeholder?: string; disabled?: boolean }>()
const model = defineModel<string>({ default: '' })

const visible = ref(false)
</script>

<template>
  <InputGroup>
    <InputGroupInput v-bind="$attrs" v-model="model" :type="visible ? 'text' : 'password'" :autocomplete="autocomplete" :placeholder="placeholder" :disabled="disabled" />
    <InputGroupAddon align="inline-end">
      <InputGroupButton size="icon-xs" :disabled="disabled" :aria-label="visible ? t('common.hidePassword') : t('common.showPassword')" @click="visible = !visible">
        <EyeOff v-if="visible" />
        <Eye v-else />
      </InputGroupButton>
    </InputGroupAddon>
  </InputGroup>
</template>
