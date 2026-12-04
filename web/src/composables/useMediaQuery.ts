import { onScopeDispose, ref } from 'vue'

/** 媒体查询的响应式结果（窗口大小变化时自动更新）。 */
export function useMediaQuery(query: string) {
  const m = window.matchMedia(query)
  const matches = ref(m.matches)
  const update = () => (matches.value = m.matches)
  m.addEventListener('change', update)
  onScopeDispose(() => m.removeEventListener('change', update))
  return matches
}

/** 手机宽度：外壳在这个宽度下把侧栏收进抽屉。 */
export const useIsMobile = () => useMediaQuery('(max-width: 767.98px)')
