<script setup lang="ts">
import { Badge } from '@/components/ui/badge'
import { toneSurfaceClass } from '../utils/tone'

/** 状态标签：颜色由语义色名决定（见 utils/tone.ts），内容是默认插槽。 */
defineProps<{ tone?: string }>()
</script>

<template>
  <Badge variant="outline" :class="toneSurfaceClass(tone)"><slot /></Badge>
</template>
