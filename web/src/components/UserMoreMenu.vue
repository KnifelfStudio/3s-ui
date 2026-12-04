<script setup lang="ts">
import { Ban, Ellipsis } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { t } from '../i18n'

/** 用户行的"更多"下拉：现在只有"断开连接"，仅该用户此刻在线时可用（在线状态取不到时也不可用）。 */
defineProps<{ name: string; canDisconnect: boolean; disabled: boolean }>()
defineEmits<{ disconnect: [] }>()
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <Button type="button" variant="ghost" size="icon-sm" :disabled="disabled" :aria-label="t('users.moreName', { name })" :title="t('users.moreName', { name })">
        <Ellipsis />
      </Button>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="end">
      <DropdownMenuItem :disabled="!canDisconnect" @select="$emit('disconnect')">
        <Ban />
        {{ t('users.disconnect') }}
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
