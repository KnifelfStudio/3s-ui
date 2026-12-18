<script setup lang="ts">
import { ChevronRight, Ellipsis, Plus, RefreshCw, Search, X } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { toast } from 'vue-sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { errorText } from '../api/errors'
import type { Inbound, InboundInput, Protocol } from '../api/inbounds'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import DataTable from '../components/DataTable.vue'
import EnableSwitch from '../components/EnableSwitch.vue'
import InboundBoundUsers from '../components/InboundBoundUsers.vue'
import InboundDialog from '../components/InboundDialog.vue'
import InboundHealthBanner from '../components/InboundHealthBanner.vue'
import Notice from '../components/Notice.vue'
import RowActions from '../components/RowActions.vue'
import SectionCard from '../components/SectionCard.vue'
import StatStrip from '../components/StatStrip.vue'
import StatusTag from '../components/StatusTag.vue'
import { useHealth } from '../composables/useHealth'
import { useInboundUsage } from '../composables/useInboundUsage'
import { useInbounds } from '../composables/useInbounds'
import { useIsMobile } from '../composables/useMediaQuery'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { healthById, healthDetail, stateChip } from '../utils/health'
import { boundUsers, countInbounds, lacksUsers, filterInbounds, trafficTotals, type InboundFilterState, type InboundHealthMap } from '../utils/inboundList'
import { deleteInboundErrorText, inboundHost, PROTOCOL_LABELS, summarize, tlsLabel, TRANSPORT_LABELS } from '../utils/inbounds'

const route = useRoute()
const router = useRouter()
const { inbounds, protocols, certs, nodeHost, loaded, loadError, load, create, update, setEnabled, remove } = useInbounds()
const firstLoad = load()

// 端口状态：后台定时检查，这里只读结果。启停、编辑之后核心要重启，下一轮检查会先等它起来。
const { report, loadError: healthError, checking, recheckError, recheck } = useHealth()
// 没有检查结果（核心没运行、还没检查过）是 null：统计带上"端口异常"显示"—"，而不是 0。
const health = computed<InboundHealthMap>(() => (report.value?.available ? healthById(report.value) : null))
// 停用的入站不检查；无法检测不是故障，只在悬停时说明原因。
const healthOf = (inb: Inbound) => (inb.enabled ? health.value?.get(inb.id) : undefined)

// 绑定的用户与本周期流量来自用户数据，取不到时用户数、展开的列表与流量合计显示"—"，不影响入站本身。
const { users, usersFailed, traffic, trafficFailed } = useInboundUsage()
const boundByInbound = computed(() => (users.value ? new Map(inbounds.value.map((i) => [i.id, boundUsers(users.value!, i.id)])) : null))
const boundOf = (inb: Inbound) => boundByInbound.value?.get(inb.id) ?? null

const isMobile = useIsMobile()
const actionProps = (inb: Inbound) => ({ name: inb.name, enabled: inb.enabled, loading: busyId.value === inb.id, disabled: busyId.value !== null })

// 展开的行（入站 id）：表格与手机列表共用。
const expanded = ref<number[]>([])
const isExpanded = (inb: Inbound) => expanded.value.includes(inb.id)
const toggleExpanded = (inb: Inbound) => (expanded.value = isExpanded(inb) ? expanded.value.filter((id) => id !== inb.id) : [...expanded.value, inb.id])
const detailId = (inb: Inbound) => `inbound-bound-${inb.id}`

// 统计带、协议与搜索都在前端对已取回的整份列表做。统计带数的是全部入站，不受协议与搜索的影响。
const state = ref<InboundFilterState | null>(null)
const protocol = ref<Protocol | null>(null)
const query = ref('')

const counts = computed(() => countInbounds(inbounds.value, health.value))
const rows = computed(() => filterInbounds(inbounds.value, { state: state.value, protocol: protocol.value, query: query.value }, health.value))

// 流量格取不到时的原因写在值下面；不可得与取失败都是"—"，不是 0。
const totals = computed(() => trafficTotals(traffic.value))
const trafficNote = computed(() => {
  if (totals.value) return ''
  if (trafficFailed.value) return t('inbounds.trafficNotes.failed')
  const reason = traffic.value?.reason
  return reason ? t(`inbounds.trafficNotes.${reason}`) : ''
})
// 数字与单位之间用不换行空格：窄屏换行时 ↑ 与 ↓ 各占一行，不会把箭头与它的数字拆开。
const unbroken = (bytes: number) => formatBytes(bytes).replace(' ', '\u00a0')
// 值为字符串的格子（取不到的异常数、流量）不可点。
const stats = computed(() => {
  const c = counts.value
  return [
    { key: 'all', label: t('inbounds.stats.total'), value: c.total },
    { key: 'enabled', label: t('inbounds.stats.enabled'), value: c.enabled, tone: 'success' },
    { key: 'abnormal', label: t('inbounds.stats.abnormal'), value: c.abnormal ?? '—', tone: 'error' },
    { key: 'traffic', label: t('inbounds.stats.traffic'), value: totals.value ? `↑\u00a0${unbroken(totals.value.up)} ↓\u00a0${unbroken(totals.value.down)}` : '—', note: trafficNote.value },
  ]
})
// "全部"就是没有筛选：没选别的时它亮着，点它清掉筛选。
const stripKey = computed({
  get: () => state.value ?? 'all',
  set: (key: string | null) => (state.value = key === null || key === 'all' ? null : (key as InboundFilterState)),
})
// 选着"端口异常"时检查结果没了：那一格变成"—"不可点，也就不会有亮着的格子，别让一个看不见的筛选留着。
watch(health, (h) => {
  if (!h && state.value === 'abnormal') state.value = null
})

// reka 的 Select 不收空值，"全部协议"（没有按协议筛选）用一个哨兵值表示。
const ALL_PROTOCOLS = 'all'
const protocolItems = computed(() => protocols.value.map((p) => ({ label: PROTOCOL_LABELS[p.protocol], value: p.protocol })))
const onProtocol = (v: unknown) => (protocol.value = typeof v === 'string' && v !== ALL_PROTOCOLS ? (v as Protocol) : null)

// 新建与编辑共用一个对话框。
const dialogOpen = ref(false)
const editing = ref<Inbound | null>(null)
const editingTab = ref<string>()

function openCreate() {
  editing.value = null
  editingTab.value = undefined
  dialogOpen.value = true
}
function openEdit(inb: Inbound, tab?: string) {
  editing.value = inb
  editingTab.value = tab
  dialogOpen.value = true
}
async function save(input: InboundInput, id: number | null) {
  if (id === null) await create(input)
  else await update(id, input)
}

// `?new=1`（命令面板的"新建入站"）打开新建对话框，处理后去掉参数，刷新不会再弹。
// 对话框要用协议清单与证书，所以等第一次加载结束再开；加载失败就不开，参数照样去掉，之后别处触发的加载成功了也不会冷不丁弹出来。
watch(
  () => route.query.new,
  async (q) => {
    if (q === undefined) return
    void router.replace({ query: { ...route.query, new: undefined } })
    if (q !== '1') return
    await firstLoad
    if (loaded.value) openCreate()
  },
  { immediate: true },
)

// `?edit=<id>&tab=`（跳转链接）打开某个入站的编辑对话框，同样处理后去掉参数。
// 对话框已经开着就不动它：里面可能是没保存的内容。
watch(
  () => route.query.edit,
  async (id) => {
    if (id === undefined) return
    const { tab } = route.query
    void router.replace({ query: { ...route.query, edit: undefined, tab: undefined } })
    if (dialogOpen.value) return
    await firstLoad
    if (!loaded.value || dialogOpen.value) return
    const inb = inbounds.value.find((i) => String(i.id) === id)
    if (inb) openEdit(inb, typeof tab === 'string' ? tab : undefined)
    else toast.error(t('inbounds.notFound'))
  },
  { immediate: true },
)

// 启停与删除都会让核心重启，要几秒钟：期间禁用相关控件，失败时提示原因（开关会回到服务端的真实状态）。
const busyId = ref<number | null>(null)
const actionError = ref('')

async function toggle(inb: Inbound, enabled: boolean | string | number) {
  busyId.value = inb.id
  actionError.value = ''
  try {
    await setEnabled(inb.id, enabled === true)
  } catch (e) {
    actionError.value = errorText(e)
    await load()
  } finally {
    busyId.value = null
  }
}

// 删除确认交给 ConfirmDeleteDialog（执行中转圈，失败原因留在对话框里）；target 在关闭动画期间保留，文字才不会闪空。
const deleteTarget = ref<Inbound | null>(null)
const deleteOpen = ref(false)

function askDelete(inb: Inbound) {
  deleteTarget.value = inb
  deleteOpen.value = true
}
async function submitDelete() {
  if (deleteTarget.value) await remove(deleteTarget.value.id)
}
</script>

<template>
  <div class="flex flex-col gap-4 p-4 md:p-6">
    <Notice v-if="loadError" tone="error">
      {{ loadError }}
      <template #action>
        <Button type="button" variant="outline" size="sm" @click="load()">{{ t('common.retry') }}</Button>
      </template>
    </Notice>
    <Notice v-if="actionError" tone="error" closable @close="actionError = ''">{{ actionError }}</Notice>

    <InboundHealthBanner :report="report" :load-error="healthError" :recheck-error="recheckError" :checking="checking" :node-host="nodeHost" :inbounds="inbounds" @recheck="recheck" />

    <template v-if="loaded">
      <StatStrip v-model="stripKey" :items="stats" selectable />

      <SectionCard>
        <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
          <div class="flex items-center gap-2">
            <Button type="button" @click="openCreate">
              <Plus data-icon="inline-start" />
              {{ t('inbounds.create') }}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger as-child>
                <Button type="button" variant="outline">
                  <Ellipsis data-icon="inline-start" />
                  {{ t('common.more') }}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" class="w-auto">
                <DropdownMenuItem :disabled="checking" @select="recheck()">
                  <RefreshCw />
                  {{ t('inbounds.recheckPorts') }}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>

          <div class="flex w-full flex-wrap items-center gap-2 sm:ml-auto sm:w-auto">
            <Select :model-value="protocol ?? ALL_PROTOCOLS" @update:model-value="onProtocol">
              <SelectTrigger class="w-full sm:w-44" :aria-label="t('inbounds.columns.protocol')"><SelectValue :placeholder="t('inbounds.allProtocols')" /></SelectTrigger>
              <SelectContent>
                <SelectItem :value="ALL_PROTOCOLS">{{ t('inbounds.allProtocols') }}</SelectItem>
                <SelectItem v-for="p in protocolItems" :key="p.value" :value="p.value">{{ p.label }}</SelectItem>
              </SelectContent>
            </Select>
            <InputGroup class="w-full sm:w-52">
              <InputGroupAddon><Search /></InputGroupAddon>
              <InputGroupInput v-model="query" :placeholder="t('inbounds.searchPlaceholder')" :aria-label="t('inbounds.searchPlaceholder')" />
              <InputGroupAddon v-if="query" align="inline-end">
                <InputGroupButton size="icon-xs" :aria-label="t('common.clear')" :title="t('common.clear')" @click="query = ''"><X /></InputGroupButton>
              </InputGroupAddon>
            </InputGroup>
          </div>
        </div>

        <!-- 宽屏是标准的多列表格；窄屏只有一列：操作换到内容下面，免得名称与说明被挤成一两个字一行 -->
        <template v-if="rows.length">
          <ul v-if="isMobile" class="divide-y">
            <li v-for="inb in rows" :key="inb.id" class="py-3 first:pt-0 last:pb-0">
              <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
                <div class="flex min-w-0 flex-1 basis-52 items-start gap-2">
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    :aria-expanded="isExpanded(inb)"
                    :aria-controls="isExpanded(inb) ? detailId(inb) : undefined"
                    :aria-label="t('inbounds.expandName', { name: inb.name })"
                    @click="toggleExpanded(inb)"
                  >
                    <ChevronRight class="transition-transform" :class="isExpanded(inb) && 'rotate-90'" />
                  </Button>
                  <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                    <div class="flex flex-wrap items-center gap-x-2 gap-y-1" :class="!inb.enabled && 'opacity-50'">
                      <span class="font-medium wrap-anywhere">{{ inb.name }}</span>
                      <StatusTag v-if="healthOf(inb)" :tone="stateChip(healthOf(inb)!.state).color" :title="healthDetail(healthOf(inb)!)">{{ stateChip(healthOf(inb)!.state).text }}</StatusTag>
                    </div>
                    <div class="text-sm text-muted-foreground">
                      {{ summarize(inb, certs) }} · {{ t('inbounds.usersCount', { n: boundOf(inb)?.length ?? '—' }) }}
                      <Badge v-if="lacksUsers(inb, boundOf(inb))" variant="secondary">{{ t('inbounds.noUsers') }}</Badge>
                    </div>
                  </div>
                </div>
                <RowActions v-bind="actionProps(inb)" @toggle="toggle(inb, $event)" @edit="openEdit(inb)" @delete="askDelete(inb)" />
              </div>
              <div v-if="isExpanded(inb)" :id="detailId(inb)" class="mt-2 pl-8">
                <InboundBoundUsers :users="boundOf(inb)" :failed="usersFailed" />
              </div>
            </li>
          </ul>
          <DataTable v-else class="min-w-[920px]">
            <TableHeader>
              <TableRow>
                <TableHead class="w-10"><span class="sr-only">{{ t('inbounds.boundUsers') }}</span></TableHead>
                <TableHead class="w-18">{{ t('inbounds.columns.enabled') }}</TableHead>
                <TableHead>{{ t('inbounds.columns.name') }}</TableHead>
                <TableHead>{{ t('inbounds.columns.domain') }}</TableHead>
                <TableHead class="w-56">{{ t('inbounds.columns.protocol') }}</TableHead>
                <TableHead class="w-20">{{ t('inbounds.columns.port') }}</TableHead>
                <TableHead class="w-32">{{ t('inbounds.columns.users') }}</TableHead>
                <TableHead class="w-28">{{ t('inbounds.columns.health') }}</TableHead>
                <TableHead class="w-20 text-right">{{ t('inbounds.columns.actions') }}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <template v-for="inb in rows" :key="inb.id">
                <TableRow>
                  <TableCell>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      :aria-expanded="isExpanded(inb)"
                      :aria-controls="isExpanded(inb) ? detailId(inb) : undefined"
                      :aria-label="t('inbounds.expandName', { name: inb.name })"
                      @click="toggleExpanded(inb)"
                    >
                      <ChevronRight class="transition-transform" :class="isExpanded(inb) && 'rotate-90'" />
                    </Button>
                  </TableCell>
                  <TableCell><EnableSwitch v-bind="actionProps(inb)" @toggle="toggle(inb, $event)" /></TableCell>
                  <TableCell class="font-medium whitespace-normal wrap-anywhere" :class="!inb.enabled && 'opacity-50'">{{ inb.name }}</TableCell>
                  <!-- 分享链接与订阅里客户端连的地址：入站自己的节点地址，没填用全局的 -->
                  <TableCell class="whitespace-normal wrap-anywhere">
                    <span v-if="inboundHost(inb, nodeHost)">{{ inboundHost(inb, nodeHost) }}</span>
                    <span v-else class="text-muted-foreground">—</span>
                  </TableCell>
                  <TableCell class="whitespace-normal">
                    <div class="flex flex-wrap gap-1">
                      <Badge variant="secondary">{{ PROTOCOL_LABELS[inb.protocol] }}</Badge>
                      <!-- 基于 QUIC 的协议没有传输层 -->
                      <Badge v-if="inb.transport.type" variant="secondary">{{ TRANSPORT_LABELS[inb.transport.type] }}</Badge>
                      <Badge v-if="inb.tls.mode !== 'none'" variant="secondary">{{ tlsLabel(inb.tls.mode) }}</Badge>
                    </div>
                  </TableCell>
                  <TableCell class="tabular-nums">{{ inb.port }}</TableCell>
                  <TableCell class="whitespace-normal">
                    <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <span v-if="boundOf(inb)" class="tabular-nums">{{ boundOf(inb)!.length }}</span>
                      <span v-else class="text-muted-foreground" :title="usersFailed ? t('inbounds.usersFailed') : undefined">—</span>
                      <!-- sing-box 没有用户时不会初始化 Naive 入站；Snell 没有用户时面板不输出它（否则只凭 psk 谁都能连），所以在有生效用户之前它们不会真的监听。 -->
                      <Badge v-if="lacksUsers(inb, boundOf(inb))" variant="secondary">{{ t('inbounds.noUsers') }}</Badge>
                    </div>
                  </TableCell>
                  <TableCell>
                    <StatusTag v-if="healthOf(inb)" :tone="stateChip(healthOf(inb)!.state).color" :title="healthDetail(healthOf(inb)!)">{{ stateChip(healthOf(inb)!.state).text }}</StatusTag>
                  </TableCell>
                  <!-- 操作列右对齐，右内边距收到 pr-0.5：图标比按钮边缘缩进 6px，与右对齐的表头文字大致齐 -->
                  <TableCell class="pr-0.5">
                    <RowActions v-bind="actionProps(inb)" class="justify-end" :with-switch="false" @edit="openEdit(inb)" @delete="askDelete(inb)" />
                  </TableCell>
                </TableRow>
                <!-- 展开：绑定了这个入站的用户与他们的状态。展开行不是数据行，不要悬停底色 -->
                <TableRow v-if="isExpanded(inb)" class="hover:bg-transparent">
                  <TableCell :id="detailId(inb)" colspan="9" class="whitespace-normal">
                    <InboundBoundUsers :users="boundOf(inb)" :failed="usersFailed" />
                  </TableCell>
                </TableRow>
              </template>
            </TableBody>
          </DataTable>
        </template>
        <p v-else class="text-sm text-muted-foreground">{{ inbounds.length ? t('inbounds.noMatch') : t('inbounds.empty') }}</p>
      </SectionCard>
    </template>
    <div v-else-if="!loadError" class="flex flex-col gap-3">
      <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
    </div>
  </div>

  <InboundDialog v-model="dialogOpen" :target="editing" :initial-tab="editingTab" :protocols="protocols" :certs="certs" :node-host="nodeHost" :submit="save" />

  <ConfirmDeleteDialog :open="deleteOpen" :title="t('inbounds.deleteTitle')" :confirm="submitDelete" :describe="deleteInboundErrorText" @close="deleteOpen = false">
    {{ t('inbounds.deleteText', { name: deleteTarget?.name ?? '' }) }}
  </ConfirmDeleteDialog>
</template>
