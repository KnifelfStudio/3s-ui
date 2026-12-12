// @vitest-environment happy-dom
import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Cert } from '../api/certs'
import type { InboundInput, ProtocolInfo } from '../api/inbounds'
import { i18n, t } from '../i18n'
import InboundDialog from './InboundDialog.vue'
import OptionalSelect from './OptionalSelect.vue'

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
function mountApp(render: () => ReturnType<typeof h>) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({ render }).use(i18n)
  app.mount(el)
  apps.push({ app, el })
}

const PROTOCOLS: ProtocolInfo[] = [
  { protocol: 'vless', tls_modes: ['reality', 'tls', 'none'], transports: ['tcp', 'ws', 'grpc'], user_routing: true, network: 'tcp', multiplex: true, tls_tuning: { sni: true, alpn: true, versions: true } },
  { protocol: 'snell', tls_modes: ['none'], transports: [], user_routing: false, network: 'tcp', multiplex: false, tls_tuning: { sni: false, alpn: false, versions: false } },
]

function mountDialog(submit: (input: InboundInput, id: number | null) => Promise<void>) {
  mountApp(() => h(InboundDialog, { modelValue: true, target: null, protocols: PROTOCOLS, certs: [], nodeHost: '', submit, 'onUpdate:modelValue': () => {} }))
}
const submitButton = () => document.body.querySelector<HTMLButtonElement>('button[type="submit"]')!
// 按标签文字找控件：FormField 把标签的 for 指向控件的 id，用户看到的就是这层关联，所以不挑 maxlength 之类的实现细节。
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
const typeName = (value: string) => fill(t('inbounds.name'), value)
// reka 的页签在 mousedown 上切换
async function openTab(label: string) {
  const tab = [...document.body.querySelectorAll<HTMLElement>('[role="tab"]')].find((x) => x.textContent?.trim() === label)!
  tab.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
  tab.click()
  await flush()
}

describe('InboundDialog', () => {
  it('saves from the basic tab alone: only the name is required, unvisited tabs contribute their defaults', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    mountDialog(submit)
    await flush()

    // 名称为空时不能保存
    expect(submitButton().disabled).toBe(true)
    await typeName('my-inbound')
    expect(submitButton().disabled).toBe(false)

    submitButton().click()
    await flush()
    expect(submit).toHaveBeenCalledTimes(1)
    const [input, id] = submit.mock.calls[0]
    expect(id).toBeNull()
    // 没看过「传输」「安全」页：Reality 与 TCP 仍随默认值一起提交
    expect(input).toMatchObject({ name: 'my-inbound', protocol: 'vless', port: 0, tls: { mode: 'reality' }, transport: { type: 'tcp' } })
  })

  it('fills SNI with the preselected certificate domain', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    const tlsOnly: ProtocolInfo = { ...PROTOCOLS[0], tls_modes: ['tls'] }
    const cert = { id: 7, domain: 'a.example.com', names: ['a.example.com'], status: 'issued', not_after: null } as Cert
    mountApp(() => h(InboundDialog, { modelValue: true, target: null, protocols: [tlsOnly], certs: [cert], nodeHost: '', submit, 'onUpdate:modelValue': () => {} }))
    await flush()
    await typeName('tls-inbound')
    submitButton().click()
    await flush()
    expect(submit.mock.calls[0][0]).toMatchObject({ tls: { mode: 'tls', cert_id: 7, server_name: 'a.example.com' } })
  })

  it('offers multiplex on the advanced tab only for protocols that support it, padding only once it is on', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    mountDialog(submit)
    await flush()
    await typeName('mux')
    await openTab(t('common.advanced'))
    expect(document.body.textContent).toContain(t('inbounds.multiplex'))
    expect(document.body.textContent).not.toContain(t('inbounds.multiplexPadding'))

    const toggle = [...document.body.querySelectorAll<HTMLElement>('[role="switch"]')].find((x) => x.closest('[data-slot="field"], div')?.textContent?.includes(t('inbounds.multiplex')) ?? false)!
    toggle.click()
    await flush()
    expect(document.body.textContent).toContain(t('inbounds.multiplexPadding'))

    submitButton().click()
    await flush()
    expect(submit.mock.calls[0][0]).toMatchObject({ options: { multiplex: true } })
  })

  it('does not mount inactive tab content, so the form state must live outside it', async () => {
    mountDialog(vi.fn().mockResolvedValue(undefined))
    await flush()
    // 只有基础页的内容在 DOM 里；这正是 draft 放在对话框而不是页签里的原因（上一条测试盯着它）
    const labels = [...document.body.querySelectorAll('[role="tabpanel"] label')].map((l) => l.textContent?.trim())
    expect(labels).toEqual([t('inbounds.protocol'), t('inbounds.name'), t('inbounds.portLabel'), t('inbounds.nodeAddress'), t('inbounds.listenAddress')])
  })

  it('keeps a value edited on one tab across switching to another tab and back, and submits it', async () => {
    const submit = vi.fn().mockResolvedValue(undefined)
    mountDialog(submit)
    await flush()

    await typeName('my-inbound')
    await fill(t('inbounds.portLabel'), '23456')
    await openTab(t('inbounds.tabSecurity'))
    await fill(t('inbounds.handshakeServer'), 'example.org')

    // 基础页回来：名称、端口还在；再回安全页：伪装站点还在（切走时那一页的内容被卸载了）
    await openTab(t('common.basic'))
    expect(control(t('inbounds.name')).value).toBe('my-inbound')
    expect(control(t('inbounds.portLabel')).value).toBe('23456')
    await openTab(t('inbounds.tabSecurity'))
    expect(control(t('inbounds.handshakeServer')).value).toBe('example.org')

    submitButton().click()
    await flush()
    expect(submit).toHaveBeenCalledTimes(1)
    expect(submit.mock.calls[0][0]).toMatchObject({ name: 'my-inbound', port: 23456, tls: { mode: 'reality', reality: { handshake_server: 'example.org' } } })
  })
})

describe('OptionalSelect', () => {
  // reka 的 Select 不收空字符串的选项值（会抛错）：空值要靠哨兵，对外仍是 ''
  const items: { label: string; value: '1.2' | '1.3' }[] = [
    { label: 'TLS 1.2', value: '1.2' },
    { label: 'TLS 1.3', value: '1.3' },
  ]

  it('renders an empty model as the "not set" option without throwing', async () => {
    const model = ref<'1.2' | '1.3' | ''>('')
    mountApp(() => h(OptionalSelect<'1.2' | '1.3'>, { modelValue: model.value, 'onUpdate:modelValue': (v: '1.2' | '1.3' | '') => (model.value = v), items, emptyLabel: '缺省（1.2）' }))
    await flush()
    expect(document.body.querySelector('[role="combobox"]')!.textContent).toContain('缺省（1.2）')
  })

  it('shows the chosen option for a non-empty model', async () => {
    mountApp(() => h(OptionalSelect<'1.2' | '1.3'>, { modelValue: '1.3', items, emptyLabel: '缺省（1.2）' }))
    await flush()
    expect(document.body.querySelector('[role="combobox"]')!.textContent).toContain('TLS 1.3')
  })
})
