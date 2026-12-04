<script setup lang="ts">
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

/** 页面里的一块内容：卡片加标题，右上角（extra 插槽）放这一块自己的操作。 */
defineProps<{ title?: string }>()
</script>

<template>
  <Card>
    <!-- 官方 CardAction 是跨两行、顶对齐的（给带说明的标题用）；这里标题只有一行，让标题与操作按行居中对齐。 -->
    <CardHeader v-if="title || $slots.extra" class="items-center">
      <CardTitle v-if="title">{{ title }}</CardTitle>
      <CardAction v-if="$slots.extra" class="row-span-1 flex items-center gap-2 self-center">
        <slot name="extra" />
      </CardAction>
    </CardHeader>
    <CardContent><slot /></CardContent>
  </Card>
</template>
