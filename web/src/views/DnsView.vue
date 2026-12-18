<script setup lang="ts">
import { Ellipsis, Plus, RefreshCw, Settings } from '@lucide/vue'
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import type { DnsRule, DnsServer, DnsServerInput } from '../api/dns'
import { errorText } from '../api/errors'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import DnsSettingsDialog from '../components/DnsSettingsDialog.vue'
import FormDialog from '../components/FormDialog.vue'
import Notice from '../components/Notice.vue'
import RuleDialog from '../components/RuleDialog.vue'
import RuleList from '../components/RuleList.vue'
import SectionCard from '../components/SectionCard.vue'
import TagTable from '../components/TagTable.vue'
import TypedFormDialog from '../components/TypedFormDialog.vue'
import { useDns } from '../composables/useDns'
import { t } from '../i18n'
import { dnsCandidates, dnsServerRows, dnsServerUsedBy, summarizeDnsRule, toDnsRuleInput } from '../utils/dns'
import type { FormField, TypedInput } from '../utils/outbounds'
import { draftFrom, reorderErrorText, targetMissing, type RuleDraft } from '../utils/routeRules'

const dns = useDns()
const { servers, catalog, rules, ruleCatalog, settings, outbounds, loaded, loadError } = dns
void dns.load()

// 每次改动都会让核心重启（配置变了），要几秒钟：期间禁用页面上的操作，失败时提示原因。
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

// 服务器。
const serverDialog = ref(false)
const editingServer = ref<DnsServer | null>(null)
function openServer(s: DnsServer | null) {
  editingServer.value = s
  serverDialog.value = true
}
async function saveServer(input: TypedInput, id: number | null) {
  const v = input as DnsServerInput
  if (id === null) await dns.createServer(v)
  else await dns.updateServer(id, v)
}
const candidates = (f: FormField) => dnsCandidates(f, servers.value, outbounds.value, editingServer.value?.id ?? null)
const usedBy = (tag: string) => dnsServerUsedBy(tag, servers.value, rules.value, settings.value)
const editingUsedBy = computed(() => (editingServer.value ? usedBy(editingServer.value.tag) : []))
// 服务器列表的行：内置的 local、FakeIP 开着时的 fakeip（都锁住、没有操作）与自建的。
const serverRows = computed(() => dnsServerRows(catalog.value.builtin, servers.value, catalog.value.types, settings.value.fakeip, usedBy))

// 被引用的删不掉：先按本地数据提示，以服务端的 409 为准（列表可能过时）。
const deleteServerTarget = ref<DnsServer | null>(null)
const deleteServerWarning = computed(() => {
  const list = deleteServerTarget.value ? usedBy(deleteServerTarget.value.tag) : []
  return list.length ? t('dns.deleteServerWarning', { tag: deleteServerTarget.value?.tag ?? '', list: list.join(t('common.listSep')) }) : ''
})
const confirmDeleteServer = () => dns.removeServer(deleteServerTarget.value!.id)

// 规则：与路由规则同一套列表与表单，交给的是 DNS 服务器（FakeIP 开着时含 fakeip）。
const ruleDialog = ref(false)
const editingRule = ref<{ id: number; draft: RuleDraft } | null>(null)
function openRule(r: DnsRule | null) {
  editingRule.value = r ? { id: r.id, draft: draftFrom(r, r.server, ruleCatalog.value) } : null
  ruleDialog.value = true
}
async function saveRule(draft: RuleDraft, id: number | null) {
  const input = toDnsRuleInput(draft, ruleCatalog.value)
  if (id === null) await dns.createRule(input)
  else await dns.updateRule(id, input)
}
const toggleRule = (r: DnsRule, enabled: boolean) =>
  run(async () => {
    try {
      await dns.setRuleEnabled(r.id, enabled)
    } catch (e) {
      await dns.load() // 开关回到服务端的真实状态
      throw e
    }
  })
const moveRule = (from: number, to: number) => run(() => dns.moveRule(from, to), reorderErrorText)
const ruleSubtitle = (r: DnsRule) =>
  summarizeDnsRule(r, ruleCatalog.value) + (targetMissing(r, r.server, settings.value.servers) ? t('dns.missingServer') : '')
const ruleFallback = computed(() => t('dns.fallback', { final: settings.value.final }))
const actionLabels = computed(() => ({ route: t('dns.actions.route'), reject: t('dns.actions.reject') }))

const deleteRuleTarget = ref<DnsRule | null>(null)
const confirmDeleteRule = () => dns.removeRule(deleteRuleTarget.value!.id)

// DNS 设置（兜底服务器、策略、接管与 FakeIP）在对话框里改，保存即生效。
const settingsOpen = ref(false)

// 推荐默认值：替换全部服务器与规则，先确认。
const presetOpen = ref(false)
const presetError = ref('')
async function submitPreset() {
  busy.value = true
  presetError.value = ''
  try {
    await dns.applyPreset()
    presetOpen.value = false
  } catch (e) {
    presetError.value = errorText(e)
  } finally {
    busy.value = false
  }
}
function askPreset() {
  presetError.value = ''
  presetOpen.value = true
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <p class="text-sm text-muted-foreground">{{ t('dns.intro') }}</p>

    <Notice v-if="loadError" tone="error">
      {{ loadError }}
      <template #action>
        <Button type="button" variant="outline" size="sm" @click="dns.load()">{{ t('common.retry') }}</Button>
      </template>
    </Notice>
    <Notice v-if="actionError" tone="error" closable @close="actionError = ''">{{ actionError }}</Notice>

    <template v-if="loaded">
      <SectionCard :title="t('dns.servers')">
        <div class="mb-4 flex flex-wrap items-center gap-2">
          <Button type="button" :disabled="busy" @click="openServer(null)">
            <Plus data-icon="inline-start" />
            {{ t('dns.createServer') }}
          </Button>
          <Button type="button" variant="outline" :disabled="busy" @click="settingsOpen = true">
            <Settings data-icon="inline-start" />
            {{ t('dns.settings') }}
          </Button>
          <!-- 推荐默认值替换的是整页（服务器、规则与这些设置），收进"更多"，免得误点 -->
          <DropdownMenu>
            <DropdownMenuTrigger as-child>
              <Button type="button" variant="outline" :disabled="busy">
                <Ellipsis data-icon="inline-start" />
                {{ t('common.more') }}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" class="w-auto">
              <DropdownMenuItem @select="askPreset">
                <RefreshCw />
                {{ t('dns.preset') }}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        <TagTable :rows="serverRows" :idle-text="t('dns.idle')" :disabled="busy" @edit="openServer" @delete="deleteServerTarget = $event" />
      </SectionCard>

      <SectionCard :title="t('dns.rules')">
        <div class="mb-4 flex flex-wrap items-center gap-2">
          <Button type="button" :disabled="busy" @click="openRule(null)">
            <Plus data-icon="inline-start" />
            {{ t('dns.createRule') }}
          </Button>
        </div>
        <RuleList
          v-if="rules.length"
          :rules="rules"
          :subtitle="ruleSubtitle"
          :busy="busy"
          :fallback="ruleFallback"
          @move="moveRule"
          @toggle="toggleRule"
          @edit="openRule"
          @delete="deleteRuleTarget = $event"
        />
        <p v-else class="text-sm text-muted-foreground">{{ t('dns.empty', { final: settings.final }) }}</p>
      </SectionCard>
    </template>
    <div v-else-if="!loadError" class="flex flex-col gap-3">
      <Skeleton v-for="i in 3" :key="i" class="h-5 w-full" />
    </div>
  </div>

  <TypedFormDialog
    v-model="serverDialog"
    :noun="t('dns.serverNoun')"
    :target="editingServer"
    :catalog="catalog"
    :tag-hint="t('dns.serverTagHint')"
    :candidates="candidates"
    :used-by="editingUsedBy"
    :submit="saveServer"
  />

  <RuleDialog
    v-model="ruleDialog"
    :noun="t('dns.ruleNoun')"
    :target="editingRule"
    :catalog="ruleCatalog"
    :targets="settings.servers"
    :target-label="t('dns.targetLabel')"
    :action-labels="actionLabels"
    :basic-help="t('dns.basicHelp')"
    :advanced-help="t('dns.advancedHelp')"
    :submit="saveRule"
  />

  <DnsSettingsDialog v-model="settingsOpen" :settings="settings" :submit="dns.saveSettings" />

  <ConfirmDeleteDialog :open="deleteServerTarget !== null" :title="t('dns.deleteServerTitle')" :warning="deleteServerWarning" :confirm="confirmDeleteServer" @close="deleteServerTarget = null">
    {{ t('dns.deleteServerText', { tag: deleteServerTarget?.tag ?? '' }) }}
  </ConfirmDeleteDialog>

  <ConfirmDeleteDialog :open="deleteRuleTarget !== null" :title="t('dns.deleteRuleTitle')" :confirm="confirmDeleteRule" @close="deleteRuleTarget = null">
    <template v-if="deleteRuleTarget">{{ t('dns.deleteRuleText', { rule: ruleSubtitle(deleteRuleTarget) }) }}</template>
  </ConfirmDeleteDialog>

  <FormDialog v-model="presetOpen" :title="t('dns.preset')" :description="t('dns.presetIntro')" :busy="busy">
    <div class="flex flex-col gap-3 text-sm">
      <Notice v-if="presetError" tone="error">{{ presetError }}</Notice>
      <ul class="list-disc pl-5">
        <li>{{ t('dns.presetCloudflare') }}</li>
        <li>{{ t('dns.presetGoogle') }}</li>
        <li>{{ t('dns.presetSettings') }}</li>
      </ul>
      <p class="text-muted-foreground">{{ t('dns.presetNote') }}</p>
    </div>
    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="presetOpen = false">{{ t('common.cancel') }}</Button>
      <Button type="button" :disabled="busy" @click="submitPreset">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ t('dns.apply') }}
      </Button>
    </template>
  </FormDialog>
</template>
