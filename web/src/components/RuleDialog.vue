<script setup lang="ts">
// 规则的新建与编辑表单，条件按后端的定义渲染：路由规则（5.2）与 DNS 规则（5.3）共用，差别只在命中之后交给谁。
import { computed, nextTick, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { errorText } from '../api/errors'
import type { Inbound, ProtocolInfo } from '../api/inbounds'
import type { Condition, RouteAction, RouteRuleCatalog } from '../api/routeRules'
import type { User } from '../api/users'
import { t } from '../i18n'
import { emptyRuleDraft, hasCondition, userItem, userRoutingGaps, usesAdvanced, usesRuleSets, type RuleDraft } from '../utils/routeRules'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'

const props = withDefaults(
  defineProps<{
    modelValue: boolean
    /** 对象的叫法，用在标题里，如「路由规则」「DNS 规则」。 */
    noun: string
    /** 要编辑的规则读出的草稿；null 表示新建。 */
    target: { id: number; draft: RuleDraft } | null
    catalog: RouteRuleCatalog
    /** 命中之后可以交给的出站或 DNS 服务器（内置的在前）。 */
    targets: string[]
    /** 交给谁的下拉框标签，如「出站」「DNS 服务器」。 */
    targetLabel: string
    actionLabels: Record<RouteAction, string>
    /** 「基础」与「高级」标签页上的条件说明（"或"与"且"）。 */
    basicHelp: string
    advancedHelp: string
    inbounds?: Inbound[]
    /** 用户条件的候选（5.5），protocols 用来提示哪些入站上的连接匹配不到用户。只有路由规则有用户条件。 */
    users?: User[]
    protocols?: ProtocolInfo[]
    /** 保存。抛出的错误显示在对话框里，成功则关闭。 */
    submit: (draft: RuleDraft, id: number | null) => Promise<void>
  }>(),
  { inbounds: () => [], users: () => [], protocols: () => [] },
)
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const editing = computed(() => props.target !== null)
const draft = ref<RuleDraft>(emptyRuleDraft(props.catalog))
const tab = ref('basic')
const busy = ref(false)
const error = ref('')
const formId = useId()

// 打开时把焦点给备注框：对话框自己会把焦点给第一个可聚焦的元素（页签「基础」），所以要等它聚焦之后（nextTick）再抢回来。
// 只在打开后的第一次挂载聚焦：之后用方向键在页签间切换、切回「基础」时备注框重新挂载，不能把焦点从页签上抢走。
let focusPending = false
function focusName(input: unknown) {
  const el = (input as { $el?: HTMLElement } | null)?.$el
  if (!focusPending || !el) return
  focusPending = false
  void nextTick(() => el.focus())
}

// 每次打开都从头来过；编辑的规则用到了高级条件时「高级」标签上有个点，免得以为条件丢了。
watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    focusPending = true
    // 拷一份再改：草稿只含字符串与数组，JSON 往返对响应式代理也可靠（structuredClone 不收代理）。
    draft.value = props.target ? (JSON.parse(JSON.stringify(props.target.draft)) as RuleDraft) : emptyRuleDraft(props.catalog)
    tab.value = 'basic'
    error.value = ''
  },
)
const advancedUsed = computed(() => usesAdvanced(draft.value, props.catalog))
const ruleSetsUsed = computed(() => usesRuleSets(draft.value))

const conditions = computed(() => props.catalog.conditions.filter((c) => c.advanced === (tab.value === 'advanced')))
const inboundItems = computed(() => props.inbounds.map((i) => ({ label: i.enabled ? i.name : i.name + t('routing.disabledSuffix'), value: i.id })))
const userItems = computed(() =>
  props.users.map((u) => {
    const i = userItem(u)
    return { label: i.title, value: i.value }
  }),
)
const pickedUsers = computed(() => (draft.value.values.users as number[] | undefined) ?? [])
// 停用、被配额暂停的用户不在服务端配置里：规则照样保存，只是暂时命中不到他们。
const inactivePicked = computed(() =>
  props.users.filter((u) => pickedUsers.value.includes(u.id) && ['disabled', 'exhausted', 'expired'].includes(u.state)).map((u) => u.name),
)
const routingGaps = computed(() => userRoutingGaps(pickedUsers.value, props.users, props.inbounds, props.protocols))

const text = (c: Condition) => (draft.value.values[c.id] as string | undefined) ?? ''
const picked = (c: Condition) => (draft.value.values[c.id] as (string | number)[] | undefined) ?? []
// 多选与文本框的值类型不同（下拉给的是宽泛的联合类型），按条件种类各取所需。
const set = (c: Condition, v: unknown) =>
  (draft.value.values[c.id] = c.kind === 'values' ? ((v as string | null) ?? '') : [...((v as readonly (string | number)[] | null) ?? [])])

const ready = computed(() => hasCondition(draft.value, props.catalog))
const canSave = computed(() => ready.value && (draft.value.action === 'reject' || !!draft.value.target))

async function save() {
  busy.value = true
  error.value = ''
  try {
    await props.submit(draft.value, props.target?.id ?? null)
    emit('update:modelValue', false)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <FormDialog :model-value="modelValue" :title="t(editing ? 'routing.editNoun' : 'routing.createNoun', { noun })" :busy="busy" @update:model-value="emit('update:modelValue', $event)">
    <form :id="formId" class="flex flex-col gap-4" @submit.prevent="save">
      <Notice v-if="error" tone="error">{{ error }}</Notice>

      <Tabs v-model="tab">
        <TabsList class="w-full">
          <TabsTrigger value="basic">{{ t('common.basic') }}</TabsTrigger>
          <TabsTrigger value="advanced">
            {{ t('common.advanced') }}
            <!-- 用到了高级条件的规则：标签上有个点，免得切回基础页以为条件丢了 -->
            <span v-if="advancedUsed" class="size-1.5 rounded-full bg-primary" aria-hidden="true" />
          </TabsTrigger>
        </TabsList>

        <!-- 两个页签的条件由 tab 筛出来、共用一套渲染，所以内容区只有一块（做法同 TypedFormDialog）；表单状态都在 draft 里，重建不丢 -->
        <TabsContent :key="tab" :value="tab" class="pt-2">
          <FieldGroup>
            <template v-if="tab === 'basic'">
              <FormField v-slot="{ id }" :label="t('routing.rule.note')">
                <Input :id="id" :ref="focusName" v-model="draft.name" maxlength="64" autocomplete="off" :disabled="busy" />
              </FormField>
              <!-- 宽屏并排：只有一项（拒绝时没有"交给谁"）就占满一行 -->
              <div class="flex flex-col gap-5 sm:grid sm:auto-cols-fr sm:grid-flow-col">
                <FormField v-slot="{ id }" :label="t('routing.rule.onMatch')">
                  <Select v-model="draft.action" :disabled="busy">
                    <SelectTrigger :id="id" class="w-full"><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="a in catalog.actions" :key="a" :value="a">{{ actionLabels[a] }}</SelectItem>
                    </SelectContent>
                  </Select>
                </FormField>
                <FormField v-if="draft.action === 'route'" v-slot="{ id }" :label="targetLabel">
                  <!-- 目标可能是空的（目录里没有内置项时）：触发器显示占位，而不是一片空白 -->
                  <Select :model-value="draft.target || undefined" :disabled="busy" @update:model-value="draft.target = String($event)">
                    <SelectTrigger :id="id" class="w-full">
                      <SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('routing.form.pick')" />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="o in targets" :key="o" :value="o">{{ o }}</SelectItem>
                    </SelectContent>
                  </Select>
                </FormField>
              </div>
            </template>

            <p class="text-sm text-muted-foreground">{{ tab === 'basic' ? basicHelp : advancedHelp }}</p>

            <template v-for="c in conditions" :key="c.id">
              <!-- 多选：空数组就是没有这个条件，触发器上显示占位；已选的按选的顺序列出，选项里再点一次取消 -->
              <FormField v-if="c.kind === 'inbounds'" v-slot="{ id, describedby }" :label="c.label" :description="c.hint">
                <Select multiple :model-value="picked(c)" :disabled="busy" @update:model-value="set(c, $event)">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby">
                    <SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('routing.form.pick')" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="i in inboundItems" :key="i.value" :value="i.value">{{ i.label }}</SelectItem>
                    <p v-if="!inboundItems.length" class="px-1.5 py-1 text-sm text-muted-foreground">{{ t('routing.rule.noInbounds') }}</p>
                  </SelectContent>
                </Select>
              </FormField>
              <div v-else-if="c.kind === 'users'" class="flex flex-col gap-3">
                <FormField v-slot="{ id, describedby }" :label="c.label" :description="c.hint">
                  <Select multiple :model-value="picked(c)" :disabled="busy" @update:model-value="set(c, $event)">
                    <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby">
                      <SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('routing.form.pick')" />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="u in userItems" :key="u.value" :value="u.value">{{ u.label }}</SelectItem>
                      <p v-if="!userItems.length" class="px-1.5 py-1 text-sm text-muted-foreground">{{ t('routing.rule.noUsers') }}</p>
                    </SelectContent>
                  </Select>
                </FormField>
                <Notice v-if="inactivePicked.length" tone="info">
                  {{ t('routing.rule.inactive', { names: inactivePicked.join(t('common.listSep')) }) }}
                </Notice>
                <Notice v-if="routingGaps.length" tone="warning">
                  {{ t('routing.rule.gaps', { list: routingGaps.join(t('routing.rule.gapSep')) }) }}
                </Notice>
              </div>
              <FormField v-else-if="c.kind === 'options'" v-slot="{ id, describedby }" :label="c.label" :description="c.hint">
                <Select multiple :model-value="picked(c)" :disabled="busy" @update:model-value="set(c, $event)">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby">
                    <SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('routing.form.pick')" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="o in c.options ?? []" :key="o" :value="o">{{ o }}</SelectItem>
                  </SelectContent>
                </Select>
              </FormField>
              <!-- 文字条件：一行或逗号、空白隔开一个值；从一行高起，写多了自己长高 -->
              <FormField v-else v-slot="{ id, describedby }" :label="c.label" :description="c.hint">
                <Textarea :id="id" class="min-h-0 resize-none" :model-value="text(c)" autocomplete="off" spellcheck="false" :disabled="busy" :aria-describedby="describedby" @update:model-value="set(c, String($event))" />
              </FormField>
            </template>

            <Notice v-if="tab === 'basic' && ruleSetsUsed" tone="info">{{ t('routing.rule.ruleSets') }}</Notice>
          </FieldGroup>
        </TabsContent>
      </Tabs>
    </form>

    <template #footer>
      <!-- 还差什么：手机上在按钮上方，宽屏在左边（做法同 TypedFormDialog） -->
      <p v-if="!ready" class="order-last text-sm text-muted-foreground sm:order-first sm:mr-auto sm:self-center">{{ t('routing.rule.needCondition') }}</p>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSave || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ editing ? t('common.save') : t('common.create') }}
      </Button>
    </template>
  </FormDialog>
</template>
