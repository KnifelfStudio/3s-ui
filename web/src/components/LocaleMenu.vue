<script setup lang="ts">
// 界面语言切换（6.6）：顶栏与登录页共用，一个图标按钮加菜单，窄屏上也放得下。
import { Check, Languages } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { i18n, LOCALES, setLocale, t } from '../i18n'
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <Button variant="ghost" size="icon" :aria-label="t('language.label')" :title="t('language.label')">
        <Languages />
      </Button>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="end" class="w-auto">
      <DropdownMenuItem v-for="l in LOCALES" :key="l.code" :lang="l.code" @select="setLocale(l.code)">
        {{ l.name }}
        <Check v-if="i18n.global.locale.value === l.code" class="ml-auto" />
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
