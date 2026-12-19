<script setup lang="ts">
import { Power, Stethoscope } from '@lucide/vue'
import { useWindowScroll } from '@vueuse/core'
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import CommandPalette from '../components/CommandPalette.vue'
import DiagnosticsDock from '../components/DiagnosticsDock.vue'
import ForceCredentialsDialog from '../components/ForceCredentialsDialog.vue'
import LocaleMenu from '../components/LocaleMenu.vue'
import NetworkBackdrop from '../components/NetworkBackdrop.vue'
import PanelUpdateBanner from '../components/PanelUpdateBanner.vue'
import ThemeToggle from '../components/ThemeToggle.vue'
import { useAgentChat } from '../composables/useAgentChat'
import { useAuth } from '../composables/useAuth'
import { useCommandPalette } from '../composables/useCommandPalette'
import { useDiagnostics } from '../composables/useDiagnostics'
import { usePanelVersion } from '../composables/usePanelVersion'
import { useSidebarOpen } from '../composables/useSidebarOpen'
import { t } from '../i18n'
import { isPaletteShortcut } from '../utils/palette'
import AppSidebar from './AppSidebar.vue'
import { navLabelKey, navTrail } from './nav'
import { useActiveNav } from './useActiveNav'

const router = useRouter()
const active = useActiveNav()
const trail = computed(() => navTrail(active.value))
// 内容区不是滚动容器（见下面 SidebarInset 的注释），滚动的是窗口。
const { y } = useWindowScroll()
const scrolled = computed(() => y.value > 0)
const { logout, mustChange } = useAuth()
const { open: sidebarOpen, setOpen: setSidebarOpen } = useSidebarOpen()
const { toggle: togglePalette } = useCommandPalette()
const { load: loadPanelVersion } = usePanelVersion()
const { open: diagOpen } = useDiagnostics()
const { reset: resetAgentChat } = useAgentChat()

async function onLogout() {
  await logout()
  await router.replace({ name: 'login' })
}

// 挂在 window 上：焦点在输入框里时快捷键也要有效。
function onKeydown(e: KeyboardEvent) {
  if (!isPaletteShortcut(e)) return
  e.preventDefault()
  togglePalette()
}
// 版本只在外壳取一次，侧栏底部的版本与顶栏下的"有新版本"提示共用。
onMounted(() => {
  window.addEventListener('keydown', onKeydown)
  void loadPanelVersion()
})
// 外壳只在登录状态下挂着：卸载就是退出登录（或会话失效），AI 对话里有服务器的诊断信息，不留给下一个登录的人。
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  resetAgentChat()
})
</script>

<template>
  <!-- 宽屏：可收成图标栏的侧栏，展开与否记在 localStorage；手机：侧栏自己换成抽屉（Sheet） -->
  <SidebarProvider :open="sidebarOpen" @update:open="setSidebarOpen">
    <AppSidebar />
    <!-- 内容区不能设 overflow（hidden、auto 都不行）：那样它成了滚动容器，顶栏与设置页保存栏的吸顶就粘不住了。
         min-w-0：flex 子项缺省不肯比内容窄，定宽的表格会把整个外壳撑宽；有了它，宽表格在自己的卡片里滚。
         --shell-header-height 是顶栏高度，吸顶的保存栏要贴在它下面。 -->
    <!-- isolate：让下面 -z-10 的节点网络落在内容区自己的底色之上、页面内容之下 -->
    <SidebarInset class="isolate min-w-0 [--shell-header-height:--spacing(14)]">
      <!-- 与登录页同一张节点网络，铺在内容区顶部、往下渐隐，到卡片区就看不见了；跟着页面滚走，不是固定背景。
           卡片是实底，数据背后没有东西在动。aria-hidden 让读屏器跳过 -->
      <div aria-hidden="true" class="pointer-events-none absolute inset-x-0 top-0 -z-10 h-80 opacity-70 mask-b-from-10%">
        <NetworkBackdrop calm />
      </div>
      <!-- 顶栏停在页面顶部时透明，透出节点网络；一滚动就换回实底和分隔线，免得内容从图标底下穿过去 -->
      <header
        class="sticky top-0 z-10 flex h-(--shell-header-height) shrink-0 items-center gap-1 border-b px-4 transition-colors"
        :class="scrolled ? 'bg-background' : 'border-transparent'"
      >
        <SidebarTrigger class="-ml-1" />
        <!-- 当前页名：设置页带上所属分组（「面板设置 / 通用」） -->
        <span class="ml-1 truncate text-sm text-muted-foreground">
          <template v-for="(n, i) in trail" :key="n.name">
            <span v-if="i > 0" class="mx-1.5 opacity-50">/</span>
            <span :class="i === trail.length - 1 && 'font-medium text-foreground'">{{ t(navLabelKey(n)) }}</span>
          </template>
        </span>
        <span class="flex-1" />
        <Button variant="ghost" size="icon" :aria-label="t('diag.title')" :title="t('diag.title')" :aria-expanded="diagOpen" @click="diagOpen = !diagOpen">
          <Stethoscope />
        </Button>
        <LocaleMenu />
        <ThemeToggle />
        <Button variant="ghost" size="icon" :aria-label="t('nav.logout')" :title="t('nav.logout')" @click="onLogout">
          <Power />
        </Button>
      </header>
      <PanelUpdateBanner />
      <!-- 默认凭据没改掉之前不挂页面：它们的请求全会得到 403，改完之后也不会重新加载 -->
      <router-view v-if="!mustChange" />
    </SidebarInset>
    <DiagnosticsDock />
    <CommandPalette />
    <!-- 默认凭据没改掉之前盖住整个外壳，且关不掉 -->
    <ForceCredentialsDialog v-if="mustChange" @logout="onLogout" />
  </SidebarProvider>
</template>
