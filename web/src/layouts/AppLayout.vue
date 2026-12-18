<script setup lang="ts">
import { Power, Stethoscope } from '@lucide/vue'
import { onBeforeUnmount, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import CommandPalette from '../components/CommandPalette.vue'
import DiagnosticsDock from '../components/DiagnosticsDock.vue'
import ForceCredentialsDialog from '../components/ForceCredentialsDialog.vue'
import LocaleMenu from '../components/LocaleMenu.vue'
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

const router = useRouter()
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
    <SidebarInset class="min-w-0 [--shell-header-height:--spacing(14)]">
      <header class="bg-background sticky top-0 z-10 flex h-(--shell-header-height) shrink-0 items-center gap-1 border-b px-4">
        <SidebarTrigger class="-ml-1" />
        <!-- 手机上侧栏是收起的抽屉，品牌只在抽屉里；宽屏的侧栏顶部自带，这里不重复 -->
        <span class="px-1 font-semibold md:hidden">3s-ui</span>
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
