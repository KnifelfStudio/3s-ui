<script setup lang="ts">
import { CircleCheck, CircleMinus, CircleX, Stethoscope, TriangleAlert } from '@lucide/vue'
import { computed, type Component } from 'vue'
import { useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import type { DiagFinding, DiagStatus, DiagSubject } from '../api/diagnostics'
import type { Protocol } from '../api/inbounds'
import { useDiagnostics } from '../composables/useDiagnostics'
import { currentLocale, i18n, t, tOr } from '../i18n'
import { sortSubjects, worstStatus } from '../utils/diagnostics'
import { PROTOCOL_LABELS } from '../utils/inbounds'
import { panelRoute, type PanelLink } from '../utils/panelLinks'
import { toneTextClass } from '../utils/tone'
import Notice from './Notice.vue'

/** 点了跳转链接：手机上外层据此收起抽屉。 */
const emit = defineEmits<{ navigate: [] }>()

const router = useRouter()
const { report, running, error, run } = useDiagnostics()

const ICONS: Record<DiagStatus, Component> = { ok: CircleCheck, warn: TriangleAlert, fail: CircleX, skip: CircleMinus }
const TONES: Record<DiagStatus, string> = { ok: 'success', warn: 'warning', fail: 'error', skip: 'default' }

const subjects = computed(() => sortSubjects(report.value?.subjects ?? []))
const noInbounds = computed(() => report.value && !report.value.subjects.some((s) => s.kind === 'inbound'))
const ranAt = computed(() => (report.value ? new Date(report.value.ran_at).toLocaleTimeString(currentLocale()) : ''))

const nameOf = (s: DiagSubject) => (s.kind === 'panel' ? t('diag.panel') : s.name)

// 协议名按页面别处的写法显示（hysteria2 → Hysteria2）。
function params(f: DiagFinding) {
  const protocol = f.params.protocol
  return protocol ? { ...f.params, protocol: PROTOCOL_LABELS[protocol as Protocol] ?? protocol } : f.params
}
const title = (f: DiagFinding) => tOr(`diag.codes.${f.code}.title`, f.code, params(f))
const fix = (f: DiagFinding) => (i18n.global.te(`diag.codes.${f.code}.fix`) ? t(`diag.codes.${f.code}.fix`, params(f)) : '')

function go(link: PanelLink) {
  const to = panelRoute(link)
  if (!to) return
  emit('navigate')
  void router.push(to)
}
</script>

<template>
  <div class="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <Button type="button" :disabled="running" @click="run">
        <Spinner v-if="running" data-icon="inline-start" />
        <Stethoscope v-else data-icon="inline-start" />
        {{ t('diag.run') }}
      </Button>
      <span v-if="report" class="text-xs text-muted-foreground">{{ t('diag.ranAt', { time: ranAt }) }}</span>
    </div>

    <Notice v-if="error" tone="error">{{ error }}</Notice>
    <p v-if="!report" class="text-sm text-muted-foreground">{{ t('diag.intro') }}</p>

    <p v-if="noInbounds" class="text-sm text-muted-foreground">
      {{ t('diag.noInbounds') }}
      <Button type="button" variant="link" size="sm" @click="go({ target: 'new-inbound' })">{{ t('inbounds.create') }}</Button>
    </p>

    <section v-for="s in subjects" :key="`${s.kind}:${s.id}`" class="rounded-lg border">
      <h3 class="flex items-center gap-2 border-b px-3 py-2 font-medium">
        <component :is="ICONS[worstStatus(s.findings)]" class="size-4 shrink-0" :class="toneTextClass(TONES[worstStatus(s.findings)])" aria-hidden="true" />
        <span class="min-w-0 wrap-anywhere">{{ nameOf(s) }}</span>
      </h3>
      <ul class="divide-y">
        <li v-for="(f, i) in s.findings" :key="i" class="flex items-start gap-2 px-3 py-2 text-sm">
          <component :is="ICONS[f.status]" class="mt-0.5 size-4 shrink-0" :class="toneTextClass(TONES[f.status])" role="img" :aria-label="t(`diag.status.${f.status}`)" />
          <div class="min-w-0 flex-1 wrap-anywhere">
            <div>{{ title(f) }}</div>
            <div v-if="fix(f)" class="text-muted-foreground">{{ fix(f) }}</div>
          </div>
          <Button v-if="f.link && panelRoute(f.link)" type="button" variant="outline" size="sm" @click="go(f.link)">{{ t('diag.go') }}</Button>
        </li>
      </ul>
    </section>
  </div>
</template>
