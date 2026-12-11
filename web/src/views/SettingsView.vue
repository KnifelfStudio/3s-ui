<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import AccountCard from '../components/AccountCard.vue'
import ApiTokensCard from '../components/ApiTokensCard.vue'
import AgentCard from '../components/AgentCard.vue'
import AgentMemoryCard from '../components/AgentMemoryCard.vue'
import GeneralPanel from '../components/GeneralPanel.vue'
import NotifyCard from '../components/NotifyCard.vue'
import PageHeader from '../components/PageHeader.vue'
import SubscriptionCustomPanel from '../components/SubscriptionCustomPanel.vue'
import SubscriptionRulesPanel from '../components/SubscriptionRulesPanel.vue'
import TgBotCard from '../components/TgBotCard.vue'
import TurnstileCard from '../components/TurnstileCard.vue'
import TwoFactorCard from '../components/TwoFactorCard.vue'
import { t } from '../i18n'
import { parseSettingsTab, revealScrollLeft, SETTINGS_TABS, settingsTabRoute, type SettingsTab } from '../utils/settingsTabs'

// 当前标签只来自地址：菜单子项、旧路径的重定向、直接打开的链接都落在同一处，未知值当作通用。
const route = useRoute()
const router = useRouter()
const tab = computed(() => parseSettingsTab(route.query.tab))
// replace：切标签不往历史里堆记录，后退直接离开设置页。
const setTab = (key: string | number) => void router.replace(settingsTabRoute(parseSettingsTab(key)))

// 去过的标签：第一次打开才渲染（各卡片自己取数），之后一直挂着只是藏起来，
// 切标签不丢「通用」没保存的改动与各卡片的输入。reka 的 TabsContent 缺省会卸载非当前的内容，所以要 force-mount 自己藏。
const visited = reactive(new Set<SettingsTab>())
watch(tab, (key) => visited.add(key), { immediate: true })
const PANE = 'pt-2 data-[state=inactive]:hidden'

// 窄屏上标签栏自己横向滚：深链或菜单跳到屏外的标签时，把当前标签滚进视野，否则看不出现在在哪一页。
// 只动标签栏自己的 scrollLeft；scrollIntoView 会连页面一起纵向滚，把标签栏滚到顶栏下面去。
const tabBar = ref<HTMLElement | null>(null)
function revealActiveTab() {
  const bar = tabBar.value
  const active = bar?.querySelector<HTMLElement>('[role=tab][data-state=active]')
  if (!bar || !active) return
  const rect = active.getBoundingClientRect()
  const start = rect.left - bar.getBoundingClientRect().left + bar.scrollLeft
  bar.scrollLeft = revealScrollLeft({ scroll: bar.scrollLeft, size: bar.clientWidth, total: bar.scrollWidth }, { start, size: rect.width })
}
onMounted(revealActiveTab)
watch(tab, revealActiveTab, { flush: 'post' })

const tgbotCard = ref<InstanceType<typeof TgBotCard> | null>(null)
</script>

<template>
  <div class="p-4 md:p-6">
    <PageHeader :title="t('nav.settings')" />
    <Tabs :model-value="tab" @update:model-value="setTab">
      <!-- 窄屏放不下这些标签时只让标签栏自己横向滚，页面不滚；p-1 与 -m-1 给焦点环留出被裁掉的那一圈 -->
      <div ref="tabBar" class="-m-1 overflow-x-auto p-1">
        <TabsList :aria-label="t('settings.tabsLabel')">
          <TabsTrigger v-for="key in SETTINGS_TABS" :key="key" :value="key">{{ t(`nav.${key}`) }}</TabsTrigger>
        </TabsList>
      </div>

      <TabsContent value="general" force-mount :class="PANE">
        <!-- AI 卡片单独保存，不能放进 GeneralPanel 的表单里 -->
        <div v-if="visited.has('general')" class="flex flex-col gap-4">
          <GeneralPanel />
          <AgentCard />
          <AgentMemoryCard />
        </div>
      </TabsContent>

      <TabsContent value="security" force-mount :class="PANE">
        <!-- 两栏各放一个竖排，各栏自己排，下面不留空：左边账号加 Token，右边两步验证加人机验证 -->
        <div v-if="visited.has('security')" class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,28rem),1fr))] items-start gap-4">
          <div class="flex flex-col gap-4">
            <AccountCard />
            <ApiTokensCard />
          </div>
          <div class="flex flex-col gap-4">
            <TwoFactorCard />
            <TurnstileCard />
          </div>
        </div>
      </TabsContent>

      <!-- 两张卡片各自独立保存，保存即生效；通知存好后 Bot 要重新读它的状态（复用同一个 Token）。 -->
      <TabsContent value="notify" force-mount :class="PANE">
        <div v-if="visited.has('notify')" class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,28rem),1fr))] items-start gap-4">
          <NotifyCard @saved="tgbotCard?.load()" />
          <TgBotCard ref="tgbotCard" />
        </div>
      </TabsContent>

      <TabsContent value="rules" force-mount :class="PANE">
        <SubscriptionRulesPanel v-if="visited.has('rules')" />
      </TabsContent>

      <TabsContent value="template" force-mount :class="PANE">
        <SubscriptionCustomPanel v-if="visited.has('template')" />
      </TabsContent>
    </Tabs>
  </div>
</template>
