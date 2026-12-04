<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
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
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { useCoreTemplate } from '../composables/useCoreTemplate'
import { t } from '../i18n'
import { checkTemplate, formatTemplate, MANAGED_KEYS } from '../utils/coreTemplate'
import { toneTextClass } from '../utils/tone'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'

const { saved, error, saving, save } = useCoreTemplate()

// 草稿：已保存的值一到（或保存成功）就同步过来；"有改动"就是草稿与它不同。保存失败时 saved 不变，所以仍是有改动。
const draft = ref('')
watch(
  saved,
  (s) => {
    if (s !== null) draft.value = s
  },
  { immediate: true },
)
const dirty = computed(() => saved.value !== null && draft.value.trim() !== saved.value)

const problem = computed(() => checkTemplate(draft.value))
const problemText = computed(() => {
  const p = problem.value
  if (!p) return ''
  if (p.kind === 'syntax') return t('coreTemplate.problems.syntax', { message: p.message })
  if (p.kind === 'managedKey') return t('coreTemplate.problems.managedKey', { key: p.key })
  return t('coreTemplate.problems.notObject')
})

const example = '{\n  "ntp": {\n    "enabled": true,\n    "server": "time.apple.com"\n  }\n}'
const managedKeys = MANAGED_KEYS.join(', ')

const notice = ref('')
const confirming = ref(false)
const problemId = useId()

const format = () => (draft.value = formatTemplate(draft.value))

async function confirm() {
  notice.value = ''
  if (await save(draft.value)) notice.value = t('coreTemplate.saved')
  confirming.value = false
}

// 取消、Esc 都走这里；请求在途时不关，免得用户以为已经取消、其实重启仍在继续。
function onOpenChange(open: boolean) {
  if (!open && !saving.value) confirming.value = false
}
</script>

<template>
  <SectionCard :title="t('coreTemplate.title')">
    <div class="flex flex-col gap-4">
      <div class="flex flex-col gap-2 text-sm text-muted-foreground">
        <p>{{ t('coreTemplate.intro') }}</p>
        <p>{{ t('coreTemplate.managed', { keys: managedKeys }) }}</p>
      </div>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-if="notice && !dirty" tone="success" closable @close="notice = ''">{{ notice }}</Notice>
      <div v-if="saved === null && !error" class="flex flex-col gap-3">
        <Skeleton v-for="i in 6" :key="i" class="h-5 w-full" />
      </div>
      <template v-else-if="saved !== null">
        <!-- JSON 要按缩进看才对得齐，所以用等宽字体（与日志页一致）；行数随内容长，到上限后自己滚动 -->
        <Textarea
          v-model="draft"
          class="max-h-150 min-h-64 font-mono"
          :placeholder="example"
          :disabled="saving"
          spellcheck="false"
          :aria-label="t('coreTemplate.label')"
          :aria-invalid="problem ? true : undefined"
          :aria-describedby="problemId"
        />
        <p :id="problemId" class="min-h-6 text-sm" :class="problemText ? toneTextClass('error') : 'text-muted-foreground'" role="status">
          {{ problemText || (draft.trim() ? t('coreTemplate.valid') : t('coreTemplate.empty')) }}
        </p>
        <div class="flex flex-wrap items-center gap-2">
          <Button type="button" :disabled="!dirty || !!problem" @click="confirming = true">{{ t('common.save') }}</Button>
          <Button type="button" variant="outline" :disabled="!draft.trim() || !!problem || saving" @click="format">{{ t('coreTemplate.format') }}</Button>
          <Button type="button" variant="outline" :disabled="!draft || saving" @click="draft = ''">{{ t('coreTemplate.clear') }}</Button>
          <span class="text-sm text-muted-foreground">{{ t('coreTemplate.saveHint') }}</span>
        </div>
      </template>
    </div>
  </SectionCard>

  <AlertDialog :open="confirming" @update:open="onOpenChange">
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{{ t('coreTemplate.restartTitle') }}</AlertDialogTitle>
        <AlertDialogDescription>
          <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
          <i18n-t keypath="coreTemplate.restartText" tag="span" scope="global">
            <template #restart><strong>{{ t('coreTemplate.restartCore') }}</strong></template>
          </i18n-t>
        </AlertDialogDescription>
      </AlertDialogHeader>
      <AlertDialogFooter>
        <AlertDialogCancel :disabled="saving">{{ t('common.cancel') }}</AlertDialogCancel>
        <!-- 不用 AlertDialogAction：它一点就关，而这里要等保存结束再关。 -->
        <Button type="button" :disabled="saving" @click="confirm">
          <Spinner v-if="saving" data-icon="inline-start" />
          {{ t('coreTemplate.restartSubmit') }}
        </Button>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
