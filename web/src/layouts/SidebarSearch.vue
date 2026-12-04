<script setup lang="ts">
import { Search } from '@lucide/vue'
import { SidebarMenu, SidebarMenuButton, SidebarMenuItem, useSidebar } from '@/components/ui/sidebar'
import { useCommandPalette } from '../composables/useCommandPalette'
import { t } from '../i18n'

/** 侧栏顶部的搜索框：点一下打开命令面板（真正的输入在面板里）。收成图标栏时只剩放大镜。 */
const { show } = useCommandPalette()
const { setOpenMobile } = useSidebar()
// 快捷键 Ctrl 与 ⌘ 都认，提示按平台显示，免得给 Linux、Windows 用户看 Mac 的符号。
const modifier = /Mac|iPhone|iPad|iPod/.test(navigator.userAgent) ? '⌘' : 'Ctrl'

// 手机上侧栏是抽屉：先收起它，免得命令面板叠在抽屉上、两层弹层抢焦点。
function onClick() {
  setOpenMobile(false)
  show()
}
</script>

<template>
  <SidebarMenu>
    <SidebarMenuItem>
      <SidebarMenuButton variant="outline" class="text-muted-foreground" :tooltip="t('palette.title')" :aria-label="t('palette.title')" @click="onClick">
        <Search />
        <span class="flex-1 truncate">{{ t('nav.search') }}</span>
        <kbd class="bg-muted text-muted-foreground rounded-sm px-1.5 font-sans text-xs group-data-[collapsible=icon]:hidden">{{ modifier }} K</kbd>
      </SidebarMenuButton>
    </SidebarMenuItem>
  </SidebarMenu>
</template>
