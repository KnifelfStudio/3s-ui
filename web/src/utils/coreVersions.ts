import { ApiError } from '../api/client'
import type { CoreRelease, InstalledVersion, VersionOp, VersionOpKind, VersionResult } from '../api/core'
import { errorText } from '../api/errors'
import { t, tOr } from '../i18n'

/** 官方仓库：它的发行版不带 with_v2ray_api。 */
export const OFFICIAL_REPO = 'SagerNet/sing-box'

/** 把 id "1.14.4+0123abcd" 拆成版本号与构建（二进制 sha256 的前 8 位）。认不出时整个当作版本号。 */
export function splitVersionId(id: string): { version: string; build: string } {
  const i = id.lastIndexOf('+')
  return i < 0 ? { version: id, build: '' } : { version: id.slice(0, i), build: id.slice(i + 1) }
}

/** 已安装版本的来源说明。 */
export function sourceText(source: string): string {
  if (source === 'upload' || source === 'adopted') return t(`coreVersions.sources.${source}`)
  if (source.startsWith('github:')) return `GitHub ${source.slice('github:'.length)}`
  return source
}

/** 列表里要显示的发行版：预发布默认不显示。 */
export function visibleReleases(releases: CoreRelease[], showPrerelease: boolean): CoreRelease[] {
  return releases.filter((r) => showPrerelease || !r.prerelease)
}

/** 不能安装的原因；能安装时为空串。 */
export function installBlocker(r: CoreRelease, os: string, arch: string): string {
  if (!r.asset) return t('coreVersions.noAsset', { platform: `${os}/${arch}` })
  if (!r.has_digest) return t('coreVersions.noDigest')
  return ''
}

const opName = (kind: VersionOpKind) => tOr(`coreVersions.ops.${kind}`, kind)

/** 进行中的操作的说明，如 "正在下载 1.14.5…"。 */
export function opProgressText(op: VersionOp): string {
  if (!op.target && op.kind === 'upload') return t(`coreVersions.${op.stage}Upload`)
  return t(`coreVersions.${op.stage}`, { what: op.target })
}

/** 最近一次结果的说明。失败的原因与同步接口的错误同一套文案。 */
export function resultText(r: VersionResult): string {
  const op = opName(r.kind)
  const version = splitVersionId(r.id).version || r.target
  if (r.ok) return r.kind === 'rollback' ? t('coreVersions.rolledBack', { version }) : t('coreVersions.opOk', { op, version })
  const reason = errorText(new ApiError(0, r.code, r.message))
  if (r.code === 'core_no_stats' && r.id) return t('coreVersions.installedNoStats', { version })
  return version ? t('coreVersions.opVersionFailed', { op, version, reason }) : t('coreVersions.opFailed', { op, reason })
}

/** 要切换到的已安装版本是否需要"接受流量统计不可用"。 */
export function needsAcceptance(v: Pick<InstalledVersion, 'v2ray_api'>): boolean {
  return !v.v2ray_api
}

/** 可以删除：当前与上一个（回滚要用）不能删。 */
export function canDelete(id: string, current: string, previous: string): boolean {
  return id !== current && id !== previous
}
