// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h } from 'vue'
import type { Restored } from '../api/backup'
import * as backupApi from '../api/backup'
import { setUnauthorizedHold } from '../api/client'
import { useBackup } from './useBackup'

vi.mock('../api/backup', () => ({ importBackup: vi.fn(), exportBackup: vi.fn() }))
vi.mock('../api/client', () => ({ setUnauthorizedHold: vi.fn() }))

const importBackup = vi.mocked(backupApi.importBackup)
const hold = vi.mocked(setUnauthorizedHold)

const restored: Restored = { panel_path: '/p/', username: 'admin', created_at: '2026-11-26T00:00:00Z', pre_restore: '' }
const file = new File(['x'], 'b.tar.gz')

/** 在一个真实的组件里调用 useBackup（它依赖 onBeforeUnmount），返回 importNow 与卸载函数。 */
function mountBackup() {
  let backup!: ReturnType<typeof useBackup>
  const app = createApp(
    defineComponent({
      setup() {
        backup = useBackup()
        return () => h('div')
      },
    }),
  )
  app.mount(document.createElement('div'))
  return { importNow: backup.importNow, unmount: () => app.unmount() }
}

/** 手动完成的上传，模拟"几百 MiB 的备份要传好一阵"。 */
function slowImport() {
  let finish!: () => void
  let fail!: (e: Error) => void
  importBackup.mockImplementationOnce(
    () =>
      new Promise<Restored>((resolve, reject) => {
        finish = () => resolve(restored)
        fail = reject
      }),
  )
  return { finish: () => finish(), fail: (e: Error) => fail(e) }
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('useBackup 的 401 暂缓', () => {
  it('导入成功后暂缓，组件卸载时解除', async () => {
    importBackup.mockResolvedValueOnce(restored)
    const { importNow, unmount } = mountBackup()

    await expect(importNow(file, '')).resolves.toBe(restored)
    expect(hold).toHaveBeenCalledTimes(1)
    expect(hold).toHaveBeenLastCalledWith(true)

    unmount()
    expect(hold).toHaveBeenLastCalledWith(false)
  })

  it('导入失败不暂缓', async () => {
    importBackup.mockRejectedValueOnce(new Error('bad'))
    const { importNow } = mountBackup()

    await expect(importNow(file, '')).rejects.toThrow('bad')
    expect(hold).not.toHaveBeenCalled()
  })

  // 上传中途关掉弹窗：请求不会被中止，服务端照样导入并重启。之后响应才回来，不能留下一个没人解除的暂缓，
  // 否则这一轮页面会话里所有 401 都不再跳登录页。
  it('上传中途卸载，响应回来后不再暂缓，最终是解除状态', async () => {
    const upload = slowImport()
    const { importNow, unmount } = mountBackup()

    const pending = importNow(file, '')
    unmount()
    expect(hold).toHaveBeenLastCalledWith(false)

    upload.finish()
    await expect(pending).resolves.toBe(restored)
    expect(hold).not.toHaveBeenCalledWith(true)
    expect(hold).toHaveBeenLastCalledWith(false)
  })
})
