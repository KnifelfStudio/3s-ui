<script setup lang="ts">
import { Moon, Sun } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { useThemeMode } from '../composables/useThemeMode'
import { t } from '../i18n'

const { isDark, toggle } = useThemeMode()
</script>

<template>
  <Button variant="ghost" size="icon" :aria-label="isDark ? t('theme.toLight') : t('theme.toDark')" :title="isDark ? t('theme.toLight') : t('theme.toDark')" @click="toggle">
    <Sun v-if="isDark" />
    <Moon v-else />
  </Button>
</template>
