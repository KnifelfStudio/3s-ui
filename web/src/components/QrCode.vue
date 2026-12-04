<script setup lang="ts">
import { computed } from 'vue'
import { encode } from 'uqr'
import { t } from '../i18n'
import Notice from './Notice.vue'

const props = withDefaults(defineProps<{ value: string; size?: number; label?: string }>(), {
  size: 200,
  label: '',
})

/** QR 规范要求四周留出 4 个模块宽的空白（静区），否则部分扫描器认不出。 */
const QUIET_ZONE = 4

/** 把深色模块合并成逐行的横条，拼成一条 path：几百个 <rect> 换成一个元素。 */
const qr = computed(() => {
  try {
    const { data, size } = encode(props.value, { ecc: 'M', border: 0 })
    let d = ''
    data.forEach((row, y) => {
      for (let x = 0; x < size; ) {
        if (!row[x]) {
          x++
          continue
        }
        let end = x
        while (end < size && row[end]) end++
        d += `M${x} ${y}h${end - x}v1h-${end - x}z`
        x = end
      }
    })
    return { size, d }
  } catch {
    return null // 内容超过二维码容量
  }
})

const viewBox = computed(() => {
  const side = (qr.value?.size ?? 0) + 2 * QUIET_ZONE
  return `${-QUIET_ZONE} ${-QUIET_ZONE} ${side} ${side}`
})
</script>

<template>
  <!-- 扫描器要求"深色模块、浅色底"，暗色主题下也一样，所以底与模块的颜色固定（黑与白），不随主题令牌变。 -->
  <svg
    v-if="qr"
    class="inline-block rounded-lg bg-white align-top text-black"
    :width="size"
    :height="size"
    :viewBox="viewBox"
    fill="currentColor"
    shape-rendering="crispEdges"
    role="img"
    :aria-label="label || t('common.qrCode')"
  >
    <path :d="qr.d" />
  </svg>
  <Notice v-else tone="warning">{{ t('common.qrTooLong') }}</Notice>
</template>
