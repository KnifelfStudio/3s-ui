import { useRouter } from 'vue-router'
import { toast } from 'vue-sonner'
import { t } from '../i18n'
import { panelRoute, type PanelLink } from '../utils/panelLinks'

/**
 * 诊断助手里的跳转（体检结果、回答里的链接、"去配置"）。onNavigate 在跳之前调用：手机上外层据此收起抽屉。
 * 停靠的面板在弹窗开着时也能点，这时不跳：换页会丢掉填了一半的表单。
 */
export function usePanelNavigate(onNavigate: () => void) {
  const router = useRouter()
  return (link: PanelLink) => {
    const to = panelRoute(link)
    if (!to) return
    if (document.querySelector('[data-slot="dialog-content"]')) {
      toast.info(t('diag.closeDialogFirst'))
      return
    }
    onNavigate()
    void router.push(to)
  }
}
