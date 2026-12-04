// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'
import { useAuth } from '../composables/useAuth'
import { i18n } from '../i18n'
import AccountCard from './AccountCard.vue'

const api = vi.hoisted(() => ({ login: vi.fn(), updateAccount: vi.fn() }))
vi.mock('../api/auth', () => api)

const mounted: { app: App; el: HTMLElement }[] = []
async function mount() {
  api.login.mockResolvedValue({ username: 'admin' })
  await useAuth().login('admin', 'x')
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp(AccountCard).use(i18n)
  app.mount(el)
  mounted.push({ app, el })
  await nextTick()
  const [username, newPassword, confirmPassword] = [...el.querySelectorAll('input')]
  return { el, username, newPassword, confirmPassword }
}
// 花括号：beforeEach 返回函数会被当作清理钩子去调用，mockReset 恰好返回的是 mock 本身
beforeEach(() => {
  api.updateAccount.mockReset()
})
afterEach(() => {
  mounted.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
})

const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}
// Input 的 v-model 经 watch 往外发，要等一轮渲染才到表单状态。
const fill = async (input: HTMLInputElement, value: string) => {
  input.value = value
  input.dispatchEvent(new Event('input'))
  await flush()
}
const submit = async (el: HTMLElement) => {
  el.querySelector<HTMLButtonElement>('button[type=submit]')!.click()
  await flush()
}
/** 输入框的无障碍错误：aria-invalid 与 aria-describedby 指向的文字（说明与错误都会连上，只取错误那一个）。 */
const errorOf = (input: HTMLInputElement) => {
  const ids = (input.getAttribute('aria-describedby') ?? '').split(' ').filter((id) => id.endsWith('-error'))
  return { invalid: input.getAttribute('aria-invalid') === 'true', text: ids.map((id) => document.getElementById(id)?.textContent?.trim()).join('') }
}
/** 整张表单的提示条（Notice）；输入框下面的错误文字也是 role=alert，但不是提示条。 */
const alerts = (el: HTMLElement) => [...el.querySelectorAll('[data-slot=alert]')].map((a) => a.textContent?.trim())

describe('AccountCard validation', () => {
  // 校验只在提交时跑、只报第一个问题；有对应输入框的挂在它身上（读屏器聚焦时读出），否则是整张表单的提示。
  it.each([
    { name: 'empty username', username: '', newPw: '', confirm: '', field: 'username', message: '用户名不能为空' },
    { name: 'short password', username: 'admin', newPw: 'abc', confirm: 'abc', field: 'newPassword', message: '新密码至少 8 位' },
    { name: 'mismatch', username: 'admin', newPw: 'abcdefgh1', confirm: 'abcdefgh2', field: 'confirmPassword', message: '两次输入的新密码不一致' },
  ] as const)('shows "$message" on the $field input and does not submit ($name)', async ({ username, newPw, confirm, field, message }) => {
    const m = await mount()
    await fill(m.username, username)
    await fill(m.newPassword, newPw)
    await fill(m.confirmPassword, confirm)
    await submit(m.el)

    const inputs = { username: m.username, newPassword: m.newPassword, confirmPassword: m.confirmPassword }
    for (const [key, input] of Object.entries(inputs)) {
      expect(errorOf(input), key).toEqual(key === field ? { invalid: true, text: message } : { invalid: false, text: '' })
    }
    expect(alerts(m.el)).toEqual([])
    expect(api.updateAccount).not.toHaveBeenCalled()
  })

  it('shows "nothing changed" as a form-level alert, not on any input', async () => {
    const m = await mount()
    await submit(m.el)
    expect(alerts(m.el)).toEqual(['没有需要修改的内容'])
    expect([m.username, m.newPassword, m.confirmPassword].map((i) => errorOf(i).invalid)).toEqual([false, false, false])
    expect(api.updateAccount).not.toHaveBeenCalled()
  })

  it('clears the previous problem on the next submit', async () => {
    const m = await mount()
    await fill(m.newPassword, 'abc')
    await submit(m.el)
    expect(errorOf(m.newPassword).invalid).toBe(true)

    await fill(m.newPassword, 'abcdefgh1')
    await fill(m.confirmPassword, 'abcdefgh1')
    api.updateAccount.mockResolvedValue({ username: 'admin' })
    await submit(m.el)
    expect(errorOf(m.newPassword).invalid).toBe(false)
  })

  it('keeps autocomplete hints so password managers fill the right fields', async () => {
    const m = await mount()
    expect([m.username, m.newPassword, m.confirmPassword].map((i) => i.autocomplete)).toEqual(['username', 'new-password', 'new-password'])
  })
})

describe('AccountCard submit', () => {
  it('sends only what changed, then clears the password fields and says saved', async () => {
    const m = await mount()
    api.updateAccount.mockResolvedValue({ username: 'admin' })
    await fill(m.newPassword, 'abcdefgh1')
    await fill(m.confirmPassword, 'abcdefgh1')
    await submit(m.el)

    expect(api.updateAccount).toHaveBeenCalledExactlyOnceWith({ username: undefined, new_password: 'abcdefgh1' })
    expect(alerts(m.el)).toEqual(['已保存。修改密码后，其他设备上的登录会全部退出，所有 API Token 也会被撤销。'])
    expect([m.newPassword.value, m.confirmPassword.value]).toEqual(['', ''])
    expect(m.username.value).toBe('admin')
  })

  it('shows a server error as a form-level alert and keeps the input', async () => {
    const m = await mount()
    api.updateAccount.mockRejectedValue(new ApiError(500, 'boom', 'x'))
    await fill(m.newPassword, 'abcdefgh1')
    await fill(m.confirmPassword, 'abcdefgh1')
    await submit(m.el)

    expect(alerts(m.el)).toEqual(['请求失败（500 boom）'])
    expect(m.newPassword.value).toBe('abcdefgh1')
  })
})
