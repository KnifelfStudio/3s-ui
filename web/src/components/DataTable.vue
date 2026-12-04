<script setup lang="ts">
import { Table } from '@/components/ui/table'

/**
 * 宽屏多列表格的外框（用户、入站、连接、标签表共用）：默认插槽放 TableHeader / TableBody。
 * class 等属性落在里面的 Table 上，调用方自己写字面量的宽度类（如 `class="min-w-[900px]"`，更窄时表格在卡片里横向滚动、页面不滚）；
 * 单元格按单词换行（whitespace-normal break-words）、列宽（w-*）仍由调用方在单元格上写。
 */
defineOptions({ inheritAttrs: false })
</script>

<template>
  <!-- -mx-2 抵掉官方 TableCell 的 p-2，表头与单元格的文字才和卡片标题左右对齐；两个数是绑在一起的，改一个要改另一个。 -->
  <div class="-mx-2">
    <!-- 表头行不要官方 TableRow 的悬停底色：表头不是数据行。 -->
    <Table v-bind="$attrs" class="[&_thead_tr:hover]:bg-transparent">
      <slot />
    </Table>
  </div>
</template>
