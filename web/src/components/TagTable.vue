<script setup lang="ts" generic="T">
// 出站与 DNS 服务器共用的列表：标签、类型、地址、被引用情况、操作。内置的（没有 item）锁住、没有操作。
// 宽屏是带表头的多列表格；窄屏只有一列：名称与说明在上，操作换到下面（与入站、用户列表同一套做法）。
import { Lock } from '@lucide/vue'
import { Badge } from '@/components/ui/badge'
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { useIsMobile } from '../composables/useMediaQuery'
import { t } from '../i18n'
import { usageText, type TagRow } from '../utils/routing'
import DataTable from './DataTable.vue'
import RowActions from './RowActions.vue'

defineProps<{
  rows: TagRow<T>[]
  /** 没人引用时"被引用情况"一栏写什么（出站没人引用就不承载流量，这一点要看得出来）。 */
  idleText: string
  /** 有操作在进行时禁用行内的编辑与删除。 */
  disabled?: boolean
}>()
const emit = defineEmits<{ edit: [item: T]; delete: [item: T] }>()

const isMobile = useIsMobile()
</script>

<template>
  <ul v-if="isMobile" class="divide-y">
    <li v-for="row in rows" :key="row.key" class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 py-3 first:pt-0 last:pb-0">
      <div class="flex min-w-0 flex-1 basis-52 flex-col gap-0.5">
        <div class="flex items-center gap-1.5">
          <Lock v-if="!row.item" class="size-3.5 shrink-0 text-muted-foreground" />
          <span class="font-medium wrap-anywhere">{{ row.tag }}</span>
        </div>
        <div class="text-sm text-muted-foreground wrap-anywhere">{{ row.typeName }}<template v-if="row.address"> · {{ row.address }}</template></div>
        <div class="text-sm text-muted-foreground wrap-anywhere">{{ usageText(row.usedBy, idleText) }}</div>
      </div>
      <RowActions
        v-if="row.item"
        :name="row.tag"
        :enabled="true"
        :loading="false"
        :disabled="disabled ?? false"
        :with-switch="false"
        @edit="emit('edit', row.item!)"
        @delete="emit('delete', row.item!)"
      />
    </li>
  </ul>
  <DataTable v-else class="min-w-[900px]">
    <TableHeader>
      <TableRow>
        <TableHead class="w-44">{{ t('routing.columns.tag') }}</TableHead>
        <TableHead class="w-32">{{ t('routing.columns.type') }}</TableHead>
        <TableHead>{{ t('routing.columns.address') }}</TableHead>
        <TableHead class="w-64">{{ t('routing.columns.usage') }}</TableHead>
        <TableHead class="w-28 text-right">{{ t('routing.columns.actions') }}</TableHead>
      </TableRow>
    </TableHeader>
    <TableBody>
      <TableRow v-for="row in rows" :key="row.key">
        <TableCell class="whitespace-normal">
          <div class="flex items-center gap-1.5">
            <Lock v-if="!row.item" class="size-3.5 shrink-0 text-muted-foreground" />
            <span class="font-medium wrap-anywhere">{{ row.tag }}</span>
          </div>
        </TableCell>
        <TableCell><Badge variant="secondary">{{ row.typeName }}</Badge></TableCell>
        <TableCell class="whitespace-normal wrap-anywhere">{{ row.address || '—' }}</TableCell>
        <TableCell class="whitespace-normal wrap-anywhere" :class="!row.usedBy.length && 'text-muted-foreground'">{{ usageText(row.usedBy, idleText) }}</TableCell>
        <!-- 操作列右对齐，右内边距收到 pr-0.5：图标比按钮边缘缩进 6px，与右对齐的表头文字大致齐；内置行没有操作 -->
        <TableCell class="pr-0.5">
          <RowActions
            v-if="row.item"
            class="justify-end"
            :name="row.tag"
            :enabled="true"
            :loading="false"
            :disabled="disabled ?? false"
            :with-switch="false"
            @edit="emit('edit', row.item)"
            @delete="emit('delete', row.item)"
          />
        </TableCell>
      </TableRow>
    </TableBody>
  </DataTable>
</template>
