import { request, upload } from './client'

export type CoreState = 'not_installed' | 'stopped' | 'starting' | 'running' | 'failed'

/** sing-box 核心进程的状态。 */
export interface CoreStatus {
  state: CoreState
  /** 进程不在运行时为 0。 */
  pid: number
  /** 取不到时为空串。 */
  version: string
  uptime_seconds: number
  /** 自上次显式启动以来的自动重启次数。 */
  restarts: number
  last_error: string
}

export const getCoreStatus = () => request<CoreStatus>('GET', 'core')

// 启停与重启返回操作之后的最新状态。
export const startCore = () => request<CoreStatus>('POST', 'core/start')
export const stopCore = () => request<CoreStatus>('POST', 'core/stop')
export const restartCore = () => request<CoreStatus>('POST', 'core/restart')

/** versions/ 下装好的一个核心。id 是 "<版本>+<二进制 sha256 前 8 位>"：同一版本号的官方与自编译核心各占一个。 */
export interface InstalledVersion {
  id: string
  version: string
  /** 带 with_v2ray_api：按用户的流量统计要靠它。 */
  v2ray_api: boolean
  /** upload / adopted / github:<owner>/<repo> */
  source: string
  installed_at: string
  size: number
}

export type VersionOpKind = 'install' | 'upload' | 'switch' | 'rollback'
export type VersionOpStage = 'downloading' | 'verifying' | 'switching'

/** 进行中的操作。 */
export interface VersionOp {
  kind: VersionOpKind
  /** 版本号；上传的核心在认出之前为空。 */
  target: string
  stage: VersionOpStage
  started_at: string
}

/** 最近一次操作的结果。失败时 code/message 与同步接口的错误同一套，可交给 errorText。 */
export interface VersionResult {
  kind: VersionOpKind
  target: string
  /** 装上或切换到的版本；失败时可能已装上但没切换。 */
  id: string
  ok: boolean
  code: string
  message: string
  started_at: string
  finished_at: string
}

export interface CoreVersions {
  /** 非空：设置里指定了核心路径，版本管理不接管。 */
  custom_path: string
  /** 当前版本的 id；空表示用的是没纳管的 core/sing-box，或者没有核心。 */
  current: string
  previous: string
  /** 保留的版本数（含当前与上一个）。 */
  keep: number
  installed: InstalledVersion[]
  op: VersionOp | null
  last: VersionResult | null
}

/** 发行版来源里的一个版本。 */
export interface CoreRelease {
  version: string
  tag: string
  prerelease: boolean
  published_at: string
  /** 空：没有适用于本机的资产。 */
  asset: string
  size: number
  /** GitHub 给出了 sha256；没有的不能安装（无从校验）。 */
  has_digest: boolean
  /** 比当前版本新。 */
  newer: boolean
  /** 已装有这个版本号的核心。 */
  installed: boolean
}

export interface ReleaseSource {
  /** owner/repo */
  repo: string
  /** 资产名模板：{version}、{os}、{arch}。 */
  asset: string
}

export interface CoreReleases extends ReleaseSource {
  os: string
  arch: string
  /** 从新到旧。 */
  releases: CoreRelease[]
  /** 非空：这次没取到列表（离线、被墙、限流），仍可手动上传。 */
  error: string
  fetched_at: string
}

export const getCoreVersions = () => request<CoreVersions>('GET', 'core/versions')
export const getCoreReleases = () => request<CoreReleases>('GET', 'core/releases')
export const setReleaseSource = (src: ReleaseSource) => request<ReleaseSource>('PUT', 'core/release-source', src)

// 下面四个会让面板运行新的核心；202，在后台进行，进度与结果看 getCoreVersions。
// acceptNoStats：新核心没有 with_v2ray_api 时也换（否则只安装、不切换）。
export const installCoreVersion = (version: string, acceptNoStats: boolean) =>
  request<CoreVersions>('POST', 'core/versions/install', { version, accept_no_stats: acceptNoStats })
export const switchCoreVersion = (id: string, acceptNoStats: boolean) =>
  request<CoreVersions>('POST', 'core/versions/switch', { id, accept_no_stats: acceptNoStats })
export const rollbackCore = (acceptNoStats: boolean) => request<CoreVersions>('POST', 'core/versions/rollback', { accept_no_stats: acceptNoStats })

/** 上传自编译的核心（或官方的 tar.gz）。accept_no_stats 字段必须排在文件前面：后端流式读取文件。 */
export function uploadCore(file: File, acceptNoStats: boolean) {
  const form = new FormData()
  if (acceptNoStats) form.append('accept_no_stats', 'true')
  form.append('binary', file)
  return upload<CoreVersions>('core/versions/upload', form)
}

/** 删除一个已安装的版本（当前与上一个不能删）。 */
export const deleteCoreVersion = (id: string) => request<void>('DELETE', `core/versions/${encodeURIComponent(id)}`)
