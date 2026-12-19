<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from '@/components/ui/accordion'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import CopyButton from './CopyButton.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PanelUpdateDialog from './PanelUpdateDialog.vue'
import SectionCard from './SectionCard.vue'
import StatusTag from './StatusTag.vue'
import { usePanelVersionPolling } from '../composables/usePanelVersion'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { deployText, reasonText, resultText, stageText } from '../utils/panelUpdate'
import { formatDateTime } from '../utils/time'

const { view, loadError, outcome, updating, update, saveRepo } = usePanelVersionPolling()

const latest = computed(() => view.value?.latest ?? null)

// 最近一次结果：关掉之后同一个结果不再显示。正在等更新的结果时由下面的进度与结论代替。
const dismissed = ref('')
const last = computed(() => {
  const l = view.value?.last
  return l && l.at !== dismissed.value && !updating.value && !outcome.value ? l : null
})

const dialog = ref(false)
const submit = () => update(latest.value!.version)
// 页面上的脚本还是旧版本的：成功后要刷新才换上新界面。
const reload = () => location.reload()
const clearOutcome = () => (outcome.value = null)

const repo = ref('')
const repoDirty = computed(() => !!view.value && repo.value.trim() !== view.value.repo)
// 只跟着已保存的仓库变：轮询不覆盖正在填的内容。
watch(
  () => view.value?.repo,
  (r) => r !== undefined && (repo.value = r),
  { immediate: true },
)
const repoBusy = ref(false)
const repoError = ref('')
async function submitRepo() {
  repoBusy.value = true
  repoError.value = ''
  try {
    await saveRepo(repo.value)
  } catch (e) {
    repoError.value = errorText(e)
  } finally {
    repoBusy.value = false
  }
}
</script>

<template>
  <SectionCard :title="t('panelVersion.title')">
    <template v-if="view" #extra>
      <Badge variant="secondary">{{ view.version }}</Badge>
      <Badge variant="secondary">{{ deployText(view.deploy) }}</Badge>
    </template>

    <div class="flex flex-col gap-4">
      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
      <div v-if="!view && !loadError" class="flex flex-col gap-2">
        <Skeleton class="h-4 w-full" />
        <Skeleton class="h-4 w-2/3" />
      </div>

      <template v-if="view">
        <div v-if="updating" class="flex items-center gap-2 text-sm">
          <Spinner />
          <span>{{ view.op ? stageText(view.op.stage, view.op.target) : t('panelVersion.restarting') }}</span>
        </div>
        <Notice v-else-if="outcome === 'ok'" tone="success">
          {{ t('panelVersion.updated', { version: view.version }) }}
          <template #action>
            <Button type="button" variant="outline" size="xs" @click="reload">{{ t('panelVersion.reload') }}</Button>
          </template>
        </Notice>
        <Notice v-else-if="outcome === 'failed' && view.last" tone="error" closable @close="clearOutcome">{{ resultText(view.last) }}</Notice>
        <Notice v-else-if="outcome === 'timeout'" tone="warning" closable @close="clearOutcome">
          <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
          <i18n-t keypath="panelVersion.timeout" tag="span" scope="global">
            <template #status><code>systemctl status cantabox</code></template>
            <template #journal><code>journalctl -u cantabox</code></template>
          </i18n-t>
        </Notice>
        <Notice v-if="last" :tone="last.ok ? 'success' : 'error'" closable @close="dismissed = last.at">
          {{ t('panelVersion.resultAt', { text: resultText(last), time: formatDateTime(last.at) }) }}
        </Notice>

        <Notice v-if="view.check_error" tone="warning">{{ t('panelVersion.checkFailed', { error: view.check_error }) }}</Notice>

        <template v-if="latest">
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
            <span class="wrap-anywhere">
              {{ t('panelVersion.latest', { version: latest.version }) }}
              <template v-if="latest.published_at"> · {{ t('panelVersion.publishedAt', { time: formatDateTime(latest.published_at) }) }}</template>
              <template v-if="latest.asset"> · {{ formatBytes(latest.size) }}</template>
            </span>
            <StatusTag v-if="view.newer" tone="primary">{{ t('panelVersion.newer') }}</StatusTag>
            <StatusTag v-else>{{ t('panelVersion.upToDate') }}</StatusTag>
            <Button v-if="view.newer && view.can_update" type="button" class="ml-auto" :disabled="updating" @click="dialog = true">
              {{ t('panelVersion.updateTo', { version: latest.version }) }}
            </Button>
          </div>
          <p v-if="view.newer && !view.can_update" class="text-sm text-muted-foreground">{{ reasonText(view.reason) }}</p>
        </template>
        <p v-else-if="!view.check_error" class="text-sm text-muted-foreground">{{ t('panelVersion.noRelease') }}</p>

        <template v-if="view.docker_command && view.newer">
          <div class="flex flex-wrap items-center gap-2">
            <code class="min-w-0 flex-1 rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">{{ view.docker_command }}</code>
            <CopyButton :text="view.docker_command" />
          </div>
          <i18n-t keypath="panelVersion.dockerHelp" tag="p" scope="global" class="text-sm text-muted-foreground">
            <template #compose><code>compose.yaml</code></template>
            <template #pull><code>docker compose pull &amp;&amp; docker compose up -d</code></template>
          </i18n-t>
        </template>

        <!-- AccordionContent 自带 overflow-hidden，会把里面控件的焦点光晕裁掉：内容与标题各缩进 px-1（外框 px-2 抵回），给光晕留位置、文字仍与标题对齐。 -->
        <Accordion type="single" collapsible class="rounded-lg border px-2">
          <AccordionItem value="source">
            <AccordionTrigger class="px-1">{{ t('panelVersion.advancedSource') }}</AccordionTrigger>
            <AccordionContent class="px-1 pt-1 pb-3 [&_p:not(:last-child)]:mb-0">
              <form @submit.prevent="submitRepo">
                <FieldGroup>
                  <FormField v-slot="{ id, describedby }" :label="t('panelVersion.repo')" :description="t('panelVersion.repoHint')">
                    <Input :id="id" v-model="repo" :disabled="repoBusy" :aria-describedby="describedby" />
                  </FormField>
                  <Notice v-if="repoError" tone="error">{{ repoError }}</Notice>
                  <div class="flex justify-end">
                    <Button type="submit" :disabled="!repoDirty || repoBusy">
                      <Spinner v-if="repoBusy" data-icon="inline-start" />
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

    <PanelUpdateDialog v-if="latest" v-model="dialog" :from="view?.version ?? ''" :to="latest.version" :submit="submit" />
  </SectionCard>
</template>
