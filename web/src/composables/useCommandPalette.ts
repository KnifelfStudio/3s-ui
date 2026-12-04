import { ref } from 'vue'

// 模块级：侧栏的搜索框、外壳的快捷键与面板本身共用一份开关。
const open = ref(false)

export const useCommandPalette = () => ({
  open,
  show: () => (open.value = true),
  hide: () => (open.value = false),
  toggle: () => (open.value = !open.value),
})
