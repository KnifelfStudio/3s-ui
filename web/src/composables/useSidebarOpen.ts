import { ref } from 'vue'

// 键名沿用"固定侧栏"时代的 sidebar-pinned：当时固定即展开，旧偏好照样有效。
const STORAGE_KEY = 'sidebar-pinned'
type KeyValueStore = Pick<Storage, 'getItem' | 'setItem'>

/** 宽屏侧栏是否展开。缺省展开（不再有悬停展开，收起后只剩图标）；只有明确存过 'false' 才收起，取不到 localStorage 时也是展开。 */
export function loadOpen(storage: () => KeyValueStore = () => localStorage): boolean {
  try {
    return storage().getItem(STORAGE_KEY) !== 'false'
  } catch {
    return true
  }
}

export function saveOpen(open: boolean, storage: () => KeyValueStore = () => localStorage): void {
  try {
    storage().setItem(STORAGE_KEY, String(open))
  } catch {
    // 记不住只是刷新后恢复成展开，不影响本次使用
  }
}

// 模块级：侧栏只有一个，状态不随外壳重建（退出再登录）丢失。
const open = ref(loadOpen())

/** 给 SidebarProvider 的 :open 与 @update:open 用（侧栏组件自己不存状态，生成物里的 cookie 已去掉）。 */
export function useSidebarOpen() {
  function setOpen(v: boolean) {
    open.value = v
    saveOpen(v)
  }
  return { open, setOpen }
}
