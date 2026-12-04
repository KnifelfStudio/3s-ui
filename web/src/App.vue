<script setup lang="ts">
import { Toaster } from '@/components/ui/sonner'
import { TooltipProvider } from '@/components/ui/tooltip'
import { useThemeMode } from './composables/useThemeMode'
import { t } from './i18n'

// vue-sonner 缺省是亮色、不看 <html> 上的 dark 类，所以主题要显式传。
const { isDark } = useThemeMode()
</script>

<template>
  <TooltipProvider>
    <router-view />
  </TooltipProvider>
  <!-- 所有 toast 的缺省在这里定：8 秒后消失（缺省 4 秒读不完结果说明）、带关闭钮；调用处直接 toast.success(text)，不再各传一份选项。
       关闭钮与通知区域的读屏名称是 vue-sonner 写死的英文，这里经 t() 传入。toastOptions 整个替换 ui/sonner 里缺省的那份，所以圆角类要照抄。 -->
  <Toaster :theme="isDark ? 'dark' : 'light'" :duration="8000" close-button :container-aria-label="t('ui.notifications')" :toast-options="{ closeButtonAriaLabel: t('ui.close'), classes: { toast: 'rounded-2xl' } }" />
</template>
