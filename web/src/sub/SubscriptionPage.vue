<script setup lang="ts">
// 订阅详情页：订阅者用浏览器打开自己的订阅地址时看到的（后端 httpapi.serveSubscriptionPage 注入数据）。
// 只有订阅者本来就拿得到的东西：用量与到期（订阅响应头里也有）、他手里的订阅地址。不放节点凭据。
import { computed, ref, watchEffect } from 'vue'
import { Progress } from '@/components/ui/progress'
import { Toaster } from '@/components/ui/sonner'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { TooltipProvider } from '@/components/ui/tooltip'
import LocaleMenu from '../components/LocaleMenu.vue'
import QrPanel from '../components/QrPanel.vue'
import SectionCard from '../components/SectionCard.vue'
import StatusTag from '../components/StatusTag.vue'
import ThemeToggle from '../components/ThemeToggle.vue'
import { useThemeMode } from '../composables/useThemeMode'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { formatUrl, SUBSCRIPTION_FORMATS } from '../utils/subscription'
import { usageBar } from '../utils/userList'
import { expiryText, resetText, stateTag, usageText } from '../utils/users'
import type { SubPageData } from './data'

const props = defineProps<{ data: SubPageData | null; url: string }>()

// vue-sonner 缺省是亮色、不看 <html> 上的 dark 类，主题要显式传（同 App.vue）。
const { isDark } = useThemeMode()

/** 格式选项与后台分享弹窗一致：自动识别（页面自己的地址，客户端按 UA 拿到对的格式）加每种格式的显式地址。 */
const formats = computed(() => [{ value: 'auto', label: t('share.auto') }, ...SUBSCRIPTION_FORMATS])
const format = ref('auto')
const formatName = computed(() => formats.value.find((f) => f.value === format.value)?.label ?? '')
const shownUrl = computed(() => (format.value === 'auto' ? props.url : formatUrl(props.url, format.value)))

// 单选再点一次已选中的会得到空值，忽略它（订阅地址总得有一种格式）。
function pick(v: unknown) {
  if (typeof v === 'string' && v) format.value = v
}

// 标签页标题是用户名（没有数据时是"不可用"）。sub.html 里的静态标题留空：写面板的名字等于告诉每个订阅者这是什么面板。
watchEffect(() => {
  document.title = props.data?.name ?? t('subPage.unavailable')
})

const bar = computed(() => (props.data ? usageBar(props.data) : null))
const tag = computed(() => (props.data ? stateTag(props.data.state) : null))
const validity = computed(() => (props.data ? [expiryText(props.data), resetText(props.data)].filter(Boolean).join(' · ') : ''))
</script>

<template>
  <TooltipProvider>
    <div class="min-h-svh bg-background p-4 md:p-6">
      <div class="mx-auto flex max-w-xl flex-col gap-4">
        <header class="flex items-center gap-2">
          <!-- 没有数据时标题就是"不可用"：页面总有一个标题，读屏软件按它导航 -->
          <h1 class="min-w-0 truncate text-xl font-semibold" :class="!data && 'text-muted-foreground'">{{ data ? data.name : t('subPage.unavailable') }}</h1>
          <StatusTag v-if="tag" :tone="tag.color">{{ tag.text }}</StatusTag>
          <div class="ml-auto flex items-center">
            <LocaleMenu />
            <ThemeToggle />
          </div>
        </header>

        <template v-if="data">
          <SectionCard :title="t('subPage.traffic')">
            <div class="flex flex-col gap-3">
              <span class="tabular-nums">{{ usageText(data) }}</span>
              <Progress v-if="bar" :model-value="bar.percent" :indicator-class="bar.indicatorClass" :aria-label="t('subPage.traffic')" />
              <dl class="grid grid-cols-2 gap-2 text-sm">
                <div>
                  <dt class="text-muted-foreground">{{ t('subPage.upload') }}</dt>
                  <dd class="tabular-nums">{{ formatBytes(data.up_bytes) }}</dd>
                </div>
                <div>
                  <dt class="text-muted-foreground">{{ t('subPage.download') }}</dt>
                  <dd class="tabular-nums">{{ formatBytes(data.down_bytes) }}</dd>
                </div>
              </dl>
              <p class="text-sm text-muted-foreground">{{ validity }}</p>
            </div>
          </SectionCard>

          <SectionCard :title="t('subPage.subscription')">
            <div class="flex flex-col gap-3">
              <p class="text-sm text-muted-foreground">{{ t('subPage.hint') }}</p>
              <ToggleGroup type="single" variant="outline" size="sm" :spacing="1" class="flex-wrap" :model-value="format" :aria-label="t('share.formatLabel')" @update:model-value="pick">
                <ToggleGroupItem v-for="o in formats" :key="o.value" :value="o.value">{{ o.label }}</ToggleGroupItem>
              </ToggleGroup>
              <code class="rounded-md bg-muted px-2 py-1.5 font-mono text-sm break-all">{{ shownUrl }}</code>
              <QrPanel :value="shownUrl" :remark="`${data.name} — ${formatName}`" :label="t('share.subQr', { name: data.name, format: formatName })" />
            </div>
          </SectionCard>
        </template>
      </div>
    </div>
  </TooltipProvider>
  <Toaster :theme="isDark ? 'dark' : 'light'" :duration="8000" close-button :container-aria-label="t('ui.notifications')" :toast-options="{ closeButtonAriaLabel: t('ui.close'), classes: { toast: 'rounded-2xl' } }" />
</template>
