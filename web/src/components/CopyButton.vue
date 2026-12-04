<script setup lang="ts">
import { Check, CircleAlert, Copy } from '@lucide/vue'
import { computed, onScopeDispose, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { t } from '../i18n'
import { copyText } from '../utils/clipboard'

const props = defineProps<{ text: string }>()

const state = ref<'idle' | 'done' | 'failed'>('idle')
let timer: ReturnType<typeof setTimeout> | undefined

/** 非安全上下文的兜底见 copyText；仍失败时提示用户手动选择文字。 */
async function copy(e: MouseEvent) {
  try {
    await copyText(props.text, e.currentTarget as Element)
    state.value = 'done'
  } catch {
    state.value = 'failed'
  }
  clearTimeout(timer)
  timer = setTimeout(() => (state.value = 'idle'), 2000)
}
onScopeDispose(() => clearTimeout(timer))

const icon = computed(() => ({ idle: Copy, done: Check, failed: CircleAlert })[state.value])
const label = computed(() => t({ idle: 'common.copy', done: 'common.copied', failed: 'common.copyFailed' }[state.value]))
</script>

<template>
  <Button type="button" :variant="state === 'failed' ? 'destructive' : 'outline'" size="sm" @click="copy">
    <component :is="icon" data-icon="inline-start" />
    {{ label }}
  </Button>
</template>
