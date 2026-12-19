<script setup lang="ts">
import { ShieldCheck } from '@lucide/vue'
import { computed } from 'vue'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
  useSidebar,
} from '@/components/ui/sidebar'
import { usePanelVersion } from '../composables/usePanelVersion'
import { t } from '../i18n'
import { toneDotClass } from '../utils/tone'
import AppNav from './AppNav.vue'
import SidebarSearch from './SidebarSearch.vue'

/** 侧栏：顶部品牌与搜索，中间菜单，底部版本。宽屏可收成图标栏，手机上是抽屉（都由 Sidebar 自己处理）。 */
const { view } = usePanelVersion()
const { setOpenMobile } = useSidebar()

const version = computed(() => {
  const v = view.value?.version ?? ''
  return /^\d/.test(v) ? `v${v}` : v
})
</script>

<template>
  <Sidebar collapsible="icon">
    <SidebarHeader>
      <SidebarMenu>
        <SidebarMenuItem>
          <SidebarMenuButton size="lg" as-child>
            <router-link :to="{ name: 'home' }" @click="setOpenMobile(false)">
              <!-- 与登录页的图标同一个渐变盾牌，进门前后认得出是同一个产品 -->
              <span class="flex aspect-square size-8 items-center justify-center rounded-lg bg-gradient-to-br from-aurora-a to-aurora-b text-white shadow-[inset_0_1px_0_0_oklch(1_0_0/30%)]">
                <ShieldCheck class="size-4" aria-hidden="true" />
              </span>
              <span class="text-base font-semibold">cantabox</span>
            </router-link>
          </SidebarMenuButton>
        </SidebarMenuItem>
      </SidebarMenu>
      <SidebarSearch />
    </SidebarHeader>
    <SidebarContent>
      <AppNav />
    </SidebarContent>
    <!-- 图标栏里放不下版本号，收起时不显示（有新版本时顶栏下面另有提示条） -->
    <SidebarFooter v-if="version" class="group-data-[collapsible=icon]:hidden">
      <span class="text-muted-foreground flex items-center gap-1.5 px-2 text-xs">
        {{ version }}
        <span
          v-if="view?.newer"
          class="size-2 rounded-full"
          :class="toneDotClass('error')"
          role="img"
          :aria-label="t('nav.updateAvailable')"
          :title="t('nav.updateAvailable')"
        />
      </span>
    </SidebarFooter>
    <SidebarRail />
  </Sidebar>
</template>
