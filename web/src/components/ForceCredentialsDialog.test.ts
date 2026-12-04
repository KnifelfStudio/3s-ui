// @vitest-environment happy-dom
import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuth } from '../composables/useAuth'
import { i18n } from '../i18n'
import ForceCredentialsDialog from './ForceCredentialsDialog.vue'

const api = vi.hoisted(() => ({ login: vi.fn(), updateAccount: vi.fn() }))
vi.mock('../api/auth', () => api)

let mounted: { app: App; el: HTMLElement } | undefined
const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}
async function mount() {
  api.login.mockResolvedValue({ username: 'admin', must_change: true })
  await useAuth().login('admin', 'admin')
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp(ForceCredentialsDialog).use(i18n)
  app.mount(el)
  mounted = { app, el }
  await flush()
  // 对话框渲染在 body 的 portal 里
  return [...document.body.querySelectorAll('input')] as HTMLInputElement[]
}
const fill = async (input: HTMLInputElement, value: string) => {
  input.value = value
  input.dispatchEvent(new Event('input'))
  await flush()
}
const submit = async () => {
  document.body.querySelector<HTMLButtonElement>('button[type=submit]')!.click()
  await flush()
}

beforeEach(() => {
  api.updateAccount.mockReset()
})
afterEach(() => {
  mounted?.app.unmount()
  mounted?.el.remove()
  document.body.innerHTML = ''
})

describe('ForceCredentialsDialog', () => {
  it.each([
    { name: 'the username is unchanged', username: 'admin', pw: 'long-enough-1', confirm: 'long-enough-1' },
    { name: 'the password is short', username: 'owner', pw: 'short', confirm: 'short' },
    { name: 'the confirmation differs', username: 'owner', pw: 'long-enough-1', confirm: 'long-enough-2' },
  ])('does not submit when $name', async ({ username, pw, confirm }) => {
    const [u, p, c] = await mount()
    await fill(u, username)
    await fill(p, pw)
    await fill(c, confirm)
    await submit()
    expect(api.updateAccount).not.toHaveBeenCalled()
  })

  it('sends both the new username and the new password, then clears the must-change state', async () => {
    api.updateAccount.mockResolvedValue({ username: 'owner', must_change: false })
    const [u, p, c] = await mount()
    await fill(u, 'owner')
    await fill(p, 'long-enough-1')
    await fill(c, 'long-enough-1')
    await submit()
    expect(api.updateAccount).toHaveBeenCalledWith({ username: 'owner', new_password: 'long-enough-1' })
    expect(useAuth().mustChange.value).toBe(false)
  })
})
