<script setup lang="ts">
import { ArrowLeftRight, RefreshCw, Trash2, Undo2, Upload, X } from '@lucide/vue'
import { computed, reactive, ref, watch } from 'vue'
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from '@/components/ui/accordion'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import * as api from '../api/core'
import { errorText } from '../api/errors'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import CoreVersionDialog from './CoreVersionDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import { useCoreVersions } from '../composables/useCoreVersions'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { formatDateTime } from '../utils/time'
import { dangerGhostClass } from '../utils/tone'
import {
  OFFICIAL_REPO,
  canDelete,
  installBlocker,
  opProgressText,
  resultText,
  sourceText,
  splitVersionId,
  visibleReleases,
} from '../utils/coreVersions'

const { view, loadError, releases, releasesLoading, releasesError, loadReleases, saveSource, start, remove } = useCoreVersions()

const managed = computed(() => !!view.value && !view.value.custom_path)
const busy = computed(() => !!view.value?.op)
const current = computed(() => view.value?.installed.find((v) => v.id === view.value?.current) ?? null)
const previous = computed(() => view.value?.installed.find((v) => v.id === view.value?.previous) ?? null)

// 最近一次结果：关掉之后同一个结果不再显示，新的结果出来再显示。
const dismissed = ref('')
const last = computed(() => {
  const l = view.value?.last
  return l && l.finished_at !== dismissed.value ? l : null
})

// 确认对话框：一个实例，按要做的操作填内容。
const dialog = reactive({
  open: false,
  title: '',
  summary: '',
  stats: null as boolean | null,
  official: false,
  submit: (async () => {}) as (accept: boolean) => Promise<void>,
})
function ask(title: string, summary: string, stats: boolean | null, submit: (accept: boolean) => Promise<api.CoreVersions>, official = false) {
  Object.assign(dialog, { open: true, title, summary, stats, official, submit: (a: boolean) => start(submit(a)) })
}

function askSwitch(v: api.InstalledVersion) {
  ask(t('coreVersions.askSwitch'), t('coreVersions.askSwitchText', { version: v.version, source: sourceText(v.source) }), v.v2ray_api, (a) => api.switchCoreVersion(v.id, a))
}
function askRollback() {
  const p = previous.value
  if (p) ask(t('coreVersions.askRollback'), t('coreVersions.askRollbackText', { version: p.version, source: sourceText(p.source) }), p.v2ray_api, (a) => api.rollbackCore(a))
}
// 隐藏的文件框只用来选文件（不自动上传）：真正的上传在确认之后，由确认对话框发起。
const fileInput = ref<HTMLInputElement>()
const file = ref<File | null>(null)
function pickFile(e: Event) {
  const input = e.target as HTMLInputElement
  const picked = input.files?.[0]
  input.value = '' // 清掉再选同一个文件也会触发 change；重选就换掉，不累加
  if (picked) file.value = picked
}
function askUpload() {
  const f = file.value
  if (!f) return
  ask(t('coreVersions.askUpload'), t('coreVersions.askUploadText', { name: f.name, size: formatBytes(f.size) }), null, async (a) => {
    const v = await api.uploadCore(f, a)
    file.value = null
    return v
  })
}
function askInstall(rel: api.CoreRelease) {
  const repo = releases.value?.repo ?? ''
  ask(t('coreVersions.askInstall'), t('coreVersions.askInstallText', { repo, version: rel.version }), null, (a) => api.installCoreVersion(rel.version, a), repo === OFFICIAL_REPO)
}

// 删除不运行程序，只确认一次。deleting 不在关闭时清空：对话框淡出时内容还要渲染。
const deleting = ref<api.InstalledVersion | null>(null)
const deleteOpen = ref(false)
function askDelete(v: api.InstalledVersion) {
  deleting.value = v
  deleteOpen.value = true
}

// 从 GitHub 安装：展开时才取列表。
const panel = ref<string[]>([])
watch(panel, (open) => {
  if (open.includes('github') && !releases.value && !releasesLoading.value) void loadReleases()
})
const showPrerelease = ref(false)
const shown = computed(() => (releases.value ? visibleReleases(releases.value.releases, showPrerelease.value).slice(0, 10) : []))

const OFFICIAL_ASSET = 'sing-box-{version}-{os}-{arch}.tar.gz'
const source = reactive<api.ReleaseSource>({ repo: '', asset: '' })
watch(releases, (r) => r && Object.assign(source, { repo: r.repo, asset: r.asset }), { immediate: true })
const sourceDirty = computed(() => !!releases.value && (source.repo !== releases.value.repo || source.asset !== releases.value.asset))
const sourceBusy = ref(false)
const sourceError = ref('')
async function submitSource() {
  sourceBusy.value = true
  sourceError.value = ''
  try {
    await saveSource({ ...source })
  } catch (e) {
    sourceError.value = errorText(e)
  } finally {
    sourceBusy.value = false
  }
}
</script>

<template>
  <SectionCard :title="t('coreVersions.title')">
    <template v-if="current" #extra>
      <Badge variant="secondary">{{ current.version }}</Badge>
      <StatusTag :tone="current.v2ray_api ? 'success' : 'warning'">
        {{ current.v2ray_api ? t('coreVersions.withStats') : t('coreVersions.withoutStats') }}
      </StatusTag>
    </template>

    <div class="flex flex-col gap-4">
      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
      <div v-if="!view && !loadError" class="flex flex-col gap-2">
        <Skeleton class="h-4 w-full" />
        <Skeleton class="h-4 w-2/3" />
      </div>

      <template v-if="view">
        <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
        <Notice v-if="!managed" tone="info">
          <i18n-t keypath="coreVersions.customPath" tag="span" scope="global">
            <template #path><code class="wrap-anywhere">{{ view.custom_path }}</code></template>
          </i18n-t>
        </Notice>
        <Notice v-else-if="!current" tone="info">
          <i18n-t keypath="coreVersions.notAdopted" tag="span" scope="global">
            <template #path><code>core/sing-box</code></template>
          </i18n-t>
        </Notice>

        <div v-if="view.op" class="flex items-center gap-2 text-sm">
          <Spinner />
          <span>{{ opProgressText(view.op) }}</span>
        </div>
        <Notice v-else-if="last" :tone="last.ok ? 'success' : 'error'" closable @close="dismissed = last.finished_at">{{ resultText(last) }}</Notice>

        <div v-if="view.installed.length">
          <div class="mb-1 text-sm font-medium">{{ t('coreVersions.installed', { n: view.keep }) }}</div>
          <!-- 内容与操作两栏：手机上也放得下，不用横向滚动 -->
          <ul class="divide-y">
            <li v-for="v in view.installed" :key="v.id" class="flex items-center justify-between gap-3 py-2">
              <div class="flex min-w-0 flex-col gap-1">
                <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span class="wrap-anywhere">{{ v.version }}</span>
                  <span class="text-muted-foreground wrap-anywhere">{{ splitVersionId(v.id).build }}</span>
                  <StatusTag v-if="v.id === view.current" tone="primary">{{ t('coreVersions.current') }}</StatusTag>
                  <StatusTag v-else-if="v.id === view.previous">{{ t('coreVersions.previous') }}</StatusTag>
                  <StatusTag :tone="v.v2ray_api ? 'success' : 'warning'">{{ v.v2ray_api ? t('coreVersions.stats') : t('coreVersions.noStats') }}</StatusTag>
                </div>
                <div class="text-sm text-muted-foreground wrap-anywhere">{{ sourceText(v.source) }} · {{ formatDateTime(v.installed_at) }} · {{ formatBytes(v.size) }}</div>
              </div>
              <div class="flex shrink-0 items-center gap-1">
                <Button
                  v-if="v.id !== view.current"
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  :disabled="busy || !managed"
                  :title="t('coreVersions.switchTo', { version: v.version })"
                  :aria-label="t('coreVersions.switchTo', { version: v.version })"
                  @click="askSwitch(v)"
                >
                  <ArrowLeftRight />
                </Button>
                <Button
                  v-if="canDelete(v.id, view.current, view.previous)"
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  :class="dangerGhostClass"
                  :disabled="busy"
                  :title="t('common.delete')"
                  :aria-label="t('common.delete')"
                  @click="askDelete(v)"
                >
                  <Trash2 />
                </Button>
              </div>
            </li>
          </ul>
        </div>

        <!-- AccordionContent 自带 overflow-hidden，会把里面控件的焦点光晕裁掉：内容与标题各缩进 px-1（外框 px-2 抵回），给光晕留位置、文字仍与标题对齐。 -->
        <Accordion v-if="managed" v-model="panel" type="multiple" class="rounded-lg border px-2">
          <AccordionItem value="upload">
            <AccordionTrigger class="px-1">{{ t('coreVersions.uploadTitle') }}</AccordionTrigger>
            <AccordionContent class="px-1 pt-1 pb-3 [&_p:not(:last-child)]:mb-0">
              <div class="flex flex-col gap-3">
                <i18n-t keypath="coreVersions.uploadHelp" tag="p" scope="global" class="text-sm text-muted-foreground">
                  <template #flag><code>with_v2ray_api</code></template>
                  <template #make><code>make core</code></template>
                  <template #env><code>SING_BOX_VERSION=</code></template>
                  <template #path><code>.tools/sing-box/sing-box</code></template>
                  <template #tgz><code>.tar.gz</code></template>
                </i18n-t>
                <div class="flex flex-wrap items-center gap-2">
                  <input ref="fileInput" type="file" hidden @change="pickFile" />
                  <Button type="button" variant="outline" :disabled="busy" @click="fileInput?.click()">
                    <Upload data-icon="inline-start" />
                    {{ t('coreVersions.uploadLabel') }}
                  </Button>
                  <template v-if="file">
                    <span class="wrap-anywhere">{{ file.name }}</span>
                    <span class="text-sm text-muted-foreground">{{ formatBytes(file.size) }}</span>
                    <Button type="button" variant="ghost" size="icon-xs" :disabled="busy" :title="t('common.delete')" :aria-label="t('common.delete')" @click="file = null">
                      <X />
                    </Button>
                  </template>
                </div>
                <div class="flex justify-end">
                  <Button type="button" :disabled="!file || busy" @click="askUpload">{{ t('coreVersions.uploadAndSwitch') }}</Button>
                </div>
              </div>
            </AccordionContent>
          </AccordionItem>

          <AccordionItem value="github">
            <AccordionTrigger class="px-1">{{ t('coreVersions.githubTitle') }}</AccordionTrigger>
            <AccordionContent class="px-1 pt-1 pb-3 [&_p:not(:last-child)]:mb-0">
              <div class="flex flex-col gap-3">
                <div v-if="releasesLoading && !releases" class="flex flex-col gap-2">
                  <Skeleton class="h-4 w-full" />
                  <Skeleton class="h-4 w-2/3" />
                </div>
                <Notice v-if="releasesError" tone="error">{{ releasesError }}</Notice>
                <template v-if="releases">
                  <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
                    <i18n-t keypath="coreVersions.source" tag="span" scope="global" class="wrap-anywhere">
                      <template #repo><code>{{ releases.repo }}</code></template>
                      <template #platform>{{ releases.os }}/{{ releases.arch }}</template>
                    </i18n-t>
                    <div class="ml-auto flex items-center gap-4">
                      <label class="flex items-center gap-2 text-sm">
                        <Switch v-model="showPrerelease" size="sm" />
                        {{ t('coreVersions.showPrerelease') }}
                      </label>
                      <Button type="button" variant="ghost" size="icon-sm" :title="t('common.refresh')" :aria-label="t('common.refresh')" :disabled="releasesLoading" @click="loadReleases">
                        <Spinner v-if="releasesLoading" />
                        <RefreshCw v-else />
                      </Button>
                    </div>
                  </div>
                  <Notice v-if="releases.repo === OFFICIAL_REPO" tone="warning">
                    <i18n-t keypath="coreVersions.officialWarning" tag="span" scope="global">
                      <template #flag><code>with_v2ray_api</code></template>
                    </i18n-t>
                  </Notice>
                  <Notice v-if="releases.error" tone="warning">{{ t('coreVersions.releasesError', { error: releases.error }) }}</Notice>
                  <ul v-if="shown.length" class="divide-y">
                    <li v-for="rel in shown" :key="rel.tag" class="flex items-center justify-between gap-3 py-2">
                      <div class="flex min-w-0 flex-col gap-1">
                        <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                          <span class="wrap-anywhere">{{ rel.version }}</span>
                          <StatusTag v-if="rel.prerelease" tone="warning">{{ t('coreVersions.prerelease') }}</StatusTag>
                          <StatusTag v-if="rel.installed">{{ t('coreVersions.installedChip') }}</StatusTag>
                          <StatusTag v-else-if="rel.newer" tone="primary">{{ t('coreVersions.newer') }}</StatusTag>
                        </div>
                        <div class="text-sm text-muted-foreground wrap-anywhere">
                          {{ rel.published_at ? formatDateTime(rel.published_at) : '' }}
                          <template v-if="installBlocker(rel, releases.os, releases.arch)"> · {{ installBlocker(rel, releases.os, releases.arch) }}</template>
                          <template v-else> · {{ formatBytes(rel.size) }}</template>
                        </div>
                      </div>
                      <Button type="button" variant="outline" size="sm" class="shrink-0" :disabled="busy || !!installBlocker(rel, releases.os, releases.arch)" @click="askInstall(rel)">
                        {{ t('coreVersions.install') }}
                      </Button>
                    </li>
                  </ul>
                  <p v-else-if="!releases.error" class="text-sm text-muted-foreground">{{ t('coreVersions.noReleases') }}</p>

                  <!-- 里面是输入框：外层 AccordionContent 已留了 px-1，这一层再各缩进 px-1，同样给焦点光晕留位置 -->
                  <Accordion type="single" collapsible>
                    <AccordionItem value="source">
                      <AccordionTrigger class="px-1">{{ t('coreVersions.advancedSource') }}</AccordionTrigger>
                      <AccordionContent class="px-1 pt-1 pb-3 [&_p:not(:last-child)]:mb-0">
                        <form @submit.prevent="submitSource">
                          <FieldGroup>
                            <FormField v-slot="{ id, describedby }" :label="t('coreVersions.repo')" :description="t('coreVersions.repoHint')">
                              <Input :id="id" v-model="source.repo" placeholder="SagerNet/sing-box" :disabled="sourceBusy" :aria-describedby="describedby" />
                            </FormField>
                            <FormField
                              v-slot="{ id, describedby }"
                              :label="t('coreVersions.asset')"
                              :description="t('coreVersions.assetHint', { v: '{version}', os: '{os}', arch: '{arch}' })"
                            >
                              <Input :id="id" v-model="source.asset" :placeholder="OFFICIAL_ASSET" :disabled="sourceBusy" :aria-describedby="describedby" />
                            </FormField>
                            <Notice v-if="sourceError" tone="error">{{ sourceError }}</Notice>
                            <div class="flex flex-wrap items-center justify-between gap-2">
                              <Button type="button" variant="outline" :disabled="sourceBusy" @click="Object.assign(source, { repo: OFFICIAL_REPO, asset: OFFICIAL_ASSET })">
                                {{ t('coreVersions.restoreOfficial') }}
                              </Button>
                              <Button type="submit" :disabled="!sourceDirty || sourceBusy">
                                <Spinner v-if="sourceBusy" data-icon="inline-start" />
                                {{ t('common.save') }}
                              </Button>
                            </div>
                          </FieldGroup>
                        </form>
                      </AccordionContent>
                    </AccordionItem>
                  </Accordion>
                </template>
              </div>
            </AccordionContent>
          </AccordionItem>
        </Accordion>

        <div v-if="managed && previous" class="flex justify-end">
          <Button type="button" variant="outline" :disabled="busy" @click="askRollback">
            <Undo2 data-icon="inline-start" />
            {{ t('coreVersions.rollbackTo', { version: previous.version }) }}
          </Button>
        </div>
      </template>
    </div>

    <CoreVersionDialog
      v-model="dialog.open"
      :title="dialog.title"
      :summary="dialog.summary"
      :stats="dialog.stats"
      :official="dialog.official"
      :submit="dialog.submit"
    />

    <ConfirmDeleteDialog :open="deleteOpen" :title="t('coreVersions.deleteTitle')" :confirm="() => remove(deleting!.id)" @close="deleteOpen = false">
      <template v-if="deleting">{{ t('coreVersions.deleteText', { version: deleting.version, source: sourceText(deleting.source) }) }}</template>
    </ConfirmDeleteDialog>
  </SectionCard>
</template>
