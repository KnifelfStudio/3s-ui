<script setup lang="ts">
import { Download } from '@lucide/vue'
import { ref } from 'vue'
import { toast } from 'vue-sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { t } from '../i18n'
import { downloadBlob } from '../utils/download'
import { copyPngOrDownload, svgToPngBlob } from '../utils/qrImage'
import CopyButton from './CopyButton.vue'
import QrCode from './QrCode.vue'

const props = withDefaults(defineProps<{ value: string; remark: string; label?: string; size?: number }>(), {
  label: '',
  size: 240,
})

/** 导出图片的边长：与界面里显示的大小无关，固定取一个够清晰的值。 */
const IMAGE_SIZE = 512

const box = ref<HTMLElement>()

/** 当前二维码的 PNG。内容太长时 QrCode 只显示警告、没有 svg，这里返回 null，保存与复制就什么也不做。 */
async function png() {
  const svg = box.value?.querySelector('svg')
  return svg ? svgToPngBlob(svg, IMAGE_SIZE) : null
}

async function save() {
  const blob = await png()
  if (blob) downloadBlob(blob, `${props.remark}.png`)
}

/** 不能 await 在前面：Safari 要求 clipboard.write 在点击手势里同步调用，图片以 Promise 交给 copyPngOrDownload 去等。 */
function copyImage() {
  const svg = box.value?.querySelector('svg')
  if (!svg) return
  void copyPngOrDownload(svgToPngBlob(svg, IMAGE_SIZE), `${props.remark}.png`).then((result) => {
    // 默认的 http 访问没有剪贴板接口，下载是常态：要说清楚，免得点一下莫名多出一个文件。
    if (result === 'copied') toast.success(t('share.imageCopied'))
    else if (result === 'downloaded') toast.info(t('share.imageDownloaded'))
  })
}
</script>

<template>
  <div class="flex flex-col gap-3">
    <div class="flex flex-wrap items-center gap-2">
      <!-- 备注可能很长（用户名加入站名）：窄屏下在徽标里换行，不撑出弹窗 -->
      <Badge variant="secondary" class="h-auto min-w-0 max-w-full whitespace-normal wrap-anywhere">{{ remark }}</Badge>
      <div class="ml-auto flex items-center gap-2">
        <CopyButton :text="value" />
        <Button type="button" variant="outline" size="sm" @click="save">
          <Download data-icon="inline-start" />
          {{ t('share.saveImage') }}
        </Button>
      </div>
    </div>
    <!-- 二维码的 svg 带固定宽高，窄屏下会撑出容器；[&_svg]:max-w-full 让它按可用宽度等比缩小 -->
    <div
      ref="box"
      class="max-w-full cursor-pointer self-center rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring/50 [&_svg]:h-auto [&_svg]:max-w-full"
      role="button"
      tabindex="0"
      :title="t('share.copyImageHint')"
      :aria-label="t('share.copyImageHint')"
      @click="copyImage"
      @keydown.enter.prevent="copyImage"
      @keydown.space.prevent="copyImage"
    >
      <QrCode :value="value" :size="size" :label="label" />
    </div>
  </div>
</template>
