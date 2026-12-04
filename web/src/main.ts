import { createApp } from 'vue'
import 'vue-sonner/style.css'
import { setUnauthorizedHandler } from './api/client'
import App from './App.vue'
import { useAuth } from './composables/useAuth'
import { applyThemeMode, loadThemeMode } from './composables/useThemeMode'
import { i18n } from './i18n'
import { router } from './router'
import './styles/globals.css'

// 先于挂载设好亮/暗，首屏就是对的颜色。
applyThemeMode(loadThemeMode())

// 会话在使用中途失效（过期、被踢）时，任何接口的 401 都回到登录页，登录后再回到原页面。
setUnauthorizedHandler(() => {
  useAuth().clear()
  const current = router.currentRoute.value
  if (!current.meta.public) router.replace({ name: 'login', query: { redirect: current.fullPath } })
})

createApp(App).use(i18n).use(router).mount('#app')
