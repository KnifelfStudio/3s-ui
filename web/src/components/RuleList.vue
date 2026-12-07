<script setup lang="ts" generic="T extends { id: number; name: string; enabled: boolean }">
// 有序规则的列表：拖动或上移下移调整顺序，开关启停，编辑与删除。路由规则（5.2）与 DNS 规则（5.3）共用，
// 顺序怎么提交、失败怎么回滚由页面的 composable 负责（见 useRouteRules 的 move）。
// 订阅规则管理（设置页）也用它：行内多一个去向下拉（extra 插槽），兜底行带去向（fallback 插槽），没有编辑。
import { ArrowDown, ArrowRight, ArrowUp, Ellipsis, GripVertical, Pencil, Trash2 } from '@lucide/vue'
import { ref } from 'vue'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { useIsMobile } from '../composables/useMediaQuery'
import { t } from '../i18n'
import EnableSwitch from './EnableSwitch.vue'
import RowActions from './RowActions.vue'

withDefaults(
  defineProps<{
    rules: T[]
    /** 每一行的说明。 */
    subtitle: (rule: T) => string
    /** 有操作在进行（每次改动都会重启核心，要几秒钟）：禁用列表上的操作。 */
    busy: boolean
    /** 列表最后一行：都没命中的去哪里（兜底），让"规则之后还有一步"看得见。 */
    fallback: string
    /** 行内是否有编辑入口；订阅规则只改启停、去向与顺序，没有编辑表单。 */
    editable?: boolean
  }>(),
  { editable: true },
)
const emit = defineEmits<{
  move: [from: number, to: number]
  toggle: [rule: T, enabled: boolean]
  edit: [rule: T]
  delete: [rule: T]
}>()

// 手机宽度下一行放不下五个控件（说明会被挤成一两个字）：只留开关，其余收进菜单。
const mobile = useIsMobile()

// 原生 HTML5 拖放：拖起时记下位置，放下时挪过去；上移、下移按钮是键盘与触屏的替代。
const dragFrom = ref<number | null>(null)
const dragOver = ref<number | null>(null)
function startDrag(i: number, e: DragEvent) {
  dragFrom.value = i
  // Firefox 不 setData 就不开始拖动。
  e.dataTransfer?.setData('text/plain', String(i))
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
function endDrag() {
  dragFrom.value = dragOver.value = null
}
function drop(to: number) {
  const from = dragFrom.value
  endDrag()
  if (from !== null && from !== to) emit('move', from, to)
}
// 放下后它占据目标的位置：往下拖落在目标之后，往上拖落在目标之前，提示线画在对应的一边（用伪元素，不占版面）。
const DROP_BEFORE = 'before:absolute before:inset-x-0 before:top-0 before:h-0.5 before:bg-primary'
const DROP_AFTER = 'after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-primary'
function dropClass(i: number) {
  const from = dragFrom.value
  if (from === null || dragOver.value !== i || from === i) return ''
  return from < i ? DROP_AFTER : DROP_BEFORE
}

// name 给按钮的无障碍名称用（「编辑 2. 备注」）；停用的规则除了变暗，标题里也写明：只靠颜色区分，读屏与色弱的人看不出来。
const name = (r: T, i: number) => t('routing.list.label', { n: i + 1, name: r.name || t('routing.list.rule') })
const label = (r: T, i: number) => name(r, i) + (r.enabled ? '' : t('routing.disabledSuffix'))
</script>

<template>
  <ul class="divide-y">
    <li
      v-for="(r, i) in rules"
      :key="r.id"
      class="relative flex items-center gap-2 py-3 first:pt-0"
      :class="dropClass(i)"
      :draggable="!busy"
      @dragstart="startDrag(i, $event)"
      @dragover.prevent="dragOver = i"
      @drop.prevent="drop(i)"
      @dragend="endDrag"
    >
      <!-- 触屏不支持 HTML5 拖放，手柄在手机宽度下是个骗人的提示：那里改用 ⋮ 菜单里的上移、下移 -->
      <GripVertical v-if="!mobile" class="size-4 shrink-0 cursor-grab text-muted-foreground" />
      <div class="flex min-w-0 flex-1 flex-col gap-0.5" :class="!r.enabled && 'opacity-50'">
        <div class="font-medium wrap-anywhere">{{ label(r, i) }}</div>
        <div class="text-sm text-muted-foreground wrap-anywhere">{{ subtitle(r) }}</div>
        <!-- 手机宽度：行内放不下下拉，换到说明下面，说明才有地方 -->
        <div v-if="mobile && $slots.extra" class="pt-1"><slot name="extra" :rule="r" /></div>
      </div>
      <!-- gap-3：官方 Switch 用 ::after 把点击区向两侧外扩 12px，与上移、下移按钮之间要留够，免得点按钮变成点开关 -->
      <div class="flex shrink-0 items-center gap-3">
        <template v-if="!mobile">
          <div class="flex items-center gap-1">
            <Button type="button" variant="ghost" size="icon-sm" :disabled="busy || i === 0" :aria-label="t('routing.list.moveUp', { n: i + 1 })" :title="t('routing.list.moveUp', { n: i + 1 })" @click="emit('move', i, i - 1)">
              <ArrowUp />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              :disabled="busy || i === rules.length - 1"
              :aria-label="t('routing.list.moveDown', { n: i + 1 })"
              :title="t('routing.list.moveDown', { n: i + 1 })"
              @click="emit('move', i, i + 1)"
            >
              <ArrowDown />
            </Button>
          </div>
          <slot name="extra" :rule="r" />
          <RowActions :name="name(r, i)" :enabled="r.enabled" :loading="false" :disabled="busy" :with-edit="editable" @toggle="emit('toggle', r, $event)" @edit="emit('edit', r)" @delete="emit('delete', r)" />
        </template>
        <div v-else class="flex items-center gap-1">
          <EnableSwitch class="mr-2" :name="name(r, i)" :enabled="r.enabled" :loading="false" :disabled="busy" @toggle="emit('toggle', r, $event)" />
          <DropdownMenu>
            <DropdownMenuTrigger as-child>
              <Button type="button" variant="ghost" size="icon-sm" :disabled="busy" :aria-label="t('routing.list.actions', { n: i + 1 })" :title="t('routing.list.actions', { n: i + 1 })">
                <Ellipsis />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem :disabled="i === 0" @select="emit('move', i, i - 1)"><ArrowUp />{{ t('routing.list.up') }}</DropdownMenuItem>
              <DropdownMenuItem :disabled="i === rules.length - 1" @select="emit('move', i, i + 1)"><ArrowDown />{{ t('routing.list.down') }}</DropdownMenuItem>
              <DropdownMenuItem v-if="editable" @select="emit('edit', r)"><Pencil />{{ t('common.edit') }}</DropdownMenuItem>
              <DropdownMenuItem variant="destructive" @select="emit('delete', r)"><Trash2 />{{ t('common.delete') }}</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
    </li>
    <li class="flex items-center gap-2 py-3 last:pb-0" :class="mobile && 'flex-wrap'">
      <ArrowRight class="size-4 shrink-0 text-muted-foreground" />
      <div class="flex min-w-0 flex-1 flex-col gap-0.5 opacity-70">
        <div class="font-medium wrap-anywhere">{{ t('routing.list.noMatch') }}</div>
        <div class="text-sm text-muted-foreground wrap-anywhere">{{ fallback }}</div>
      </div>
      <!-- 兜底的去向（订阅规则管理里可以改）；路由规则与 DNS 的兜底在别处设置，这里没有 -->
      <div v-if="$slots.fallback" class="flex shrink-0 items-center" :class="mobile && 'basis-full pl-6'"><slot name="fallback" /></div>
    </li>
  </ul>
</template>
