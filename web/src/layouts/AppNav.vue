<script setup lang="ts">
import { Check, ChevronRight, Info } from '@lucide/vue'
import { computed, reactive, watch } from 'vue'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  useSidebar,
} from '@/components/ui/sidebar'
import { t } from '../i18n'
import { nav, navLabelKey, navSections, navTarget, type NavItem } from './nav'
import { useActiveNav } from './useActiveNav'

const { state, isMobile, setOpenMobile } = useSidebar()

const active = useActiveNav()
// aria-current 自己给：RouterLink 比较时不看 query，设置页的五个标签会同时标成当前页。
const current = (n: NavItem) => (n.name === active.value ? 'page' : undefined)
const holdsActive = (group: NavItem) => group.children?.some((c) => c.name === active.value) ?? false

// 收成图标栏时子菜单没处放（SidebarMenuSub 在图标栏里是隐藏的），分组改成点开弹出子项的菜单；手机上的抽屉总是展开的。
const rail = computed(() => state.value === 'collapsed' && !isMobile.value)

// 当前页在分组里时把分组展开（直接打开子页的链接、书签也一样）；用户之后仍可自己折叠。
const groupOpen = reactive<Record<string, boolean>>({})
watch(
  active,
  () => {
    const group = nav.find(holdsActive)
    if (group) groupOpen[group.name] = true
  },
  { immediate: true },
)

// 当前菜单项用品牌蓝：浅蓝底加左侧一道细条，取代官方那块和悬停一样的灰底（悬停仍是灰，两者分得开）。
// 细条在按钮里面（按钮是 overflow-hidden 的大圆角），贴左边会被圆角裁弯，所以离开 4px、定高居中；只有当前项给它上色。
// 收成图标栏时没地方放，藏起来。
const activeClass =
  'relative data-active:bg-primary/10 data-active:text-primary before:absolute before:top-1/2 before:left-1 before:h-4 before:w-0.75 before:-translate-y-1/2 before:rounded-full data-active:before:bg-primary group-data-[collapsible=icon]:before:hidden'

// 「关于」是外部链接（项目主页），不是路由，所以不进 nav 清单（菜单高亮与命令面板都只认路由）。
const aboutUrl = 'https://github.com/KnifelfStudio/cantabox'

// 手机上侧栏是抽屉，点了菜单项就收起来。
const close = () => setOpenMobile(false)
</script>

<template>
  <!-- 分三段（运行 / 代理 / 系统），每段一个带小标题的 SidebarGroup；小标题在图标栏里由官方组件自己藏起来 -->
  <nav :aria-label="t('nav.menu')">
    <SidebarGroup v-for="s in navSections" :key="s.key">
      <SidebarGroupLabel>{{ t(`nav.section.${s.key}`) }}</SidebarGroupLabel>
      <SidebarMenu>
        <template v-for="n in s.items" :key="n.name">
          <SidebarMenuItem v-if="n.children && rail">
            <DropdownMenu>
              <DropdownMenuTrigger as-child>
                <SidebarMenuButton :tooltip="t(navLabelKey(n))" :is-active="holdsActive(n)" :class="activeClass">
                  <component :is="n.icon" />
                  <span>{{ t(navLabelKey(n)) }}</span>
                </SidebarMenuButton>
              </DropdownMenuTrigger>
              <DropdownMenuContent side="right" align="start" class="w-auto">
                <DropdownMenuLabel>{{ t(navLabelKey(n)) }}</DropdownMenuLabel>
                <DropdownMenuItem v-for="c in n.children" :key="c.name" as-child>
                  <router-link :to="navTarget(c)" :aria-current="current(c)">
                    {{ t(navLabelKey(c)) }}
                    <Check v-if="current(c)" class="ml-auto" />
                  </router-link>
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </SidebarMenuItem>

          <Collapsible v-else-if="n.children" v-model:open="groupOpen[n.name]" as-child class="group/collapsible">
            <SidebarMenuItem>
              <CollapsibleTrigger as-child>
                <SidebarMenuButton :tooltip="t(navLabelKey(n))">
                  <component :is="n.icon" />
                  <span>{{ t(navLabelKey(n)) }}</span>
                  <ChevronRight class="ml-auto transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
                </SidebarMenuButton>
              </CollapsibleTrigger>
              <CollapsibleContent>
                <SidebarMenuSub>
                  <SidebarMenuSubItem v-for="c in n.children" :key="c.name">
                    <SidebarMenuSubButton as-child :is-active="c.name === active" :class="activeClass">
                      <router-link :to="navTarget(c)" :aria-current="current(c)" @click="close">
                        <span>{{ t(navLabelKey(c)) }}</span>
                      </router-link>
                    </SidebarMenuSubButton>
                  </SidebarMenuSubItem>
                </SidebarMenuSub>
              </CollapsibleContent>
            </SidebarMenuItem>
          </Collapsible>

          <SidebarMenuItem v-else>
            <SidebarMenuButton as-child :is-active="n.name === active" :tooltip="t(navLabelKey(n))" :class="activeClass">
              <router-link :to="navTarget(n)" :aria-current="current(n)" @click="close">
                <component :is="n.icon" />
                <span>{{ t(navLabelKey(n)) }}</span>
              </router-link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </template>
        <SidebarMenuItem v-if="s.key === 'system'">
          <SidebarMenuButton as-child :tooltip="t('nav.about')">
            <a :href="aboutUrl" target="_blank" rel="noopener noreferrer" @click="close">
              <Info />
              <span>{{ t('nav.about') }}</span>
            </a>
          </SidebarMenuButton>
        </SidebarMenuItem>
      </SidebarMenu>
    </SidebarGroup>
  </nav>
</template>
