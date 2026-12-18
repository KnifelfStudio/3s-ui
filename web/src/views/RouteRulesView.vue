<script setup lang="ts">
import { Plus, Settings } from '@lucide/vue'
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { errorText } from '../api/errors'
import type { RouteRule } from '../api/routeRules'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import Notice from '../components/Notice.vue'
import RouteSettingsDialog from '../components/RouteSettingsDialog.vue'
import RuleDialog from '../components/RuleDialog.vue'
import RuleList from '../components/RuleList.vue'
import SectionCard from '../components/SectionCard.vue'
import { useRouteRules } from '../composables/useRouteRules'
import { t } from '../i18n'
import { fromRule, reorderErrorText, summarizeRule, targetMissing, toRuleInput, type RuleDraft } from '../utils/routeRules'

const { rules, catalog, settings, inbounds, users, protocols, loaded, loadError, load, create, update, setEnabled, remove, move, saveFinal } = useRouteRules()
void load()

const dialogOpen = ref(false)
const editing = ref<{ id: number; draft: RuleDraft } | null>(null)

function openCreate() {
  editing.value = null
  dialogOpen.value = true
}
function openEdit(r: RouteRule) {
  editing.value = { id: r.id, draft: fromRule(r, catalog.value) }
  dialogOpen.value = true
}
async function save(draft: RuleDraft, id: number | null) {
  const input = toRuleInput(draft, catalog.value)
  if (id === null) await create(input)
  else await update(id, input)
}

// 每次改动都会让核心重启（配置变了），要几秒钟：期间禁用列表上的操作，失败时提示原因。
const busy = ref(false)
const actionError = ref('')

async function run(action: () => Promise<void>, describe: (e: unknown) => string = errorText) {
  busy.value = true
  actionError.value = ''
  try {
    await action()
  } catch (e) {
    actionError.value = describe(e)
  } finally {
    busy.value = false
  }
}

const toggle = (r: RouteRule, enabled: boolean) =>
  run(async () => {
    try {
      await setEnabled(r.id, enabled)
    } catch (e) {
      await load() // 开关回到服务端的真实状态
      throw e
    }
  })
const shift = (from: number, to: number) => run(() => move(from, to), reorderErrorText)

const deleteTarget = ref<RouteRule | null>(null)
const confirmDelete = () => remove(deleteTarget.value!.id)

// 路由设置（兜底出站：没有规则命中的流量去哪里）在对话框里改，保存即生效。
const settingsOpen = ref(false)

const subtitle = (r: RouteRule) =>
  summarizeRule(r, catalog.value, inbounds.value, users.value) + (targetMissing(r, r.outbound, settings.value.outbounds) ? t('routeRules.missingOutbound') : '')
const fallback = computed(() => t('routeRules.fallback', { final: settings.value.final }))
const actionLabels = computed(() => ({ route: t('routeRules.actions.route'), reject: t('routeRules.actions.reject') }))
</script>

<template>
  <div class="flex flex-col gap-4">
    <p class="text-sm text-muted-foreground">{{ t('routeRules.intro') }}</p>

    <Notice v-if="loadError" tone="error">
      {{ loadError }}
      <template #action>
        <Button type="button" variant="outline" size="sm" @click="load()">{{ t('common.retry') }}</Button>
      </template>
    </Notice>
    <Notice v-if="actionError" tone="error" closable @close="actionError = ''">{{ actionError }}</Notice>

    <SectionCard v-if="loaded">
      <div class="mb-4 flex flex-wrap items-center gap-2">
        <Button type="button" :disabled="busy" @click="openCreate">
          <Plus data-icon="inline-start" />
          {{ t('routeRules.create') }}
        </Button>
        <Button type="button" variant="outline" :disabled="busy" @click="settingsOpen = true">
          <Settings data-icon="inline-start" />
          {{ t('routeRules.settings') }}
        </Button>
      </div>

      <RuleList
        v-if="rules.length"
        :rules="rules"
        :subtitle="subtitle"
        :busy="busy"
        :fallback="fallback"
        @move="shift"
        @toggle="toggle"
        @edit="openEdit"
        @delete="deleteTarget = $event"
      />
      <p v-else class="text-sm text-muted-foreground">{{ t('routeRules.empty', { final: settings.final }) }}</p>
    </SectionCard>
    <div v-else-if="!loadError" class="flex flex-col gap-3">
      <Skeleton v-for="i in 3" :key="i" class="h-5 w-full" />
    </div>
  </div>

  <RuleDialog
    v-model="dialogOpen"
    :noun="t('routeRules.noun')"
    :target="editing"
    :catalog="catalog"
    :targets="settings.outbounds"
    :target-label="t('routeRules.targetLabel')"
    :action-labels="actionLabels"
    :basic-help="t('routeRules.basicHelp')"
    :advanced-help="t('routeRules.advancedHelp')"
    :inbounds="inbounds"
    :users="users"
    :protocols="protocols"
    :submit="save"
  />

  <RouteSettingsDialog v-model="settingsOpen" :final="settings.final" :outbounds="settings.outbounds" :submit="saveFinal" />

  <ConfirmDeleteDialog :open="deleteTarget !== null" :title="t('routeRules.deleteTitle')" :confirm="confirmDelete" @close="deleteTarget = null">
    <template v-if="deleteTarget">{{ t('routeRules.deleteText', { rule: subtitle(deleteTarget) }) }}</template>
  </ConfirmDeleteDialog>
</template>
