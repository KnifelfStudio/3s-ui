import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/core'
import { usePolling } from './usePolling'

/** 有操作在进行时的轮询间隔。没有操作时不轮询（核心的运行状态由核心卡片自己轮询）。 */
const POLL_MS = 2000

/**
 * 总览「核心版本」弹窗里那张卡片的状态：已安装的版本与进行中的操作（操作进行时轮询），发行版列表（展开时才取，后端缓存几分钟）。
 * 安装、上传、切换、回滚都返回 202，由轮询跟进结果。
 */
export function useCoreVersions() {
  const view = ref<api.CoreVersions | null>(null)
  const loadError = ref('')

  const refresh = usePolling(
    async () => {
      try {
        view.value = await api.getCoreVersions()
        loadError.value = ''
      } catch (e) {
        loadError.value = errorText(e)
      }
    },
    POLL_MS,
    () => !view.value?.op,
  )

  const releases = ref<api.CoreReleases | null>(null)
  const releasesLoading = ref(false)
  const releasesError = ref('')
  async function loadReleases() {
    releasesLoading.value = true
    releasesError.value = ''
    try {
      releases.value = await api.getCoreReleases()
    } catch (e) {
      releasesError.value = errorText(e)
    } finally {
      releasesLoading.value = false
    }
  }

  async function saveSource(src: api.ReleaseSource) {
    await api.setReleaseSource(src)
    await loadReleases()
  }

  /** 发起一个后台操作：202 的响应里已经带着进行中的操作，轮询随之恢复。 */
  async function start(request: Promise<api.CoreVersions>) {
    view.value = await request
  }

  async function remove(id: string) {
    await api.deleteCoreVersion(id)
    await refresh()
  }

  return { view, loadError, refresh, releases, releasesLoading, releasesError, loadReleases, saveSource, start, remove }
}
