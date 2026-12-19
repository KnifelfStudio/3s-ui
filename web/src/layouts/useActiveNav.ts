import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { activeNavName } from '../utils/settingsTabs'
import { flattenNav, nav } from './nav'

const leafNames = flattenNav(nav).map((n) => n.name)

/** 当前页所属的菜单项名：路由规则与 DNS 都算「路由」（出站自己一项），设置页看 ?tab=。侧栏高亮与顶栏页名共用。 */
export function useActiveNav() {
  const route = useRoute()
  return computed(() =>
    activeNavName(
      route.matched.map((r) => r.name),
      route.query,
      leafNames,
    ),
  )
}
