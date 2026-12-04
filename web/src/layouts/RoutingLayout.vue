<script setup lang="ts">
// 「路由」菜单项（8.6）的壳：标题与页内标签（路由规则、DNS），以及两页共同的"核心没装"提示。
// 出站是自己的菜单项、没有页内标签（见 router）。两页各自只管自己的内容；在两个标签之间切换时这个壳不重建，核心状态不重新取。
import { useRoute, useRouter } from 'vue-router'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import CoreNotInstalledAlert from '../components/CoreNotInstalledAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import { t } from '../i18n'

const tabs = ['routeRules', 'dns'] as const

const route = useRoute()
const router = useRouter()

// replace：切标签不往历史里堆记录，后退直接离开路由页（与设置页一致）。
const setTab = (name: string | number) => void router.replace({ name: String(name) })
</script>

<template>
  <div class="p-4 md:p-6">
    <PageHeader :title="t('routing.title')" />
    <div class="flex flex-col gap-4">
      <!-- 标签的选中值就是当前路由名：点标签、方向键切换只管跳转，后退/前进与直接输网址时标签自己跟着变。
           没有 TabsContent：内容由路由出口切换（官方的内容区按选中值挂载，与路由各管各的），标签自然也不带指向内容的 aria-controls。 -->
      <Tabs :model-value="String(route.name)" @update:model-value="setTab">
        <TabsList :aria-label="t('routing.tabsLabel')">
          <TabsTrigger v-for="name in tabs" :key="name" :value="name">{{ t(`routing.tabs.${name}`) }}</TabsTrigger>
        </TabsList>
      </Tabs>
      <CoreNotInstalledAlert />
      <router-view />
    </div>
  </div>
</template>
