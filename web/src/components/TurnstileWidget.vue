<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useThemeMode } from '../composables/useThemeMode'
import { t } from '../i18n'
import { loadTurnstile } from '../utils/turnstileScript'
import Notice from './Notice.vue'

const props = defineProps<{ siteKey: string }>()
/** 通过验证后的一次性令牌；过期、出错或 reset 之后是空串。 */
const token = defineModel<string>({ default: '' })

const { isDark } = useThemeMode()
const host = ref<HTMLElement | null>(null)
const failed = ref(false)
let widgetId: string | undefined

async function mount() {
  failed.value = false
  token.value = ''
  try {
    const api = await loadTurnstile()
    if (!host.value) return // 等脚本时组件已经卸载
    widgetId = api.render(host.value, {
      sitekey: props.siteKey,
      theme: isDark.value ? 'dark' : 'light',
      callback: (v) => (token.value = v),
      'expired-callback': () => (token.value = ''),
      'error-callback': () => {
        token.value = ''
        failed.value = true
      },
    })
  } catch {
    failed.value = true
  }
}

function unmount() {
  if (widgetId) window.turnstile?.remove(widgetId)
  widgetId = undefined
}

/** 令牌只能校验一次：每次提交之后都要换一个新的。 */
function reset() {
  token.value = ''
  if (widgetId) window.turnstile?.reset(widgetId)
}

// 主题是渲染时定的，切换明暗要重画。
watch(isDark, () => {
  unmount()
  void mount()
})
onMounted(mount)
onBeforeUnmount(unmount)
defineExpose({ reset })
</script>

<template>
  <div class="flex flex-col gap-2">
    <Notice v-if="failed" tone="error">{{ t('turnstile.loadFailed') }}</Notice>
    <div ref="host" class="flex min-h-16 justify-center" />
  </div>
</template>
