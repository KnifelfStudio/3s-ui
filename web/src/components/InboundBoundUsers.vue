<script setup lang="ts">
import type { User } from '../api/users'
import { t } from '../i18n'
import { stateTag } from '../utils/users'
import StatusTag from './StatusTag.vue'

/**
 * 入站列表里展开的一行：绑定了这个入站的用户与他们的状态。
 * users 为 null 表示没取到用户列表（还在取或失败了）：显示"—"，不能当成"没有用户"。
 */
defineProps<{ users: User[] | null; failed: boolean }>()
</script>

<template>
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
    <span class="text-muted-foreground">{{ t('inbounds.boundUsers') }}{{ t('common.colon') }}</span>
    <template v-if="users">
      <span v-for="u in users" :key="u.id" class="inline-flex items-center gap-2" :class="!u.enabled && 'opacity-50'">
        <span class="font-medium wrap-anywhere">{{ u.name }}</span>
        <StatusTag :tone="stateTag(u.state).color">{{ stateTag(u.state).text }}</StatusTag>
      </span>
      <span v-if="!users.length" class="text-muted-foreground">{{ t('inbounds.noBoundUsers') }}</span>
    </template>
    <span v-else class="text-muted-foreground">— {{ failed ? t('inbounds.usersFailed') : '' }}</span>
  </div>
</template>
