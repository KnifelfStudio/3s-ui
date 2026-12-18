<script setup lang="ts">
// "tag + 类型 + 按类型的参数"的新建与编辑表单，字段按后端的定义渲染：出站（5.1）与 DNS 服务器（5.3）共用。
import { computed, nextTick, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { errorText } from '../api/errors'
import { t } from '../i18n'
import { emptyDraft, fromOutbound, missingRequired, secretsKept, switchType, toInput, type Draft, type DraftValue, type FormField as FieldDef, type FormType, type TypedInput, type TypedItem } from '../utils/outbounds'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import OptionalSelect from './OptionalSelect.vue'
import PasswordInput from './PasswordInput.vue'
import SwitchField from './SwitchField.vue'

const props = defineProps<{
  modelValue: boolean
  /** 对象的叫法，用在标题里，如「出站」「DNS 服务器」。 */
  noun: string
  /** 要编辑的对象；null 表示新建。 */
  target: TypedItem | null
  catalog: { types: FormType[] }
  /** 标签输入框下的说明。 */
  tagHint: string
  /** 引用类字段（outbound、outbounds、member、dns_server）可以选的值。 */
  candidates: (field: FieldDef, draft: Draft<string>) => string[]
  /** 正在编辑的对象被谁引用：被引用时不能改标签（引用按 tag 记录，服务端会以 409 拒绝）。 */
  usedBy: string[]
  /** 保存。抛出的错误显示在对话框里，成功则关闭。 */
  submit: (input: TypedInput, id: number | null) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

const editing = computed(() => props.target !== null)
const draft = ref<Draft<string>>({ tag: '', type: '', values: {} })
const tab = ref('basic')
const busy = ref(false)
const error = ref('')
const formId = useId()

// 打开时把焦点给标签框：对话框自己会把焦点给第一个可聚焦的元素（页签「基础」），所以要等它聚焦之后（nextTick）再抢回来。
// 只在打开后的第一次挂载聚焦：之后用方向键在页签间切换、切回「基础」时标签框重新挂载，不能把焦点从页签上抢走。
let focusPending = false
function focusTag(input: unknown) {
  const el = (input as { $el?: HTMLElement } | null)?.$el
  if (!focusPending || !el) return
  focusPending = false
  void nextTick(() => el.focus())
}

// 每次打开都从头来过：编辑的从对象读出，新建的取第一种类型的空表单。
watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    focusPending = true
    const target = props.target
    const info = props.catalog.types.find((i) => i.type === target?.type) ?? props.catalog.types[0]
    if (info) draft.value = target ? fromOutbound(target, info) : emptyDraft(info)
    tab.value = 'basic'
    error.value = ''
  },
)

const info = computed(() => props.catalog.types.find((i) => i.type === draft.value.type))
const fields = computed(() => (info.value?.fields ?? []).filter((f) => f.advanced === (tab.value === 'advanced')))
const hasAdvanced = computed(() => (info.value?.fields ?? []).some((f) => f.advanced))

function onType(value: unknown) {
  const next = props.catalog.types.find((i) => i.type === value)
  if (next) draft.value = switchType(draft.value, next)
  if (!next?.fields.some((f) => f.advanced)) tab.value = 'basic'
}

const str = (id: string) => (draft.value.values[id] as string | undefined) ?? ''
const list = (id: string) => (draft.value.values[id] as string[] | undefined) ?? []
const set = (id: string, v: DraftValue) => (draft.value.values[id] = v)
// 数字项在草稿里是字符串（提交时才转，见 utils/outbounds 的 toInput）；数字框的模型是 number | null。
const num = (id: string) => (str(id).trim() === '' ? null : Number(str(id)))
const setNum = (id: string, v: number | null) => set(id, v === null ? '' : String(v))
const label = (f: FieldDef) => (f.required || f.kind === 'bool' ? f.label : t('routing.form.optional', { label: f.label }))
// 数字项的说明（缺省值）放在输入框的占位里，不再重复一遍。
const description = (f: FieldDef) => (f.kind === 'outbounds' ? (f.hint ?? t('routing.form.membersHint')) : f.kind === 'number' ? undefined : f.hint)
const items = (f: FieldDef) => props.candidates(f, draft.value).map((c) => ({ label: c, value: c }))

// 缺省选中必须是成员之一：成员里去掉了它就清空（服务端同样会拒绝）。
watch(
  () => draft.value.values.members,
  (members) => {
    const d = draft.value.values.default
    if (Array.isArray(members) && typeof d === 'string' && d && !members.includes(d)) draft.value.values.default = ''
  },
  { deep: true },
)

// 编辑同一类型时只写的值（如 WireGuard 私钥）已存在：留空即保持原值，不算没填。
const keepSecrets = computed(() => secretsKept(draft.value, props.target))
const missing = computed(() => (info.value ? missingRequired(draft.value, info.value, keepSecrets.value) : []))
const masked = (f: FieldDef) => f.kind === 'password' || f.kind === 'secret'
const placeholder = (f: FieldDef) => (f.kind === 'number' ? f.hint : f.kind === 'secret' && keepSecrets.value ? t('routing.form.keepSecret') : undefined)
const canSave = computed(() => !!draft.value.tag.trim() && !missing.value.length)

async function save() {
  if (!info.value) return
  busy.value = true
  error.value = ''
  try {
    await props.submit(toInput(draft.value, info.value), props.target?.id ?? null)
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
          <TabsTrigger value="advanced" :disabled="!hasAdvanced">{{ t('common.advanced') }}</TabsTrigger>
        </TabsList>

        <!-- 两个页签的字段由 tab 筛出来、共用一套渲染，所以内容区只有一块：value 跟着当前页签走（始终是展开的），
             key 让它随页签重建，reka 才会把内容登记到新的页签上（否则页签的 aria-controls 停在旧值）。表单状态都在上面，重建不丢 -->
        <TabsContent :key="tab" :value="tab" class="pt-2">
          <FieldGroup>
            <template v-if="tab === 'basic'">
              <FormField v-slot="{ id }" :label="t('routing.form.type')">
                <Select :model-value="draft.type" :disabled="busy" @update:model-value="onType">
                  <SelectTrigger :id="id" class="w-full"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="i in catalog.types" :key="i.type" :value="i.type">{{ i.name }}</SelectItem>
                  </SelectContent>
                </Select>
              </FormField>
              <FormField v-slot="{ id, describedby }" :label="t('routing.form.tag')" :description="usedBy.length ? t('routing.form.tagInUse', { list: usedBy.join(t('common.listSep')) }) : tagHint">
                <Input :id="id" :ref="focusTag" v-model="draft.tag" maxlength="32" autocomplete="off" :disabled="busy || usedBy.length > 0" :aria-describedby="describedby" />
              </FormField>
            </template>

            <!-- 调用方在新建时追加的项（如 Tor 出站的"同时添加 .onion 规则"）；不属于类型的字段定义，所以不进草稿 -->
            <slot v-if="tab === 'basic'" name="extra" :type="draft.type" :busy="busy" />

            <template v-for="f in fields" :key="`${draft.type}.${f.id}`">
              <SwitchField v-if="f.kind === 'bool'" :model-value="draft.values[f.id] === true" :label="label(f)" :description="f.hint" :disabled="busy" @update:model-value="set(f.id, $event)" />
              <FormField v-else v-slot="{ id, describedby }" :label="label(f)" :description="description(f)">
                <!-- 下拉没有空值：服务端留空取第一个，草稿里早已填成它 -->
                <Select v-if="f.kind === 'select'" :model-value="str(f.id) || undefined" :disabled="busy" @update:model-value="set(f.id, $event as string)">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="o in f.options ?? []" :key="o" :value="o">{{ o }}</SelectItem>
                  </SelectContent>
                </Select>
                <!-- 多选：空数组就是还没选，触发器上显示占位；已选的按选的顺序列出（成员的先后有意义） -->
                <Select v-else-if="f.kind === 'outbounds'" multiple :model-value="list(f.id)" :disabled="busy" @update:model-value="set(f.id, $event as string[])">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue class="data-placeholder:text-muted-foreground" :placeholder="t('routing.form.pick')" /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="c in candidates(f, draft)" :key="c" :value="c">{{ c }}</SelectItem>
                  </SelectContent>
                </Select>
                <!-- 可空的单选（另一个出站、成员、DNS 服务器）：空值用"不指定"一项表示 -->
                <OptionalSelect
                  v-else-if="f.kind === 'outbound' || f.kind === 'member' || f.kind === 'dns_server'"
                  :id="id"
                  :model-value="str(f.id)"
                  :items="items(f)"
                  :empty-label="t('routing.form.unset')"
                  :disabled="busy"
                  :aria-describedby="describedby"
                  @update:model-value="set(f.id, $event)"
                />
                <PasswordInput v-else-if="masked(f)" :id="id" :model-value="str(f.id)" autocomplete="new-password" :placeholder="placeholder(f)" :disabled="busy" :aria-describedby="describedby" @update:model-value="set(f.id, $event)" />
                <NumberInput v-else-if="f.kind === 'number'" :id="id" :model-value="num(f.id)" :placeholder="placeholder(f)" :disabled="busy" :aria-describedby="describedby" @update:model-value="setNum(f.id, $event)" />
                <Input v-else :id="id" :model-value="str(f.id)" autocomplete="off" :disabled="busy" :aria-describedby="describedby" @update:model-value="set(f.id, String($event))" />
              </FormField>
            </template>
          </FieldGroup>
        </TabsContent>
      </Tabs>
    </form>

    <template #footer>
      <!-- 还差哪几项：手机上在按钮上方，宽屏在左边（页脚是反向的列、宽屏变成一行，order 把它放到两种排法里想要的位置） -->
      <p v-if="missing.length" class="order-last text-sm text-muted-foreground sm:order-first sm:mr-auto sm:self-center">{{ t('routing.form.missing', { list: missing.join(t('common.listSep')) }) }}</p>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSave || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ editing ? t('common.save') : t('common.create') }}
      </Button>
    </template>
  </FormDialog>
</template>
