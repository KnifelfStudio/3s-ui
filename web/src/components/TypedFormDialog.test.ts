// @vitest-environment happy-dom
import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'
import { i18n, t } from '../i18n'
import type { FormType, TypedInput, TypedItem } from '../utils/outbounds'
import TypedFormDialog from './TypedFormDialog.vue'

const apps: { app: App; el: HTMLElement }[] = []
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
  document.body.innerHTML = ''
})

const flush = async () => {
  for (let i = 0; i < 6; i++) await nextTick()
}

// 后端字段目录的 11 种字段种类，分散在三种类型里：
// socks 有文本、数字、下拉、密码（基础页）与可空的单选、开关（高级页）；
// selector 有多选（outbounds）与成员单选（member）；wireguard 有只写的密钥（secret）、逗号/空白分隔的列表（list）与 DNS 服务器单选（dns_server）。
const CATALOG: { types: FormType[] } = {
  types: [
    {
      type: 'socks',
      name: 'SOCKS5',
      fields: [
        { id: 'server', label: '服务器', kind: 'text', required: true, advanced: false },
        { id: 'port', label: '端口', kind: 'number', required: true, advanced: false, hint: '1080' },
        { id: 'version', label: '版本', kind: 'select', required: false, advanced: false, options: ['5', '4a'] },
        { id: 'password', label: '密码', kind: 'password', required: false, advanced: false },
        { id: 'detour', label: '前置出站', kind: 'outbound', required: false, advanced: true },
        { id: 'tls', label: 'TLS', kind: 'bool', required: false, advanced: true },
      ],
    },
    {
      type: 'selector',
      name: '手动选择',
      fields: [
        { id: 'members', label: '成员', kind: 'outbounds', required: true, advanced: false },
        { id: 'default', label: '缺省选中', kind: 'member', required: false, advanced: false },
      ],
    },
    {
      type: 'wireguard',
      name: 'WireGuard',
      fields: [
        { id: 'private_key', label: '私钥', kind: 'secret', required: true, advanced: false },
        { id: 'allowed_ips', label: '允许的地址', kind: 'list', required: false, advanced: false },
        { id: 'resolver', label: '解析用 DNS', kind: 'dns_server', required: false, advanced: true },
      ],
    },
  ],
}

// 先以关闭状态挂载、再打开：表单是在"打开"那一刻从对象（或第一种类型）读出来的，页面上也总是这样。
async function mountDialog(props: { target?: TypedItem | null; usedBy?: string[]; submit: (input: TypedInput, id: number | null) => Promise<void> }) {
  const closed = vi.fn()
  const open = ref(false)
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({
    render: () =>
      h(TypedFormDialog, {
        modelValue: open.value,
        noun: '出站',
        target: props.target ?? null,
        catalog: CATALOG,
        tagHint: 'hint',
        // 与页面一致：成员单选只能选已经是成员的，其余引用类字段从全部出站里选
        candidates: (f, d) => (f.kind === 'member' ? ((d.values.members as string[] | undefined) ?? []) : ['direct', 'other', 'third']),
        usedBy: props.usedBy ?? [],
        submit: props.submit,
        'onUpdate:modelValue': (open: boolean) => !open && closed(),
      }),
  }).use(i18n)
  app.mount(el)
  apps.push({ app, el })
  open.value = true
  await flush()
  return closed
}

const submitButton = () => document.body.querySelector<HTMLButtonElement>('button[type="submit"]')!
// 按标签文字找控件：FormField 把标签的 for 指向控件的 id，用户看到的就是这层关联。
function control(label: string) {
  const l = [...document.body.querySelectorAll('label')].find((x) => x.textContent?.trim() === label)
  return document.getElementById(l!.htmlFor) as HTMLInputElement
}
// 数字框要失焦才把输入应用到模型
async function fill(label: string, value: string) {
  const input = control(label)
  input.value = value
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('blur'))
  await flush()
}
// reka 的页签在 mousedown 上切换
async function openTab(label: string) {
  const tab = [...document.body.querySelectorAll<HTMLElement>('[role="tab"]')].find((x) => x.textContent?.trim() === label)!
  tab.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
  tab.click()
  await flush()
}

// reka 的下拉在 pointerdown 上打开、选项在 pointerup 上选中（鼠标），选项挂在 body 的门户里。
// 打开那一下的 pointerup（松开鼠标）会被它自己吞掉，所以先补上这一下，再点选项才算数。
async function openSelect(label: string) {
  const trigger = control(label)
  const mouse = (type: string) => new PointerEvent(type, { bubbles: true, cancelable: true, pointerType: 'mouse', button: 0 })
  trigger.dispatchEvent(mouse('pointerdown'))
  await flush()
  trigger.dispatchEvent(mouse('pointerup'))
  await flush()
}
async function choose(option: string) {
  const o = [...document.body.querySelectorAll<HTMLElement>('[role="option"]')].find((x) => x.textContent?.trim() === option)!
  o.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, cancelable: true, pointerType: 'mouse', button: 0 }))
  await flush()
}

describe('TypedFormDialog', () => {
  it('renders the basic and advanced controls and submits numbers as numbers, leaving unset optional fields out', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    const closed = await mountDialog({ submit })

    // 必填没填完：不能保存，页脚说还差哪几项
    expect(submitButton().disabled).toBe(true)
    expect(document.body.textContent).toContain(t('routing.form.missing', { list: ['服务器', '端口'].join(t('common.listSep')) }))

    await fill(t('routing.form.tag'), 'my-socks')
    await fill('服务器', 'proxy.example.com')
    await fill('端口', '1080')
    expect(submitButton().disabled).toBe(false)
    // 下拉缺省取第一个选项；密码是掩码框；可选字段的标签带"可选"
    expect(control(t('routing.form.optional', { label: '版本' })).textContent).toContain('5')
    expect(control(t('routing.form.optional', { label: '密码' })).type).toBe('password')

    // 高级页：可空的单选显示"不指定"（打开时不抛错），开关是关的
    await openTab(t('common.advanced'))
    expect(control(t('routing.form.optional', { label: '前置出站' })).textContent).toContain(t('routing.form.unset'))
    expect(document.body.textContent).toContain('TLS')

    submitButton().click()
    await flush()
    expect(submit).toHaveBeenCalledTimes(1)
    expect(submit.mock.calls[0]).toEqual([{ tag: 'my-socks', type: 'socks', options: { server: 'proxy.example.com', port: 1080, version: '5' } }, null])
    expect(closed).toHaveBeenCalledTimes(1)
  })

  it('multi-select submits members in pick order; the default select offers only members and clears when its member is removed', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    const items = () => [...document.body.querySelectorAll('[role="option"]')].map((o) => o.textContent?.trim())
    await mountDialog({ target: { id: 3, tag: 'grp', type: 'selector', options: {} }, submit })

    // 必填的成员没选：不能保存
    expect(submitButton().disabled).toBe(true)
    // 点选顺序与候选列表的顺序不同，提交时以点选顺序为准
    await openSelect('成员')
    await choose('third')
    await choose('direct')
    await choose('other')
    expect(control('成员').textContent).toBe('third, direct, other')
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flush()

    // 缺省选中只列成员（以及"不指定"），选了之后再把它从成员里去掉，就回到"不指定"
    const def = t('routing.form.optional', { label: '缺省选中' })
    await openSelect(def)
    expect(items()).toEqual([t('routing.form.unset'), 'third', 'direct', 'other'])
    await choose('direct')
    expect(control(def).textContent).toContain('direct')
    await openSelect('成员')
    await choose('direct')
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flush()
    expect(control(def).textContent).toContain(t('routing.form.unset'))

    // 重新选回 direct：排在最后
    await openSelect('成员')
    await choose('direct')
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flush()
    submitButton().click()
    await flush()
    expect(submit.mock.calls).toEqual([[{ tag: 'grp', type: 'selector', options: { members: ['third', 'other', 'direct'] } }, 3]])
  })

  it('editing keeps a write-only secret (placeholder, omitted when empty) and splits a list field into an array; an unset dns_server is left out', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    const target: TypedItem = { id: 5, tag: 'wg', type: 'wireguard', options: { allowed_ips: ['10.0.0.1/32', '10.0.0.2/32'] } }
    await mountDialog({ target, submit })

    // 编辑同一类型：必填的密钥读不到，但留空即保持，占位说明这一点，也不算缺项
    const secret = control('私钥') as HTMLInputElement
    expect(secret.type).toBe('password')
    expect(secret.placeholder).toBe(t('routing.form.keepSecret'))
    expect(submitButton().disabled).toBe(false)
    // 列表字段读成逗号分隔的文本，逗号、空白都能分隔，提交时是数组
    const label = t('routing.form.optional', { label: '允许的地址' })
    expect(control(label).value).toBe('10.0.0.1/32, 10.0.0.2/32')
    await fill(label, '10.1.0.0/24 10.2.0.0/24,10.3.0.0/24')

    // 高级页：没选的 DNS 服务器显示"不指定"（空值不抛错）
    await openTab(t('common.advanced'))
    expect(control(t('routing.form.optional', { label: '解析用 DNS' })).textContent).toContain(t('routing.form.unset'))

    submitButton().click()
    await flush()
    // 密钥留空、DNS 服务器没选：都不进 payload
    expect(submit.mock.calls).toEqual([[{ tag: 'wg', type: 'wireguard', options: { allowed_ips: ['10.1.0.0/24', '10.2.0.0/24', '10.3.0.0/24'] } }, 5]])
  })

  it('a new object has no secret placeholder and must set it; the dns_server select submits the chosen server', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    await mountDialog({ submit })
    await openSelect(t('routing.form.type'))
    await choose('WireGuard')
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flush()

    expect((control('私钥') as HTMLInputElement).placeholder).toBe('')
    await fill(t('routing.form.tag'), 'wg2')
    expect(submitButton().disabled).toBe(true)
    expect(document.body.textContent).toContain(t('routing.form.missing', { list: '私钥' }))
    await fill('私钥', 'k3y')
    expect(submitButton().disabled).toBe(false)

    await openTab(t('common.advanced'))
    const resolver = t('routing.form.optional', { label: '解析用 DNS' })
    await openSelect(resolver)
    expect([...document.body.querySelectorAll('[role="option"]')].map((o) => o.textContent?.trim())).toEqual([t('routing.form.unset'), 'direct', 'other', 'third'])
    await choose('other')

    submitButton().click()
    await flush()
    expect(submit.mock.calls).toEqual([[{ tag: 'wg2', type: 'wireguard', options: { private_key: 'k3y', resolver: 'other' } }, null]])
  })

  it('keeps the dialog open and shows the server error when saving fails (e.g. 409 referenced)', async () => {
    const submit = vi.fn().mockRejectedValue(new ApiError(409, 'conflict', 'outbound "x" is used by group "g" (member); remove those references first'))
    const closed = await mountDialog({ submit })
    await fill(t('routing.form.tag'), 'x')
    await fill('服务器', 'a.example.com')
    await fill('端口', '1')

    submitButton().click()
    await flush()
    expect(closed).not.toHaveBeenCalled()
    expect(document.body.querySelector('[role="alert"]')?.textContent).toContain(t('apiError.inUse', { name: 'x', refs: 'group "g" (member)' }))
    // 失败后可以再试：按钮不再转圈、没被锁住
    expect(submitButton().disabled).toBe(false)
  })

  it('locks the tag of an object that is still referenced (references are by tag)', async () => {
    const target: TypedItem = { id: 7, tag: 'proxy', type: 'socks', options: { server: 's', port: 1 } }
    await mountDialog({ target, usedBy: ['group g'], submit: vi.fn().mockResolvedValue(undefined) })
    expect(control(t('routing.form.tag')).disabled).toBe(true)
    expect(document.body.textContent).toContain(t('routing.form.tagInUse', { list: 'group g' }))
  })
})
