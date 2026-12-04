<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { RotateCw } from '@lucide/vue'
import { basePath } from '../base'
import { errorText } from '../api/errors'
import { restartPanel } from '../api/panelHttps'
import { getSettings } from '../api/settings'
import { usePanelHttps } from '../composables/usePanelHttps'
import { t } from '../i18n'
import { restartTarget, waitUntil } from '../utils/panelHttps'
import Notice from './Notice.vue'

withDefaults(defineProps<{ variant?: 'default' | 'outline' }>(), { variant: 'outline' })

/** 等面板回来的节奏：重启通常几秒；一分钟还没回来多半是新地址不通（防火墙、证书），不再等。 */
const WAIT = { delayMs: 2000, intervalMs: 1000, timeoutMs: 60_000 }
/** 从 HTTPS 页面去 HTTP 地址探测不了（混合内容被浏览器拦下），只能等一段时间直接过去。 */
const BLIND_WAIT_MS = 5000

const { saved, load } = usePanelHttps()

const open = ref(false)
const phase = ref<'confirm' | 'restarting' | 'timeout'>('confirm')
const error = ref('')
// 重启后去哪：null 是留在当前地址（重启完刷新）。打开对话框时按最新的面板 HTTPS 设置与面板路径算一次。
const target = ref<string | null>(null)
const shownTarget = computed(() => target.value ?? location.href)

async function openDialog() {
  phase.value = 'confirm'
  error.value = ''
  open.value = true
  // 设置读不到就当路径没改：最多是重启后留在旧路径上看到 404。
  const [, settings] = await Promise.all([load(), getSettings().catch(() => null)])
  const nextBase = settings ? `/${settings.panel_path}/` : basePath
  target.value = restartTarget(saved.value, location, basePath, nextBase)
}

// 新进程起来的判据：同源（留在原地或只换了面板路径）时取新路径下一个不鉴权的接口，要 200——
// 旧进程收尾时对新路径答 404，不能当成起来了；去新的 HTTPS 地址时发 no-cors 请求，
// 跨源读不到内容，但只要服务器答复（不论状态码）就会成功，连不上、证书不对则失败。
function probe(url: string | null): (() => Promise<boolean>) | null {
  if (url === null || new URL(url).origin === location.origin) {
    const base = url ?? basePath
    return () => fetch(`${base}api/v1/auth/options`, { cache: 'no-store' }).then((r) => r.ok)
  }
  if (location.protocol === 'https:' && url.startsWith('http:')) return null
  return () => fetch(url, { mode: 'no-cors', cache: 'no-store' }).then(() => true)
}

async function confirm() {
  error.value = ''
  phase.value = 'restarting'
  try {
    await restartPanel()
  } catch (e) {
    error.value = errorText(e)
    phase.value = 'confirm'
    return
  }
  const url = target.value
  const check = probe(url)
  const up = check ? await waitUntil(check, WAIT) : await waitUntil(async () => true, { ...WAIT, delayMs: BLIND_WAIT_MS })
  if (!up) {
    phase.value = 'timeout'
    return
  }
  if (url) location.assign(url)
  else location.reload()
}

// 重启进行中不让关：关了也停不下来，还会错过跳转。
function onOpenChange(v: boolean) {
  if (!v && phase.value !== 'restarting') open.value = false
}
</script>

<template>
  <Button type="button" :variant="variant" @click="openDialog">
    <RotateCw data-icon="inline-start" />
    {{ t('restartPanel.button') }}
  </Button>

  <AlertDialog :open="open" @update:open="onOpenChange">
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{{ t('restartPanel.title') }}</AlertDialogTitle>
        <AlertDialogDescription class="flex flex-col gap-2">
          <span>{{ t('restartPanel.text') }}</span>
          <span v-if="target">
            <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
            <i18n-t keypath="restartPanel.redirect" tag="span" scope="global">
              <template #url><code class="wrap-anywhere">{{ target }}</code></template>
            </i18n-t>
          </span>
        </AlertDialogDescription>
      </AlertDialogHeader>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="phase === 'restarting'" tone="info">{{ t('restartPanel.waiting') }}</Notice>
      <Notice v-if="phase === 'timeout'" tone="warning">
        <i18n-t keypath="restartPanel.timeout" tag="span" scope="global">
          <template #url>
            <a :href="shownTarget" class="wrap-anywhere underline underline-offset-4">{{ shownTarget }}</a>
          </template>
        </i18n-t>
      </Notice>
      <AlertDialogFooter>
        <AlertDialogCancel :disabled="phase === 'restarting'">{{ phase === 'timeout' ? t('common.close') : t('common.cancel') }}</AlertDialogCancel>
        <!-- 不用 AlertDialogAction：它一点就关，而这里要等面板回来再跳转。 -->
        <Button v-if="phase !== 'timeout'" type="button" :disabled="phase === 'restarting'" @click="confirm">
          <Spinner v-if="phase === 'restarting'" data-icon="inline-start" />
          {{ t('restartPanel.submit') }}
        </Button>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
