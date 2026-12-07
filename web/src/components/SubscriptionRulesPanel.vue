<script setup lang="ts">
import { Lock, Plus, RotateCcw } from '@lucide/vue'
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { errorText } from '../api/errors'
import * as customApi from '../api/subscriptionCustom'
import type { RuleTarget, SubscriptionRule } from '../api/subscriptionRules'
import { useSubscriptionRules } from '../composables/useSubscriptionRules'
import { t, tOr } from '../i18n'
import { reorderErrorText } from '../utils/routeRules'
import { addableSets, movableRules, ruleLabelKey } from '../utils/subscriptionRules'
import AddRuleSetDialog from './AddRuleSetDialog.vue'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import Notice from './Notice.vue'
import RuleList from './RuleList.vue'
import SavedTextCard from './SavedTextCard.vue'
import SectionCard from './SectionCard.vue'
import SubscriptionTargetSelect from './SubscriptionTargetSelect.vue'

// 设置页「订阅规则管理」标签：自定义规则（最优先，不参与排序）与分流表（启停、去向、顺序、添加规则集、恢复默认）。
// 改动只影响之后拉取的订阅，不碰核心，所以每一步都是立即生效、不需要确认；删除与恢复默认要确认，因为不能撤销。
const { rules, catalog, loaded, loadError, load, add, setTarget, setEnabled, remove, move, reset } = useSubscriptionRules()
void load()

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

type Row = SubscriptionRule & { name: string }
const label = (r: SubscriptionRule) => {
  const { key, params } = ruleLabelKey(r)
  return t(key, params)
}
// 兜底单独放在列表末尾（RuleList 的 fallback 行），不能拖动、不能删，所以不在这个列表里。
const rows = computed<Row[]>(() => movableRules(rules.value).map((r) => ({ ...r, name: label(r) })))
const fallback = computed(() => rules.value.find((r) => r.type === 'MATCH'))

function subtitle(r: Row): string {
  if (r.type === 'RULE-SET') return tOr(`subscriptionRules.sets.${r.value}`, '')
  if (r.type === 'GEOIP') return t('subscriptionRules.geoipNote')
  return t('subscriptionRules.domainNote')
}

const toggle = (r: Row, enabled: boolean) =>
  run(async () => {
    try {
      await setEnabled(r.id, enabled)
    } catch (e) {
      await load() // 开关回到服务端的真实状态
      throw e
    }
  })
const retarget = (r: SubscriptionRule, target: RuleTarget) =>
  run(async () => {
    try {
      await setTarget(r.id, target)
    } catch (e) {
      await load()
      throw e
    }
  })
const shift = (from: number, to: number) => run(() => move(from, to), reorderErrorText)

const addOpen = ref(false)
const available = computed(() => addableSets(catalog.value, rules.value))

const deleteTarget = ref<Row | null>(null)
const resetOpen = ref(false)
</script>

<template>
  <div class="flex flex-col gap-4">
    <SavedTextCard
      :title="t('subscriptionCustom.rules.title')"
      :intro="[t('subscriptionRules.customPriority'), t('subscriptionCustom.rules.intro'), t('subscriptionCustom.rules.syntax')]"
      :label="t('subscriptionCustom.rules.label')"
      :placeholder="'# DOMAIN-SUFFIX,example.com,DIRECT\n# DOMAIN-KEYWORD,ads,REJECT\n# IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n# PROCESS-NAME,Telegram Desktop,PROXY'"
      :saved="t('subscriptionCustom.saved')"
      :load="async () => (await customApi.getCustomRules()).rules"
      :save="async (text) => (await customApi.setCustomRules(text)).rules"
    />

    <SectionCard :title="t('subscriptionRules.title')">
      <template #extra>
        <Button type="button" variant="outline" size="sm" :disabled="busy || !loaded" @click="addOpen = true">
          <Plus data-icon="inline-start" />
          {{ t('subscriptionRules.add') }}
        </Button>
        <Button type="button" variant="outline" size="sm" :disabled="busy || !loaded" @click="resetOpen = true">
          <RotateCcw data-icon="inline-start" />
          {{ t('subscriptionRules.reset') }}
        </Button>
      </template>
      <div class="flex flex-col gap-4">
        <p class="text-sm text-muted-foreground">{{ t('subscriptionRules.intro') }}</p>
        <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
        <Notice v-if="actionError" tone="error" closable @close="actionError = ''">{{ actionError }}</Notice>
        <RuleList
          v-if="loaded"
          :rules="rows"
          :subtitle="subtitle"
          :busy="busy"
          :fallback="t('subscriptionRules.fallbackNote')"
          :editable="false"
          @move="shift"
          @toggle="toggle"
          @delete="deleteTarget = $event"
        >
          <template #extra="{ rule }">
            <SubscriptionTargetSelect :model-value="rule.target" :name="rule.name" :disabled="busy" @update:model-value="retarget(rule, $event)" />
          </template>
          <template v-if="fallback" #fallback>
            <Lock class="mr-2 size-4 text-muted-foreground" :aria-label="t('subscriptionRules.locked')" />
            <SubscriptionTargetSelect :model-value="fallback.target" :name="label(fallback)" :disabled="busy" @update:model-value="retarget(fallback, $event)" />
          </template>
        </RuleList>
        <div v-else-if="!loadError" class="flex flex-col gap-3">
          <Skeleton v-for="i in 3" :key="i" class="h-5 w-full" />
        </div>
      </div>
    </SectionCard>
  </div>

  <AddRuleSetDialog v-model="addOpen" :available="available" :add="add" />

  <ConfirmDeleteDialog :open="deleteTarget !== null" :title="t('subscriptionRules.deleteTitle')" :confirm="() => remove(deleteTarget!.id)" @close="deleteTarget = null">
    <template v-if="deleteTarget">{{ t('subscriptionRules.deleteText', { rule: deleteTarget.name }) }}</template>
  </ConfirmDeleteDialog>

  <ConfirmDeleteDialog :open="resetOpen" :title="t('subscriptionRules.resetTitle')" :action="t('subscriptionRules.resetAction')" :confirm="reset" @close="resetOpen = false">
    {{ t('subscriptionRules.resetText') }}
  </ConfirmDeleteDialog>
</template>
