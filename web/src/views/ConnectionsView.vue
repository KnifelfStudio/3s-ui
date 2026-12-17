<script setup lang="ts">
import { Ban, Search, User, X } from '@lucide/vue'
import { computed, reactive, ref } from 'vue'
import type { Connection } from '../api/connections'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import DataTable from '../components/DataTable.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import SectionCard from '../components/SectionCard.vue'
import { useConnections } from '../composables/useConnections'
import { useIsMobile } from '../composables/useMediaQuery'
import { t } from '../i18n'
import { dangerGhostClass } from '../utils/tone'
import {
  ageText,
  connDetails,
  connFilterOptions,
  emptyConnFilter,
  filterConnections,
  inboundLabel,
  ipsText,
  isFiltering,
  MAX_ROWS,
  sourceText,
  summarizeByUser,
  summaryDetails,
  trafficText,
  userLabel,
  type UserSummary,
} from '../utils/connections'

// 「只看这个用户」的按钮：负外边距抵掉自己的内边距，文字与表头、卡片标题对齐，悬停与选中的底色仍铺满。
const pickClass =
  '-mx-2 -my-1 flex min-w-0 flex-col gap-0.5 rounded-md px-2 py-1 text-left outline-none hover:bg-muted focus-visible:ring-3 focus-visible:ring-ring/50 aria-pressed:bg-primary/10'

const isMobile = useIsMobile()
const { report, loadError, userNames, inboundNames, close, closeUser } = useConnections()

const all = computed(() => report.value?.connections ?? [])
const name = (id: number) => userLabel(id, userNames.value)
const inboundName = (id: number) => inboundLabel(id, inboundNames.value)

// 筛选都在前端对每轮取回的整份列表做：汇总本来就要全部连接，服务端再筛一遍只是重复；
// 条件跟着轮询每 3 秒重新套一次，新进来的连接只要符合就会出现。
// 搜索与下拉框同时作用于"按用户"和"连接"两块，所以搜一个目标就能看出是哪些用户在连它。
const filter = reactive(emptyConnFilter())
const filtering = computed(() => isFiltering(filter))
const matched = computed(() => filterConnections(all.value, filter, { users: userNames.value, inbounds: inboundNames.value }))
const options = computed(() => connFilterOptions(all.value, filter, inboundNames.value))
const summaries = computed(() => summarizeByUser(matched.value))
function clearFilter() {
  Object.assign(filter, emptyConnFilter())
}

// reka 的 Select 不收空值，"全部"（不按这一项筛）用一个哨兵值表示。不能用 'all' 这类单词：出站 tag 由用户起名，
// 'all' 是合法的 tag（route.tagRe 只收小写字母、数字、_ 与 -），选它会被当成"全部"。'*' 不会是 tag，也不会是协议。
const ALL = '*'
const onInbound = (v: unknown) => (filter.inboundId = typeof v === 'number' ? v : null)
const onNetwork = (v: unknown) => (filter.network = typeof v === 'string' && v !== ALL ? v : null)
const onOutbound = (v: unknown) => (filter.outbound = typeof v === 'string' && v !== ALL ? v : null)

// 点一个用户只看他的连接，再点一次取消。它只管下面的连接列表，"按用户"一块仍列出全部用户，好换着点。
const filterUser = ref<number | null>(null)
function toggleFilter(id: number) {
  filterUser.value = filterUser.value === id ? null : id
}
const filtered = computed(() => (filterUser.value === null ? matched.value : matched.value.filter((c) => c.user_id === filterUser.value)))
// 新的在前；太多时只画前 MAX_ROWS 条。
const shown = computed(() => [...filtered.value].reverse().slice(0, MAX_ROWS))

// 断开确认：一条连接，或一个用户的全部。关闭时只收起对话框、不清 target，淡出期间标题与内容不会先变空。
const target = ref<{ conn: Connection } | { user: UserSummary } | null>(null)
const confirmOpen = ref(false)
function ask(v: { conn: Connection } | { user: UserSummary }) {
  target.value = v
  confirmOpen.value = true
}
const confirmTitle = computed(() => {
  const v = target.value
  if (!v) return ''
  return 'conn' in v ? t('connections.confirmOne') : t('connections.confirmUser', { name: name(v.user.userId), n: v.user.count })
})
async function submitClose() {
  const v = target.value
  if (!v) return
  if ('conn' in v) await close(v.conn.id)
  else await closeUser(v.user.userId)
}
</script>

<template>
  <div class="p-4 md:p-6">
    <PageHeader :title="t('connections.title')" :description="t('connections.intro')" />

    <div class="flex flex-col gap-4">
      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
      <Notice v-if="report?.reason === 'unsupported'" tone="warning">
        <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
        <i18n-t keypath="connections.unsupported" tag="span" scope="global">
          <template #tag><code>with_clash_api</code></template>
          <template #make><code>make core</code></template>
        </i18n-t>
      </Notice>
      <Notice v-else-if="report?.reason === 'not_running'" tone="info">{{ t('connections.notRunning') }}</Notice>

      <!-- 筛选栏：核心可用时才有，连接列不出来时筛也没意义 -->
      <div v-if="report?.available" class="flex flex-col gap-1.5">
        <div class="flex flex-wrap items-center gap-2">
          <InputGroup class="w-full sm:w-80">
            <InputGroupAddon><Search /></InputGroupAddon>
            <InputGroupInput v-model="filter.query" :placeholder="t('connections.filter.placeholder')" :aria-label="t('connections.filter.placeholder')" aria-describedby="conn-filter-hint" />
            <InputGroupAddon v-if="filter.query" align="inline-end">
              <InputGroupButton size="icon-xs" :aria-label="t('common.clear')" :title="t('common.clear')" @click="filter.query = ''"><X /></InputGroupButton>
            </InputGroupAddon>
          </InputGroup>
          <Select :model-value="filter.inboundId ?? ALL" @update:model-value="onInbound">
            <SelectTrigger class="flex-1 sm:w-40 sm:flex-none" :aria-label="t('connections.columns.inbound')"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem :value="ALL">{{ t('connections.filter.allInbounds') }}</SelectItem>
              <SelectItem v-for="id in options.inboundIds" :key="id" :value="id">{{ inboundName(id) }}</SelectItem>
            </SelectContent>
          </Select>
          <Select :model-value="filter.network ?? ALL" @update:model-value="onNetwork">
            <SelectTrigger class="flex-1 sm:w-32 sm:flex-none" :aria-label="t('connections.columns.network')"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem :value="ALL">{{ t('connections.filter.allNetworks') }}</SelectItem>
              <SelectItem v-for="n in options.networks" :key="n" :value="n">{{ n.toUpperCase() }}</SelectItem>
            </SelectContent>
          </Select>
          <Select :model-value="filter.outbound ?? ALL" @update:model-value="onOutbound">
            <SelectTrigger class="flex-1 sm:w-40 sm:flex-none" :aria-label="t('connections.columns.outbound')"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem :value="ALL">{{ t('connections.filter.allOutbounds') }}</SelectItem>
              <SelectItem v-for="o in options.outbounds" :key="o" :value="o">{{ o }}</SelectItem>
            </SelectContent>
          </Select>
          <template v-if="filtering">
            <Button type="button" variant="ghost" @click="clearFilter">{{ t('connections.filter.clear') }}</Button>
            <span class="text-sm text-muted-foreground tabular-nums" aria-live="polite">{{ t('connections.filter.matched', { n: matched.length, total: all.length }) }}</span>
          </template>
        </div>
        <p id="conn-filter-hint" class="text-xs text-muted-foreground">{{ t('connections.filter.hint') }}</p>
      </div>

      <SectionCard :title="t('connections.byUser')">
        <template v-if="summaries.length">
          <!-- 手机：名称加说明，操作换到下面（放不下才换行） -->
          <ul v-if="isMobile" class="divide-y">
            <li v-for="s in summaries" :key="s.userId" class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 py-3 first:pt-0 last:pb-0">
              <button type="button" class="basis-52 flex-1" :class="pickClass" :aria-pressed="filterUser === s.userId" @click="toggleFilter(s.userId)">
                <span class="flex items-center gap-2 font-medium break-words">
                  <User class="size-4 shrink-0" />
                  {{ name(s.userId) }}
                </span>
                <span class="text-sm text-muted-foreground">{{ summaryDetails(s) }}</span>
              </button>
              <Button v-if="s.userId" type="button" variant="ghost" size="sm" :class="dangerGhostClass" @click="ask({ user: s })">{{ t('connections.closeAll') }}</Button>
            </li>
          </ul>
          <!-- 宽屏：多列表格，更窄时在卡片里横向滚动、页面不跟着滚 -->
          <DataTable v-else class="min-w-[900px]">
            <TableHeader>
              <TableRow>
                <TableHead>{{ t('connections.columns.user') }}</TableHead>
                <TableHead class="w-24">{{ t('connections.columns.count') }}</TableHead>
                <TableHead>{{ t('connections.columns.sources') }}</TableHead>
                <TableHead class="w-44">{{ t('connections.columns.traffic') }}</TableHead>
                <TableHead class="w-24 text-right">{{ t('connections.columns.actions') }}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow v-for="s in summaries" :key="s.userId">
                <TableCell class="font-medium whitespace-normal wrap-anywhere">
                  <!-- 点一行只看这个用户的连接，再点取消；用按钮而不是可点的 div，键盘也能操作 -->
                  <button type="button" :class="pickClass" :aria-pressed="filterUser === s.userId" @click="toggleFilter(s.userId)">
                    <span class="flex items-center gap-2">
                      <User class="size-4 shrink-0" />
                      {{ name(s.userId) }}
                    </span>
                  </button>
                </TableCell>
                <TableCell class="tabular-nums">{{ s.count }}</TableCell>
                <TableCell class="whitespace-normal break-words">{{ ipsText(s) }}</TableCell>
                <TableCell class="tabular-nums">{{ trafficText(s.up, s.down) }}</TableCell>
                <!-- 操作列右对齐，右内边距收到 pr-0：幽灵按钮的文字比按钮边缘缩进 10px，这样才和右对齐的表头文字大致齐 -->
                <TableCell class="pr-0 text-right">
                  <Button v-if="s.userId" type="button" variant="ghost" size="sm" :class="dangerGhostClass" @click="ask({ user: s })">{{ t('connections.closeAll') }}</Button>
                </TableCell>
              </TableRow>
            </TableBody>
          </DataTable>
        </template>
        <p v-else-if="report" class="text-sm text-muted-foreground">{{ filtering && all.length ? t('connections.filter.noMatch') : t('connections.none') }}</p>
        <div v-else-if="!loadError" class="flex flex-col gap-3">
          <Skeleton v-for="i in 2" :key="i" class="h-5 w-full" />
        </div>
      </SectionCard>

      <SectionCard :title="t('connections.list')">
        <template v-if="filterUser !== null" #extra>
          <Badge variant="secondary" class="pr-1">
            {{ t('connections.onlyUser', { name: name(filterUser) }) }}
            <button
              type="button"
              class="inline-flex size-4 items-center justify-center rounded-full outline-none hover:bg-foreground/10 focus-visible:ring-3 focus-visible:ring-ring/50"
              :aria-label="t('common.close')"
              @click="filterUser = null"
            >
              <X class="size-3" />
            </button>
          </Badge>
        </template>
        <template v-if="shown.length && report">
          <ul v-if="isMobile" class="divide-y">
            <li v-for="c in shown" :key="c.id" class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 py-3 first:pt-0 last:pb-0">
              <div class="min-w-0 basis-52 flex-1">
                <div class="font-medium break-words">{{ name(c.user_id) }} → {{ c.destination }}</div>
                <div class="text-sm text-muted-foreground">{{ connDetails(c, report.now, inboundNames) }}</div>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                :class="dangerGhostClass"
                :aria-label="t('connections.closeLabel', { name: name(c.user_id), dest: c.destination })"
                :title="t('connections.close')"
                @click="ask({ conn: c })"
              >
                <Ban />
              </Button>
            </li>
          </ul>
          <DataTable v-else class="min-w-[900px]">
            <TableHeader>
              <TableRow>
                <TableHead>{{ t('connections.columns.destination') }}</TableHead>
                <TableHead class="w-40">{{ t('connections.columns.source') }}</TableHead>
                <TableHead class="w-28">{{ t('connections.columns.inbound') }}</TableHead>
                <TableHead class="w-16">{{ t('connections.columns.network') }}</TableHead>
                <TableHead class="w-24">{{ t('connections.columns.outbound') }}</TableHead>
                <TableHead class="w-24">{{ t('connections.columns.age') }}</TableHead>
                <TableHead class="w-44">{{ t('connections.columns.traffic') }}</TableHead>
                <TableHead class="w-14 text-right">{{ t('connections.columns.actions') }}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow v-for="c in shown" :key="c.id">
                <TableCell class="font-medium whitespace-normal wrap-anywhere">{{ name(c.user_id) }} → {{ c.destination }}</TableCell>
                <TableCell class="whitespace-normal break-words">{{ sourceText(c) }}</TableCell>
                <TableCell class="whitespace-normal wrap-anywhere">{{ inboundName(c.inbound_id) }}</TableCell>
                <TableCell>{{ c.network.toUpperCase() }}</TableCell>
                <TableCell class="whitespace-normal wrap-anywhere">{{ c.outbound }}</TableCell>
                <TableCell class="tabular-nums">{{ ageText(c, report.now) }}</TableCell>
                <TableCell class="tabular-nums">{{ trafficText(c.up_bytes, c.down_bytes) }}</TableCell>
                <!-- 同上：图标比按钮边缘缩进 6px（size-7 的按钮里放 size-4 的图标），右内边距收到 pr-0.5 -->
                <TableCell class="pr-0.5 text-right">
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    :class="dangerGhostClass"
                    :aria-label="t('connections.closeLabel', { name: name(c.user_id), dest: c.destination })"
                    :title="t('connections.close')"
                    @click="ask({ conn: c })"
                  >
                    <Ban />
                  </Button>
                </TableCell>
              </TableRow>
            </TableBody>
          </DataTable>
        </template>
        <p v-else-if="report" class="text-sm text-muted-foreground">{{ filtering && all.length ? t('connections.filter.noMatch') : filterUser !== null ? t('connections.noneForUser') : t('connections.none') }}</p>
        <div v-else-if="!loadError" class="flex flex-col gap-3">
          <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
        </div>
        <p v-if="filtered.length > MAX_ROWS" class="mt-3 text-sm text-muted-foreground">{{ t('connections.truncated', { max: MAX_ROWS, total: filtered.length }) }}</p>
      </SectionCard>
    </div>
  </div>

  <ConfirmDeleteDialog :open="confirmOpen" :title="confirmTitle" :action="t('connections.close')" :confirm="submitClose" @close="confirmOpen = false">
    <template v-if="target && 'conn' in target">
      {{ t('connections.confirmFrom', { name: name(target.conn.user_id), dest: target.conn.destination, source: sourceText(target.conn) }) }}
    </template>
    {{ t('connections.confirmNote') }}
  </ConfirmDeleteDialog>
</template>
