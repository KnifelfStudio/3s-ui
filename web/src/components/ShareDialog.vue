<script setup lang="ts">
import { Download, RefreshCw } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from '@/components/ui/accordion'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/spinner'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { errorText } from '../api/errors'
import { absoluteUrl, fetchShareLinks, type UserLinks } from '../api/share'
import { resetSubscription } from '../api/users'
import { t } from '../i18n'
import { PROTOCOL_LABELS } from '../utils/inbounds'
import { formatUrl, SUBSCRIPTION_FORMATS } from '../utils/subscription'
import CopyButton from './CopyButton.vue'
import Notice from './Notice.vue'
import QrPanel from './QrPanel.vue'
import StatusTag from './StatusTag.vue'

const open = defineModel<boolean>({ required: true })
const props = defineProps<{
  /** 要导出的用户；空表示全部用户。 */
  userIds: number[]
  title: string
  /** 被管理员停用的用户：订阅地址对他们返回 404，对话框里要说明。 */
  disabledIds?: number[]
}>()

/** 订阅地址的格式选项：自动识别（原地址，按 UA 选格式）加每种格式的显式地址。 */
const formatOptions = computed(() => [{ value: 'auto', label: t('share.auto') }, ...SUBSCRIPTION_FORMATS])

// 每个用户当前选的订阅格式（用户 id → 选项值），没选过是自动识别。
const fmt = ref<Record<number, string>>({})
const fmtOf = (u: UserLinks) => fmt.value[u.user_id] ?? 'auto'
const fmtName = (u: UserLinks) => formatOptions.value.find((o) => o.value === fmtOf(u))?.label ?? ''
function subUrl(u: UserLinks): string {
  const base = absoluteUrl(u.subscription_url)
  return fmtOf(u) === 'auto' ? base : formatUrl(base, fmtOf(u))
}

// 格式选项是单选：再点一次已选中的会得到空值，忽略它（订阅地址总得有一种格式）。
function pickFormat(u: UserLinks, v: unknown) {
  if (typeof v === 'string' && v) fmt.value[u.user_id] = v
}

/** 默认展开的面板：有订阅地址是订阅，否则是第一个入站。 */
const firstKey = (u: UserLinks): string[] => (u.subscription_url ? ['sub'] : u.links.length ? [String(u.links[0].inbound_id)] : [])

// 打开时取一次链接。链接里是用户的凭据：关闭时清掉，不留在响应式状态里。
const result = ref<UserLinks[] | null>(null)
const loading = ref(false)
const error = ref('')
const notice = ref('') // 重置订阅地址之后的说明
const confirmReset = ref<number | null>(null)
const resetting = ref(false)

// 请求序号：关闭、再打开别的用户时，上一次的慢响应回来也不能盖掉当前结果（标题是 B，内容却是别人的订阅）。
let fetchSeq = 0

watch(open, (isOpen) => {
  fetchSeq++
  loading.value = false
  result.value = null
  error.value = ''
  notice.value = ''
  fmt.value = {}
  confirmReset.value = null
  if (isOpen) {
    void fetchLinks()
  }
})

async function fetchLinks() {
  const seq = ++fetchSeq
  loading.value = true
  error.value = ''
  try {
    const links = await fetchShareLinks(props.userIds)
    if (seq === fetchSeq) result.value = links
  } catch (e) {
    if (seq === fetchSeq) error.value = errorText(e)
  } finally {
    if (seq === fetchSeq) loading.value = false
  }
}

// 重置订阅地址：先在原地确认（confirmReset 是待确认的用户）。重置接口不返回新地址，所以重新取一次链接。
async function reset(u: UserLinks) {
  resetting.value = true
  error.value = ''
  const seq = fetchSeq
  try {
    await resetSubscription(u.user_id)
    if (seq !== fetchSeq) return // 重置期间对话框关过了：状态已清，不再往里写
    confirmReset.value = null
    await fetchLinks()
    notice.value = t('share.resetDone', { name: u.name })
  } catch (e) {
    if (seq === fetchSeq) error.value = errorText(e)
  } finally {
    resetting.value = false
  }
}

const allLinks = computed(() => (result.value ?? []).flatMap((u) => u.links.map((l) => l.url)))
/** 导出文件按用户分段：每段一行 "# 用户名"，其后是各入站的链接。 */
const exportText = computed(() =>
  (result.value ?? [])
    .filter((u) => u.links.length)
    .map((u) => [`# ${u.name}`, ...u.links.map((l) => l.url)].join('\n'))
    .join('\n\n') + '\n',
)

function download() {
  const url = URL.createObjectURL(new Blob([exportText.value], { type: 'text/plain;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = 'share-links.txt'
  a.click()
  URL.revokeObjectURL(url)
}
</script>

<template>
  <Dialog v-model:open="open">
    <DialogContent class="flex max-h-[calc(100dvh-2rem)] flex-col sm:max-w-160">
      <!-- pr-8：给右上角的关闭按钮留位置，长标题不会压在它下面 -->
      <DialogHeader class="pr-8">
        <DialogTitle>{{ title }}</DialogTitle>
        <DialogDescription class="sr-only">{{ t('share.dialogDescription') }}</DialogDescription>
      </DialogHeader>

      <!-- 滚动区向两侧、上下各外扩一圈再用内边距补回：焦点光晕不会被滚动区裁掉，版面不变（同 FormDialog） -->
      <div class="-mx-4 -my-1 min-h-0 flex-1 overflow-y-auto px-4 py-1">
        <div v-if="!result" class="flex flex-col gap-3">
          <Notice v-if="error" tone="error">{{ error }}</Notice>
          <div v-else-if="loading" class="flex min-h-20 items-center justify-center"><Spinner class="size-6 text-muted-foreground" /></div>
        </div>

        <div v-else class="flex flex-col gap-4">
          <Notice v-if="notice" tone="success">{{ notice }}</Notice>
          <Notice v-if="error" tone="error">{{ error }}</Notice>
          <p v-if="!allLinks.length" class="text-sm text-muted-foreground">{{ t('share.noLinks') }}</p>
          <div v-for="(u, index) in result" :key="u.user_id" class="flex flex-col gap-2">
            <div v-if="result.length > 1" class="font-medium">{{ u.name }}</div>

            <!-- 默认只展开第一个用户的第一项：全部用户导出时不一次画出几十个二维码，收起的面板也不渲染内容。
                 AccordionContent 自带 overflow-hidden，会把里面控件的焦点光晕裁掉：内容与标题各缩进 px-1（外框 px-2 抵回），给光晕留位置、文字仍与标题对齐。 -->
            <Accordion v-if="u.subscription_url || u.links.length" type="multiple" :default-value="index === 0 ? firstKey(u) : []" class="rounded-lg border px-2">
              <AccordionItem v-if="u.subscription_url" value="sub">
                <AccordionTrigger class="px-1">{{ t('share.subscriptionPanel') }}</AccordionTrigger>
                <AccordionContent class="px-1 pt-1 pb-3 [&_p:not(:last-child)]:mb-0">
                  <div class="flex flex-col gap-3">
                    <Notice v-if="disabledIds?.includes(u.user_id)" tone="warning">{{ t('share.disabledUser') }}</Notice>
                    <!-- 四个按钮在手机宽度下排不下：spacing 大于 0 时是各自独立的按钮，可以换行 -->
                    <ToggleGroup type="single" variant="outline" size="sm" :spacing="1" class="flex-wrap" :model-value="fmtOf(u)" :aria-label="t('share.formatLabel')" @update:model-value="pickFormat(u, $event)">
                      <ToggleGroupItem v-for="o in formatOptions" :key="o.value" :value="o.value">{{ o.label }}</ToggleGroupItem>
                    </ToggleGroup>
                    <QrPanel :value="subUrl(u)" :remark="`${u.name} — ${fmtName(u)}`" :label="t('share.subQr', { name: u.name, format: fmtName(u) })" />
                    <code class="block rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">{{ subUrl(u) }}</code>
                    <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
                    <i18n-t keypath="share.autoHelp" tag="p" scope="global" class="text-xs text-muted-foreground">
                      <template #param><code>format</code></template>
                    </i18n-t>
                    <p class="text-xs text-muted-foreground">{{ t('share.routing') }}</p>
                    <p v-if="u.subscription_url.startsWith('/')" class="text-xs text-muted-foreground">{{ t('share.relative') }}</p>
                    <div class="flex justify-end">
                      <Button type="button" variant="ghost" size="sm" :disabled="resetting" :aria-label="t('share.resetName', { name: u.name })" @click="confirmReset = u.user_id">
                        <RefreshCw data-icon="inline-start" />
                        {{ t('share.reset') }}
                      </Button>
                    </div>
                    <Notice v-if="confirmReset === u.user_id" tone="warning">
                      {{ t('share.resetWarning') }}
                      <div class="mt-2 flex justify-end gap-2">
                        <Button type="button" variant="outline" size="sm" :disabled="resetting" @click="confirmReset = null">{{ t('common.cancel') }}</Button>
                        <Button type="button" variant="destructive" size="sm" :disabled="resetting" @click="reset(u)">
                          <Spinner v-if="resetting" data-icon="inline-start" />
                          {{ t('share.reset') }}
                        </Button>
                      </div>
                    </Notice>
                  </div>
                </AccordionContent>
              </AccordionItem>

              <AccordionItem v-for="l in u.links" :key="l.inbound_id" :value="String(l.inbound_id)">
                <AccordionTrigger class="px-1">
                  <span class="flex min-w-0 flex-wrap items-center gap-2">
                    <Badge variant="secondary">{{ PROTOCOL_LABELS[l.protocol as keyof typeof PROTOCOL_LABELS] ?? l.protocol }}</Badge>
                    <span class="wrap-anywhere">{{ l.inbound_name }}</span>
                    <StatusTag v-if="!l.enabled" tone="warning">{{ t('share.inboundDisabled') }}</StatusTag>
                  </span>
                </AccordionTrigger>
                <AccordionContent class="px-1 pt-1 pb-3 [&_p:not(:last-child)]:mb-0">
                  <div class="flex flex-col gap-3">
                    <QrPanel :value="l.url" :remark="`${u.name} — ${l.inbound_name}`" :label="t('share.linkQr', { name: u.name, inbound: l.inbound_name })" />
                    <code class="block rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">{{ l.url }}</code>
                  </div>
                </AccordionContent>
              </AccordionItem>
            </Accordion>

            <p v-if="!u.links.length" class="text-sm text-muted-foreground">{{ t('share.unbound') }}</p>
          </div>
        </div>
      </div>

      <DialogFooter>
        <div v-if="allLinks.length > 1" class="flex flex-wrap items-center gap-2 sm:mr-auto">
          <CopyButton :text="exportText" />
          <Button type="button" variant="outline" size="sm" @click="download">
            <Download data-icon="inline-start" />
            {{ t('share.download') }}
          </Button>
        </div>
        <Button type="button" @click="open = false">{{ t('common.close') }}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
