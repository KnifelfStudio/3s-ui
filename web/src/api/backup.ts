import { download, request, upload } from './client'

/** 导入成功（已校验、就绪）：面板随即重启，换上备份里的数据。 */
export interface Restored {
  /** 恢复后的面板路径（备份里的那个），重启后只在这个路径下可用。 */
  panel_path: string
  /** 恢复后登录用的管理员用户名。 */
  username: string
  /** 备份的时间（RFC 3339）。 */
  created_at: string
  /** 导入前自动备份的当前数据，相对数据目录；没有当前数据时为空。 */
  pre_restore: string
}

/** 导出全部数据。passphrase 非空时整个文件用它加密。 */
export const exportBackup = (passphrase: string) => download('POST', 'backup/export', { passphrase })

/** 导入备份，替换全部数据。口令字段必须排在文件前面：后端流式读取文件，读到它时要已经知道口令。 */
export function importBackup(file: File, passphrase: string) {
  const form = new FormData()
  if (passphrase) form.append('passphrase', passphrase)
  form.append('archive', file)
  return upload<Restored>('backup/import', form)
}

/** 定时备份目标的一项配置，表单按它渲染。秘密字段的值绝不经 API 返回，只有 BackupSchedule.set 里的"已设置"。 */
export interface BackupTargetField {
  id: string
  label: string
  /** 只写不读：保存时留空表示保持原值。其余字段照常回显，留空就是清空。 */
  secret: boolean
  required: boolean
  /** 占位示例。 */
  hint: string
  /** 非空时只能取其中之一，留空取第一个。 */
  options: string[]
}

/** 后端注册表里的一种目标（本地目录、WebDAV、S3），新增目标不用改前端。 */
export interface BackupTarget {
  id: string
  name: string
  /** 备份会离开这台服务器：必须设口令。 */
  remote: boolean
  fields: BackupTargetField[]
}

/** 最近一次定时或立即备份的结果。 */
export interface BackupStatus {
  last_run_at: string | null
  last_ok_at: string | null
  /** 最近一次失败的原因，成功即清空。 */
  last_error: string
  /** 最近一次成功的文件名与大小。 */
  last_file: string
  last_size: number
  /** 最近一次成功后目标上定时备份的份数；0 表示没能列出。 */
  files: number
}

export interface BackupSchedule {
  enabled: boolean
  every_hours: number
  keep: number
  target: string
  /** 当前目标的普通字段。 */
  config: Record<string, string>
  /** 当前目标的秘密字段是否已设置。 */
  set: Record<string, boolean>
  passphrase_set: boolean
  /** 保存过计划（才能立即备份）。 */
  configured: boolean
  /** 有一次备份在进行或排队。 */
  running: boolean
  next_run_at: string | null
  status: BackupStatus
  targets: BackupTarget[]
}

/** PUT 的 body：整体替换。 */
export interface BackupScheduleUpdate {
  enabled: boolean
  every_hours: number
  keep: number
  target: string
  config: Record<string, string>
  /** 非空即更换，不带保持。 */
  passphrase?: string
  clear_passphrase?: boolean
}

export const getBackupSchedule = () => request<BackupSchedule>('GET', 'backup/schedule')
export const updateBackupSchedule = (body: BackupScheduleUpdate) => request<BackupSchedule>('PUT', 'backup/schedule', body)
/** 202：在后台执行，结果看 status；已有一次在进行时 409。 */
export const runBackup = () => request<BackupSchedule>('POST', 'backup/run')
