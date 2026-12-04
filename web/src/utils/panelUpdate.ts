// 面板版本与自更新（6.5）的小逻辑：文案、"有新版本"提示的关闭、重启之后怎么判断更新的结果。
import type { PanelDeploy, PanelUpdateResult, PanelUpdateStage, PanelVersion } from '../api/panel'
import { t, tOr } from '../i18n'

export const reasonText = (reason: string) =>
  tOr(`panelVersion.reasons.${reason}`, t('panelVersion.reasonUnknown', { reason }))

export const deployText = (deploy: PanelDeploy) => tOr(`panelVersion.deploys.${deploy}`, deploy)

export const stageText = (stage: PanelUpdateStage, target: string) =>
  t('panelVersion.stage', { stage: tOr(`panelVersion.stages.${stage}`, stage), target })

export function resultText(r: PanelUpdateResult): string {
  if (r.ok) return t('panelVersion.resultOk', { from: r.from, to: r.to })
  if (r.code === 'rolled_back') return t('panelVersion.resultRolledBack', { from: r.from, to: r.to, message: r.message })
  return t('panelVersion.resultFailed', { to: r.to, message: r.message })
}

const DISMISS_KEY = 'panel-update-dismissed'
type KeyValueStore = Pick<Storage, 'getItem' | 'setItem'>

/** 被关掉的"有新版本"提示记的是那个版本：再出更新的版本时照样提示。取不到 localStorage 时每次都提示。 */
export function loadDismissed(storage: () => KeyValueStore = () => localStorage): string {
  try {
    return storage().getItem(DISMISS_KEY) ?? ''
  } catch {
    return ''
  }
}

export function saveDismissed(version: string, storage: () => KeyValueStore = () => localStorage): void {
  try {
    storage().setItem(DISMISS_KEY, version)
  } catch {
    // 记不住只是下次还提示
  }
}

export const bannerVisible = (v: PanelVersion | null, dismissed: string) => !!v?.newer && !!v.latest && v.latest.version !== dismissed

/**
 * 面板重启之后多久还没有结果就不再等。新版本有 2 分钟的看门狗，起来 10 秒后才确认；
 * 起不来时 systemd 拉起原来的版本、回滚并写下结果，所以 3 分钟里总该有个结果。
 */
export const RESTART_TIMEOUT_MS = 3 * 60_000

/** 发起更新时记下的：目标版本、当时已有的最近一次结果（用来认出新结果），以及最后一次看到更新还在进行的时刻。 */
export interface UpdateTrack {
  target: string
  prevAt: string
  /** 下载慢时进行中的阶段可能很久，超时从它停止报告进度（开始重启）算起。 */
  seenMs: number
}

export type UpdateOutcome = 'waiting' | 'ok' | 'failed' | 'timeout'

/**
 * 更新的结果只看结果文件：新版本起来后不会立即确认（运行 10 秒才算成功），这期间版本号已经变了，却还可能被回滚。
 * v 为 null 表示这次没取到（重启中，连接被拒或 503）。
 */
export function updateOutcome(track: UpdateTrack, v: PanelVersion | null, nowMs: number): UpdateOutcome {
  const l = v?.last
  if (l && l.at !== track.prevAt && l.to === track.target) return l.ok ? 'ok' : 'failed'
  if (v?.op) return 'waiting'
  return nowMs - track.seenMs > RESTART_TIMEOUT_MS ? 'timeout' : 'waiting'
}
