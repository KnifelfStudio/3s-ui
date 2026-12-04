import { request } from './client'

export type PanelDeploy = 'docker' | 'systemd' | 'other'
export type PanelUpdateStage = 'downloading' | 'verifying' | 'switching' | 'restarting'

/** 发行版里最新的正式版本（预发布不算）。 */
export interface PanelRelease {
  version: string
  tag: string
  published_at: string
  /** 空：这个版本没有本机架构的包。 */
  asset: string
  size: number
  has_digest: boolean
}

export interface PanelUpdateOp {
  target: string
  stage: PanelUpdateStage
  started_at: string
}

/** 最近一次更新的结果，存在数据目录里，重启后仍在。 */
export interface PanelUpdateResult {
  from: string
  to: string
  ok: boolean
  /** update_failed：换上之前就失败了，什么也没改；rolled_back：新版本没能起来，已回到原来的版本。 */
  code: '' | 'update_failed' | 'rolled_back'
  message: string
  at: string
}

export interface PanelVersion {
  /** 开发构建是 "dev"。 */
  version: string
  deploy: PanelDeploy
  repo: string
  latest: PanelRelease | null
  newer: boolean
  can_update: boolean
  /** 不能一键更新的原因：docker / not_systemd / dev_build / no_asset / no_digest / too_large。 */
  reason: string
  /** 只在 Docker 部署下有：要在宿主机上执行的命令。 */
  docker_command?: string
  /** 检查更新失败的原因；空表示成功。 */
  check_error: string
  checked_at: string
  op: PanelUpdateOp | null
  last: PanelUpdateResult | null
}

export const getPanelVersion = () => request<PanelVersion>('GET', 'panel/version')
export const setPanelReleaseSource = (repo: string) => request<{ repo: string }>('PUT', 'panel/release-source', { repo })

/** 更新到 version（必须是页面上看到的最新版本）。202，在后台进行，之后面板会重启，进度与结果看 getPanelVersion。 */
export const updatePanel = (version: string) => request<PanelVersion>('POST', 'panel/update', { version })
