<script setup lang="ts">
import { ArrowDownWideNarrow, ArrowUpNarrowWide, Ellipsis, Plus, Search, Share2, X } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group'
import { Pagination, PaginationContent, PaginationEllipsis, PaginationItem, PaginationNext, PaginationPrevious } from '@/components/ui/pagination'
import { Progress } from '@/components/ui/progress'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { errorText } from '../api/errors'
import type { User, UserInput } from '../api/users'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import DataTable from '../components/DataTable.vue'
import EnableSwitch from '../components/EnableSwitch.vue'
import Notice from '../components/Notice.vue'
import RowActions from '../components/RowActions.vue'
import SectionCard from '../components/SectionCard.vue'
import ShareDialog from '../components/ShareDialog.vue'
import StatStrip from '../components/StatStrip.vue'
import UserDialog from '../components/UserDialog.vue'
import UserMoreMenu from '../components/UserMoreMenu.vue'
import UserNameCell from '../components/UserNameCell.vue'
import { useConnections } from '../composables/useConnections'
import { useIsMobile } from '../composables/useMediaQuery'
import { useUsers } from '../composables/useUsers'
import { t } from '../i18n'
import { formatBytes } from '../utils/bytes'
import { toneDotClass } from '../utils/tone'
import { countByState, filterUsers, inboundTags, onlineUserIds, pageOf, sortUsers, usageRatio, type SortDir, type UserFilterState, type UserSortKey } from '../utils/userList'
import { deleteUserErrorText, expiryText, resetText, summarizeUser } from '../utils/users'
import { usageTone } from '../utils/vitals'

const route = useRoute()
const router = useRouter()
const { users, inbounds, loaded, loadError, traffic, load, create, update, setEnabled, remove } = useUsers()
void load()

// 在线来自连接数据（与连接页同一个轮询，页面离开即停）；用不着名字，只要 user_id。
// 它是面板从核心日志里对出来的，尽力而为；取不到（核心没运行或不带接口）时是 null，各处显示"—"而不是 0。
const { report, loadError: connError, closeUser } = useConnections({ names: false })
const online = computed(() => onlineUserIds(report.value))
const isOnline = (u: User) => (online.value ? online.value.has(u.id) : null)

const isMobile = useIsMobile()
const actionProps = (u: User) => ({ name: u.name, enabled: u.enabled, loading: busyId.value === u.id, disabled: busyId.value !== null })

// 统计带、入站、搜索与排序都在前端对已取回的整份列表做。统计带数的是全部用户，不受入站与搜索的影响。
const state = ref<UserFilterState | null>(null)
const inboundId = ref<number | null>(null)
const query = ref('')
const sortKey = ref<UserSortKey>('created')
const sortDir = ref<SortDir>('asc')

const counts = computed(() => countByState(users.value, online.value))
const rows = computed(() => sortUsers(filterUsers(users.value, { state: state.value, inboundId: inboundId.value, query: query.value }, online.value), sortKey.value, sortDir.value))

// 值为字符串的格子（取不到的在线）不可点。
const stats = computed(() => {
  const c = counts.value
  return [
    { key: 'all', label: t('users.stats.total'), value: c.total },
    { key: 'online', label: t('users.stats.online'), value: c.online ?? '—', tone: 'success' },
    { key: 'active', label: t('users.stats.active'), value: c.active, tone: 'primary' },
    { key: 'expiring', label: t('users.stats.expiring'), value: c.expiring, tone: 'warning' },
    { key: 'exhausted', label: t('users.stats.exhausted'), value: c.exhausted, tone: 'error' },
    { key: 'expired', label: t('users.stats.expired'), value: c.expired, tone: 'error' },
    { key: 'disabled', label: t('users.stats.disabled'), value: c.disabled, tone: 'default' },
  ]
})
// "全部"就是没有筛选：没选别的时它亮着，点它清掉筛选。
const stripKey = computed({
  get: () => state.value ?? 'all',
  set: (key: string | null) => (state.value = key === null || key === 'all' ? null : (key as UserFilterState)),
})
// 选着"在线"时连接数据没了：那一格变成"—"不可点，也就不会有亮着的格子，别让一个看不见的筛选留着。
watch(online, (o) => {
  if (!o && state.value === 'online') state.value = null
})

// reka 的 Select 不收空值，"全部入站"（没有按入站筛选）用一个哨兵值表示。
const ALL_INBOUNDS = 'all'
const inboundNames = computed(() => new Map(inbounds.value.map((i) => [i.id, i.name])))
const tagsOf = (u: User) => inboundTags(u.inbound_ids, inboundNames.value)
const onInbound = (v: unknown) => (inboundId.value = typeof v === 'number' ? v : null)
const SORT_KEYS = ['created', 'name', 'used', 'expires'] as const
const dirText = computed(() => t(sortDir.value === 'asc' ? 'users.asc' : 'users.desc'))

// 表格分页：筛选、搜索、排序一变回第一页；列表缩短（删除、轮询刷新）后页码不能落在最后一页之后。
const PAGE_SIZE = 20
const page = ref(1)
const pageRows = computed(() => rows.value.slice((page.value - 1) * PAGE_SIZE, page.value * PAGE_SIZE))
watch([state, inboundId, query, sortKey, sortDir], () => (page.value = 1))
watch(
  () => rows.value.length,
  (n) => {
    page.value = Math.min(page.value, Math.max(1, Math.ceil(n / PAGE_SIZE)))
  },
)

// 用量条：占比换成条的长度，颜色按用量等级走语义色（平时是主色，到 75% 提醒，到 90% 告警）。没有配额（不限）就没有条。
function usageBar(u: User) {
  const ratio = usageRatio(u)
  if (ratio === null) return null
  return { percent: Math.min(100, ratio * 100), indicatorClass: toneDotClass(usageTone(ratio * 100)) }
}

// 新建与编辑共用一个对话框。
const dialogOpen = ref(false)
const editing = ref<User | null>(null)

function openCreate() {
  editing.value = null
  dialogOpen.value = true
}
function openEdit(u: User) {
  editing.value = u
  dialogOpen.value = true
}
async function save(input: UserInput, id: number | null) {
  if (id !== null) {
    await update(id, input)
    return
  }
  const created = await create(input)
  // 默认按创建时间升序，新用户在最后一页：翻过去，否则 20 个以上时创建完什么也看不到。被当前筛选挡住的就不动页码。
  const target = pageOf(rows.value, created.id, PAGE_SIZE)
  if (target !== null) page.value = target
}

// `?new=1`（命令面板的"新建用户"）打开新建对话框，处理后去掉参数，刷新不会再弹。
// 对话框要用入站列表算默认绑定，所以列表还没取回来时先记着，取回来再开。
const wantNew = ref(false)
watch(
  () => route.query.new,
  (q) => {
    if (q === undefined) return
    if (q === '1') wantNew.value = true
    void router.replace({ query: { ...route.query, new: undefined } })
  },
  { immediate: true },
)
watch(
  [wantNew, loaded],
  ([want, ready]) => {
    if (!want || !ready) return
    wantNew.value = false
    openCreate()
  },
  { immediate: true },
)

// 改用户会让核心重启，要几秒钟：期间禁用相关控件，失败时提示原因（开关会回到服务端的真实状态）。
const busyId = ref<number | null>(null)
const actionError = ref('')

async function toggle(u: User, enabled: boolean | string | number) {
  busyId.value = u.id
  actionError.value = ''
  try {
    await setEnabled(u.id, enabled === true)
  } catch (e) {
    actionError.value = errorText(e)
    await load()
  } finally {
    busyId.value = null
  }
}

// 订阅地址与分享链接：单个用户，或全部用户（导出）。它们都是凭据，对话框打开时才去取。
const shareOpen = ref(false)
const shareUser = ref<User | null>(null)
const shareUserIds = computed(() => (shareUser.value ? [shareUser.value.id] : []))
const shareTitle = computed(() => (shareUser.value ? t('users.shareName', { name: shareUser.value.name }) : t('users.shareAll')))

function openShare(u?: User) {
  shareUser.value = u ?? null
  shareOpen.value = true
}

// 删除确认交给 ConfirmDeleteDialog（执行中转圈，失败的 409 说明留在对话框里）；target 在关闭动画期间保留，文字才不会闪空。
const deleteTarget = ref<User | null>(null)
const deleteOpen = ref(false)

function askDelete(u: User) {
  deleteTarget.value = u
  deleteOpen.value = true
}
async function submitDelete() {
  if (!deleteTarget.value) return
  await remove(deleteTarget.value.id)
}

// 断开这个用户的全部连接。条数在询问时记下：断开成功后本地列表立刻去掉它们，标题不能在淡出时变成"0 条"。
const disconnectTarget = ref<{ user: User; n: number } | null>(null)
const disconnectOpen = ref(false)

function askDisconnect(u: User) {
  disconnectTarget.value = { user: u, n: report.value?.connections.filter((c) => c.user_id === u.id).length ?? 0 }
  disconnectOpen.value = true
}
async function submitDisconnect() {
  if (disconnectTarget.value) await closeUser(disconnectTarget.value.user.id)
}
</script>

<template>
  <div class="flex flex-col gap-4 p-4 md:p-6">
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <Notice v-if="actionError" tone="error" closable @close="actionError = ''">{{ actionError }}</Notice>
    <Notice v-if="traffic?.reason === 'unsupported'" tone="warning">
      <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
      <i18n-t keypath="users.noStats" tag="span" scope="global">
        <template #flag><code>with_v2ray_api</code></template>
        <template #make><code>make core</code></template>
        <template #path><code>core/sing-box</code></template>
      </i18n-t>
    </Notice>
    <!-- 在线取不到的原因（统计带上那一格显示"—"）：措辞与连接页一致 -->
    <Notice v-if="connError" tone="warning">{{ connError }}</Notice>
    <Notice v-if="report?.reason === 'unsupported'" tone="warning">
      <i18n-t keypath="connections.unsupported" tag="span" scope="global">
        <template #tag><code>with_clash_api</code></template>
        <template #make><code>make core</code></template>
      </i18n-t>
    </Notice>
    <Notice v-else-if="report?.reason === 'not_running'" tone="info">{{ t('connections.notRunning') }}</Notice>

    <template v-if="loaded">
      <StatStrip v-model="stripKey" :items="stats" selectable />

      <SectionCard>
        <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
          <div class="flex items-center gap-2">
            <Button type="button" @click="openCreate">
              <Plus data-icon="inline-start" />
              {{ t('users.create') }}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger as-child>
                <Button type="button" variant="outline">
                  <Ellipsis data-icon="inline-start" />
                  {{ t('common.more') }}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" class="w-auto">
                <DropdownMenuItem :disabled="!users.length" @select="openShare()">
                  <Share2 />
                  {{ t('users.exportLinks') }}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>

          <div class="flex w-full flex-wrap items-center gap-2 sm:ml-auto sm:w-auto">
            <Select v-if="inbounds.length" :model-value="inboundId ?? ALL_INBOUNDS" @update:model-value="onInbound">
              <SelectTrigger class="w-full sm:w-44" :aria-label="t('users.columns.inbounds')"><SelectValue :placeholder="t('users.allInbounds')" /></SelectTrigger>
              <SelectContent>
                <SelectItem :value="ALL_INBOUNDS">{{ t('users.allInbounds') }}</SelectItem>
                <SelectItem v-for="i in inbounds" :key="i.id" :value="i.id">{{ i.name }}</SelectItem>
              </SelectContent>
            </Select>
            <InputGroup class="w-full sm:w-44">
              <InputGroupAddon><Search /></InputGroupAddon>
              <InputGroupInput v-model="query" :placeholder="t('users.searchPlaceholder')" :aria-label="t('users.searchPlaceholder')" />
              <InputGroupAddon v-if="query" align="inline-end">
                <InputGroupButton size="icon-xs" :aria-label="t('common.clear')" :title="t('common.clear')" @click="query = ''"><X /></InputGroupButton>
              </InputGroupAddon>
            </InputGroup>
            <Select v-model="sortKey">
              <SelectTrigger class="flex-1 sm:w-36 sm:flex-none" :aria-label="t('users.sort.label')"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="k in SORT_KEYS" :key="k" :value="k">{{ t(`users.sort.${k}`) }}</SelectItem>
              </SelectContent>
            </Select>
            <Button type="button" variant="outline" size="icon" :aria-label="t('users.sortDir', { dir: dirText })" :title="t('users.sortDir', { dir: dirText })" @click="sortDir = sortDir === 'asc' ? 'desc' : 'asc'">
              <ArrowUpNarrowWide v-if="sortDir === 'asc'" />
              <ArrowDownWideNarrow v-else />
            </Button>
          </div>
        </div>

        <!-- 宽屏是标准的多列表格；窄屏只有一列：操作换到内容下面，免得名称与说明被挤成一两个字一行 -->
        <template v-if="rows.length">
          <ul v-if="isMobile" class="divide-y">
            <li v-for="u in pageRows" :key="u.id" class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 py-3 first:pt-0 last:pb-0">
              <div class="flex min-w-0 flex-1 basis-52 flex-col gap-0.5">
                <UserNameCell :user="u" :online="isOnline(u)" />
                <div class="text-sm text-muted-foreground" :class="!u.enabled && 'opacity-50'">{{ summarizeUser(u) }}</div>
              </div>
              <RowActions v-bind="actionProps(u)" share @toggle="toggle(u, $event)" @share="openShare(u)" @edit="openEdit(u)" @delete="askDelete(u)">
                <template #extra>
                  <UserMoreMenu :name="u.name" :can-disconnect="isOnline(u) === true" :disabled="busyId !== null" @disconnect="askDisconnect(u)" />
                </template>
              </RowActions>
            </li>
          </ul>
          <DataTable v-else class="min-w-[960px]">
            <TableHeader>
              <TableRow>
                <TableHead class="w-18">{{ t('users.columns.enabled') }}</TableHead>
                <TableHead>{{ t('users.columns.name') }}</TableHead>
                <TableHead class="w-56">{{ t('users.columns.inbounds') }}</TableHead>
                <TableHead class="w-48">{{ t('users.columns.usage') }}</TableHead>
                <TableHead class="w-40">{{ t('users.columns.expiry') }}</TableHead>
                <TableHead class="w-36 text-right">{{ t('users.columns.actions') }}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow v-for="u in pageRows" :key="u.id">
                <TableCell><EnableSwitch v-bind="actionProps(u)" @toggle="toggle(u, $event)" /></TableCell>
                <TableCell class="whitespace-normal"><UserNameCell :user="u" :online="isOnline(u)" /></TableCell>
                <TableCell class="whitespace-normal">
                  <div v-if="u.inbound_ids.length" class="flex flex-wrap gap-1">
                    <Badge v-for="(name, i) in tagsOf(u).shown" :key="i" variant="secondary" class="h-auto whitespace-normal wrap-anywhere">{{ name }}</Badge>
                    <Badge v-if="tagsOf(u).hidden.length" variant="secondary" :title="tagsOf(u).hidden.join(t('common.listSep'))">+{{ tagsOf(u).hidden.length }}</Badge>
                  </div>
                  <span v-else class="text-sm text-muted-foreground">{{ t('users.noInbounds') }}</span>
                </TableCell>
                <TableCell>
                  <!-- 重置日不单占一列，悬停在流量上看 -->
                  <div class="flex flex-col gap-1.5" :class="!u.enabled && 'opacity-50'" :title="resetText(u)">
                    <span class="tabular-nums">{{ formatBytes(u.used_bytes) }} / {{ u.quota_bytes > 0 ? formatBytes(u.quota_bytes) : '∞' }}</span>
                    <Progress v-if="usageBar(u)" :model-value="usageBar(u)!.percent" :indicator-class="usageBar(u)!.indicatorClass" :aria-label="t('users.columns.usage')" />
                  </div>
                </TableCell>
                <TableCell :class="!u.enabled && 'opacity-50'">{{ expiryText(u) }}</TableCell>
                <!-- 操作列右对齐，右内边距收到 pr-0.5：图标比按钮边缘缩进 6px，与右对齐的表头文字大致齐 -->
                <TableCell class="pr-0.5">
                  <RowActions v-bind="actionProps(u)" class="justify-end" :with-switch="false" share @share="openShare(u)" @edit="openEdit(u)" @delete="askDelete(u)">
                    <template #extra>
                      <UserMoreMenu :name="u.name" :can-disconnect="isOnline(u) === true" :disabled="busyId !== null" @disconnect="askDisconnect(u)" />
                    </template>
                  </RowActions>
                </TableCell>
              </TableRow>
            </TableBody>
          </DataTable>

          <!-- 只有一页时不画；手机上是简化的上一页、下一页 -->
          <div v-if="rows.length > PAGE_SIZE" class="mt-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
            <span class="text-sm text-muted-foreground">{{ t('common.total', { n: rows.length }) }}</span>
            <Pagination v-slot="{ page: current, pageCount }" v-model:page="page" class="mx-0 w-auto" :total="rows.length" :items-per-page="PAGE_SIZE" :sibling-count="1" show-edges>
              <PaginationContent v-slot="{ items }">
                <PaginationPrevious />
                <span v-if="isMobile" class="px-2 text-sm tabular-nums">{{ current }} / {{ pageCount }}</span>
                <template v-else>
                  <template v-for="(item, index) in items" :key="index">
                    <PaginationItem v-if="item.type === 'page'" :value="item.value" :is-active="item.value === current">{{ item.value }}</PaginationItem>
                    <PaginationEllipsis v-else :index="index" />
                  </template>
                </template>
                <PaginationNext />
              </PaginationContent>
            </Pagination>
          </div>
        </template>
        <p v-else class="text-sm text-muted-foreground">{{ users.length ? t('users.noMatch') : t('users.empty') }}</p>
      </SectionCard>
    </template>
    <div v-else-if="!loadError" class="flex flex-col gap-3">
      <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
    </div>
  </div>

  <ShareDialog v-model="shareOpen" :user-ids="shareUserIds" :title="shareTitle" :disabled-ids="users.filter((u) => !u.enabled).map((u) => u.id)" />
  <UserDialog v-model="dialogOpen" :target="editing" :inbounds="inbounds" :submit="save" />

  <ConfirmDeleteDialog :open="deleteOpen" :title="t('users.deleteTitle')" :confirm="submitDelete" :describe="deleteUserErrorText" @close="deleteOpen = false">
    {{ t('users.deleteText', { name: deleteTarget?.name ?? '' }) }}
  </ConfirmDeleteDialog>

  <ConfirmDeleteDialog
    :open="disconnectOpen"
    :title="disconnectTarget ? t('connections.confirmUser', { name: disconnectTarget.user.name, n: disconnectTarget.n }) : ''"
    :action="t('users.disconnect')"
    :confirm="submitDisconnect"
    @close="disconnectOpen = false"
  >
    {{ t('users.disconnectNote') }}
  </ConfirmDeleteDialog>
</template>
