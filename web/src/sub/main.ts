// 订阅详情页的入口（web/sub.html）：独立于面板的小应用，不装路由、不请求 API，数据由面板注入页面。
import { createApp } from 'vue'
import 'vue-sonner/style.css'
import { applyThemeMode, loadThemeMode } from '../composables/useThemeMode'
import { i18n } from '../i18n'
import '../styles/globals.css'
import { pageSubscriptionUrl, readSubPageData } from './data'
import SubscriptionPage from './SubscriptionPage.vue'

applyThemeMode(loadThemeMode())
const data = readSubPageData(document)
if (data) document.title = data.name
createApp(SubscriptionPage, { data, url: pageSubscriptionUrl(document.baseURI) }).use(i18n).mount('#app')
