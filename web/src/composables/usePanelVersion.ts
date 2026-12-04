import { computed, ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/panel'
import { type UpdateOutcome, type UpdateTrack, updateOutcome } from '../utils/panelUpdate'
import { usePolling } from './usePolling'

/** 更新进行中（含重启）时的轮询间隔。没有更新时不轮询：后端对发行版缓存 10 分钟，进页面时取一次就够。 */
const POLL_MS = 2000

// 侧栏与顶栏下的"有新版本"提示、总览操作栏的红点与「面板更新」弹窗里的卡片共用一份状态：更新之后，提示随之消失。
const view = ref<api.PanelVersion | null>(null)
const loadError = ref('')
const outcome = ref<UpdateOutcome | null>(null)
let track: UpdateTrack | null = null

function observe(v: api.PanelVersion | null) {
  if (!track) return
  const now = Date.now()
  if (v?.op) track.seenMs = now
  outcome.value = updateOutcome(track, v, now)
  if (outcome.value !== 'waiting') track = null
}

async function load() {
  try {
    const v = await api.getPanelVersion()
    view.value = v
    loadError.value = ''
    observe(v)
  } catch (e) {
    // 更新时面板会重启，连不上、503 都是预期的，接着等。
    if (track) observe(null)
    else loadError.value = errorText(e)
  }
}

/** 202 之后由轮询跟进：先是旧进程报告的进度，然后连不上一阵，最后是新进程（或回滚后的旧版本）写下的结果。 */
async function update(version: string) {
  const prevAt = view.value?.last?.at ?? ''
  view.value = await api.updatePanel(version)
  track = { target: version, prevAt, seenMs: Date.now() }
  outcome.value = 'waiting'
}

async function saveRepo(repo: string) {
  await api.setPanelReleaseSource(repo)
  await load()
}

const updating = computed(() => outcome.value === 'waiting')

/** 只取一次（顶栏的提示用）。 */
export const usePanelVersion = () => ({ view, loadError, outcome, updating, load, update, saveRepo })

/** 「面板更新」弹窗里的卡片用：挂载时取一次，更新进行中每 2 秒取一次。 */
export function usePanelVersionPolling() {
  const s = usePanelVersion()
  const refresh = usePolling(load, POLL_MS, () => !updating.value && !view.value?.op)
  return { ...s, refresh }
}
