<script setup lang="ts">
import { Search } from '@lucide/vue'
import { ListboxFilter } from 'reka-ui'
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { CommandDialog, CommandGroup, CommandItem, CommandList } from '@/components/ui/command'
import { InputGroup, InputGroupAddon } from '@/components/ui/input-group'
import { useCommandPalette } from '../composables/useCommandPalette'
import { t } from '../i18n'
import { navPaletteItems, paletteActions } from '../layouts/nav'
import { matchItems, paletteLabel, type PaletteItem } from '../utils/palette'

/** 命令面板（Ctrl/⌘ K）：搜索页面与动作，↑↓ 选择、回车跳转、Esc 关闭。条目只是路由，选中即跳转。 */
const { open, hide } = useCommandPalette()
const router = useRouter()

const query = ref('')
watch(open, (o) => o && (query.value = ''))

const label = (i: PaletteItem) => paletteLabel(i, t)
const groups = computed(() =>
  [
    { key: 'pages', title: t('palette.pages'), items: matchItems(navPaletteItems, query.value, label) },
    { key: 'actions', title: t('palette.actions'), items: matchItems(paletteActions, query.value, label) },
  ].filter((g) => g.items.length > 0),
)

function go(item: PaletteItem) {
  hide()
  // 目标与当前是同一个页面（总览的 ?open=、用户与入站页的 ?new=1）：页面处理完会把参数去掉，push 就在历史里留下两条一样的记录，所以换掉当前这条。
  const samePage = router.resolve(item.to).name === router.currentRoute.value.name
  void (samePage ? router.replace(item.to) : router.push(item.to))
}

// 输入法组字时的回车、方向键是选候选词，不是给面板的。ListboxFilter 自己只看 compositionstart/end，
// 而 Safari 在组字结束的那次 keydown 之前就发了 compositionend（isComposing 已是 false，只剩 keyCode 229），所以在捕获阶段先拦下。
function onKeydownCapture(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) e.stopPropagation()
}
</script>

<template>
  <CommandDialog v-model:open="open" :title="t('palette.title')" :description="t('palette.placeholder')">
    <!-- 不用 CommandInput：它把输入写进 Command 自带的筛选（按文字子串、不排序）。
         这里的输入只进 query，候选全由 matchItems 给出，Command 的筛选词保持为空，等于关掉了内置筛选。外观照搬 CommandInput。 -->
    <div class="p-1 pb-0" @keydown.capture="onKeydownCapture">
      <InputGroup class="bg-input/30 border-input/30 h-8! rounded-lg! shadow-none! *:data-[slot=input-group-addon]:pl-2!">
        <ListboxFilter
          v-model="query"
          auto-focus
          :placeholder="t('palette.placeholder')"
          :aria-label="t('palette.title')"
          class="w-full text-sm outline-hidden"
        />
        <InputGroupAddon>
          <Search class="size-4 shrink-0 opacity-50" />
        </InputGroupAddon>
      </InputGroup>
    </div>
    <CommandList>
      <p v-if="groups.length === 0" class="text-muted-foreground py-6 text-center text-sm">{{ t('palette.empty') }}</p>
      <!-- 生成的 CommandGroup 给标题定样式用的是 React cmdk 的属性 [cmdk-group-heading]，而 reka 渲染的标题只有 data-slot，样式落空，所以在这里补 -->
      <CommandGroup
        v-for="g in groups"
        :key="g.key"
        :heading="g.title"
        class="**:data-[slot=command-group-heading]:text-muted-foreground **:data-[slot=command-group-heading]:px-2 **:data-[slot=command-group-heading]:py-1.5 **:data-[slot=command-group-heading]:text-xs **:data-[slot=command-group-heading]:font-medium"
      >
        <CommandItem v-for="item in g.items" :key="item.key" :value="item.key" @select="go(item)">
          <component :is="item.icon" v-if="item.icon" />
          {{ label(item) }}
        </CommandItem>
      </CommandGroup>
    </CommandList>
    <div class="text-muted-foreground flex gap-4 border-t px-3 py-2 text-xs">
      <span><kbd class="bg-muted mr-1 rounded-sm px-1 font-sans">↑</kbd><kbd class="bg-muted mr-1 rounded-sm px-1 font-sans">↓</kbd>{{ t('palette.hintMove') }}</span>
      <span><kbd class="bg-muted mr-1 rounded-sm px-1 font-sans">↵</kbd>{{ t('palette.hintOpen') }}</span>
      <span><kbd class="bg-muted mr-1 rounded-sm px-1 font-sans">Esc</kbd>{{ t('palette.hintClose') }}</span>
    </div>
  </CommandDialog>
</template>
