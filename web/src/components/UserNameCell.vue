<script setup lang="ts">
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import type { User } from '../api/users'
import { t } from '../i18n'
import { toneDotClass } from '../utils/tone'
import { stateBadge } from '../utils/users'
import StatusTag from './StatusTag.vue'

/**
 * 用户名，后面是在线点与需要标出来的状态。
 * online 为 null 表示取不到在线状态：不画点（不能把"不知道"画成"不在线"）；false 同样不画，只有确认在线才有点。
 */
defineProps<{ user: User; online: boolean | null }>()
</script>

<template>
  <span class="inline-flex flex-wrap items-center gap-x-2 gap-y-1" :class="!user.enabled && 'opacity-50'">
    <Tooltip v-if="online">
      <TooltipTrigger as-child>
        <!-- 小圆点只有 8px，悬停提示靠外面这一圈（p-1，再用负外边距抵掉）把可点范围撑大。 -->
        <span class="-m-1 inline-flex p-1">
          <span class="size-2 rounded-full" :class="toneDotClass('success')" role="img" :aria-label="t('users.stats.online')" />
        </span>
      </TooltipTrigger>
      <TooltipContent>{{ t('users.onlineHint') }}</TooltipContent>
    </Tooltip>
    <span class="font-medium wrap-anywhere">{{ user.name }}</span>
    <StatusTag v-if="stateBadge(user.state)" :tone="stateBadge(user.state)!.color">{{ stateBadge(user.state)!.text }}</StatusTag>
  </span>
</template>
