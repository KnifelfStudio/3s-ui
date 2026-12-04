<script setup lang="ts">
import type { Directive } from 'vue'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { t } from '../i18n'

/**
 * 表单弹窗的外壳：标题、可滚动的正文（default 插槽）、底部操作栏（footer 插槽）。
 * 整个弹窗不超过视口高度，超出的部分只在正文里滚动，标题与操作栏始终可见。
 * 关闭即卸载内容（reka 缺省行为），所以表单状态在下次打开时是新的。
 * 里面是填了一半的表单（如粘贴了私钥），所以点遮罩不关（Esc 与右上角的关闭钮照常）；
 * busy（提交中）时 Esc 与关闭钮也不可用，免得用户以为已取消、请求其实仍在继续。
 * 保存失败的错误提示（Notice 的 error 色）出现或换了文字时滚进正文的可视范围：它在正文顶部，
 * 用户滚到下面点保存时，错误会落在可视区之上，看起来像没反应。各弹窗不必自己处理。
 * 只认错误色：信息、警告提示是用户在填表时随输入出现的（如填了 geosite 后正文末尾冒出的说明），
 * 字段下的校验错误（FieldError）也是边输入边变；它们都是 role=alert，一并滚的话，打字时正文会跟着乱跳。
 */
defineProps<{ title: string; description?: string; busy?: boolean }>()
const open = defineModel<boolean>({ required: true })

// 只滚正文这一个滚动区：block: 'nearest' 在已可见时不动，弹窗是 fixed 定位，也不会带动背后的页面。
// data-tone 由 Notice 写在 role=alert 的那个元素上
const ALERT = '[role="alert"][data-tone="error"]'
function revealAlerts(records: MutationRecord[]) {
  for (const { addedNodes, target, type } of records) {
    for (const node of type === 'characterData' ? [target] : addedNodes) {
      // 新增的可能是提示条本身、其中的文字，或装着提示条的一整块（如切换标签页）
      const alert = node instanceof Element ? (node.closest(ALERT) ?? node.querySelector(ALERT)) : node.parentElement?.closest(ALERT)
      alert?.scrollIntoView({ block: 'nearest' })
    }
  }
}
// 观察器随正文挂载、卸载（关闭即卸载），所以用指令而不是组件级的 onMounted。
const observers = new WeakMap<Element, MutationObserver>()
const vRevealAlerts: Directive<HTMLElement> = {
  mounted(el) {
    const observer = new MutationObserver(revealAlerts)
    observer.observe(el, { childList: true, subtree: true, characterData: true })
    observers.set(el, observer)
  },
  unmounted: (el) => observers.get(el)?.disconnect(),
}
</script>

<template>
  <Dialog v-model:open="open">
    <DialogContent class="flex max-h-[calc(100dvh-2rem)] flex-col sm:max-w-xl" :show-close-button="!busy" @interact-outside.prevent @escape-key-down="busy && $event.preventDefault()">
      <!-- pr-8：给右上角的关闭按钮留位置，长标题不会压在它下面 -->
      <DialogHeader class="pr-8">
        <DialogTitle>{{ title }}</DialogTitle>
        <!-- reka 要求每个对话框都有描述；没给就放一句只供读屏器读的 -->
        <DialogDescription :class="!description && 'sr-only'">{{ description || t('ui.formDialogDescription') }}</DialogDescription>
      </DialogHeader>
      <!-- 滚动区向两侧、上下各外扩一圈再用内边距补回：输入框聚焦时的光晕不会被滚动区裁掉，版面不变 -->
      <div v-reveal-alerts class="-mx-4 -my-1 min-h-0 flex-1 overflow-y-auto px-4 py-1">
        <slot />
      </div>
      <DialogFooter v-if="$slots.footer"><slot name="footer" /></DialogFooter>
    </DialogContent>
  </Dialog>
</template>
