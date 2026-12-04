<script setup lang="ts">
/** 页面标题：左边标题与说明，右边（extra 插槽）放主要操作。 */
defineProps<{ title: string; description?: string }>()
</script>

<template>
  <div class="mb-4 flex items-start justify-between gap-4">
    <div class="flex min-w-0 flex-col gap-1">
      <h1 class="text-xl leading-7 font-semibold tracking-tight">{{ title }}</h1>
      <p v-if="description" class="text-sm text-muted-foreground">{{ description }}</p>
    </div>
    <div v-if="$slots.extra" class="flex shrink-0 items-center gap-2"><slot name="extra" /></div>
  </div>
</template>
