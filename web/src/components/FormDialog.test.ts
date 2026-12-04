// @vitest-environment happy-dom
import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n } from '../i18n'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'

// 对话框内容传送到 body，所以都从 document.body 里找。
const apps: { app: App; el: HTMLElement }[] = []
function mount(busy: boolean) {
  const onUpdate = vi.fn()
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({
    render: () => h(FormDialog, { modelValue: true, 'onUpdate:modelValue': onUpdate, title: '上传证书', busy }, () => '正文'),
  }).use(i18n)
  app.mount(el)
  apps.push({ app, el })
  return onUpdate
}
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
})

const dialog = () => document.body.querySelector('[role="dialog"]')
const closeButton = () => document.body.querySelector('[data-slot="dialog-close"]')
const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}
const pressEscape = async () => {
  // cancelable：真实按键是可取消的，组件靠 preventDefault 拦下
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await flush()
}

describe('FormDialog', () => {
  it('shows the close button when idle and hides it while busy', async () => {
    mount(false)
    await flush()
    expect(closeButton()).not.toBeNull()
    apps.splice(0).forEach(({ app, el }) => {
      app.unmount()
      el.remove()
    })
    mount(true)
    await flush()
    expect(dialog()).not.toBeNull()
    expect(closeButton()).toBeNull()
  })

  it('closes on Escape when idle', async () => {
    const onUpdate = mount(false)
    await flush()
    await pressEscape()
    expect(onUpdate).toHaveBeenCalledWith(false)
  })

  it('ignores Escape while busy', async () => {
    const onUpdate = mount(true)
    await flush()
    await pressEscape()
    expect(onUpdate).not.toHaveBeenCalledWith(false)
    expect(dialog()).not.toBeNull()
  })

  // 点遮罩不关：填了一半的表单（如粘贴的私钥）不该因误点丢失，空闲与提交中都一样。
  it.each([false, true])('does not close on an outside pointerdown (busy=%s)', async (busy) => {
    const onUpdate = mount(busy)
    await flush()
    await new Promise((r) => setTimeout(r, 20)) // reka 的外部点击监听是挂载后延一拍才注册的
    const overlay = document.body.querySelector('[data-slot="dialog-overlay"]')!
    overlay.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, pointerType: 'mouse', button: 0 }))
    overlay.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flush()
    expect(onUpdate).not.toHaveBeenCalledWith(false)
    expect(dialog()).not.toBeNull()
  })
})

describe('FormDialog 提示条滚动', () => {
  // 保存失败的错误出现在正文顶部，用户滚到下面点保存时它落在可视区之外：出现或换文字都要把它滚进来。
  // 只认错误色的 Notice：信息、警告提示和字段校验错误是随输入出现的，滚它们会让正文在打字时乱跳。
  const original = Element.prototype.scrollIntoView
  const scrollIntoView = vi.fn()
  afterEach(() => {
    Element.prototype.scrollIntoView = original
    scrollIntoView.mockReset()
  })

  /** 挂载一个正文为 input + content() 的对话框；content 读的响应式状态在挂载之后才变，模拟「后来才出现」。 */
  async function mountWith(content: () => unknown) {
    Element.prototype.scrollIntoView = scrollIntoView
    const el = document.createElement('div')
    document.body.appendChild(el)
    const app = createApp({
      render: () => h(FormDialog, { modelValue: true, title: '标题' }, () => [h('input'), content()]),
    }).use(i18n)
    app.mount(el)
    apps.push({ app, el })
    await flush()
  }
  const settle = async () => {
    await flush()
    await new Promise((r) => setTimeout(r, 0)) // MutationObserver 的回调晚于 Vue 的刷新
  }

  it('scrolls an error notice into view when it appears and when its text changes', async () => {
    const error = ref('')
    // 正文是真的 Notice（文字作为数组子节点：换文字时 Vue 只改文本节点本身，即 characterData）
    await mountWith(() => (error.value ? h(Notice, { tone: 'error' }, () => [error.value]) : null))
    await settle()
    expect(scrollIntoView).not.toHaveBeenCalled() // 没有提示条就不动

    error.value = '保存失败'
    await settle()
    expect(scrollIntoView).toHaveBeenCalledTimes(1)
    expect(scrollIntoView).toHaveBeenCalledWith({ block: 'nearest' })

    error.value = '换了一条'
    await settle()
    expect(scrollIntoView).toHaveBeenCalledTimes(2)
  })

  // 都是 role=alert，但都不是保存失败：信息与警告随输入出现（如填了 geosite 后正文末尾的说明），字段错误边输入边变。
  it.each([
    ['an info notice', () => h(Notice, { tone: 'info' }, () => ['说明'])],
    ['a warning notice', () => h(Notice, { tone: 'warning' }, () => ['注意'])],
    ['a field error', () => h(FormField, { label: '字段', error: '格式不对' }, { default: ({ id }: { id: string }) => h('input', { id }) })],
    ['a bare role=alert', () => h('div', { role: 'alert' }, ['别的'])],
  ])('does not scroll when %s appears or changes', async (_name, make) => {
    const show = ref(false)
    await mountWith(() => (show.value ? make() : null))
    show.value = true
    await settle()
    expect(document.body.querySelector('[role="alert"]')).not.toBeNull() // 确实出现了
    expect(scrollIntoView).not.toHaveBeenCalled()
  })
})
