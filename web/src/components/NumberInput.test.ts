// @vitest-environment happy-dom
import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import NumberInput from './NumberInput.vue'

const apps: { app: App; el: HTMLElement }[] = []
afterEach(() => {
  apps.splice(0).forEach(({ app, el }) => {
    app.unmount()
    el.remove()
  })
})

const flush = async () => {
  for (let i = 0; i < 4; i++) await nextTick()
}
function mount(initial: number | null, props: Record<string, unknown> = {}, slots: Record<string, () => unknown> = {}) {
  const model = ref<number | null>(initial)
  const el = document.createElement('div')
  document.body.appendChild(el)
  const app = createApp({
    render: () => h(NumberInput, { modelValue: model.value, 'onUpdate:modelValue': (v: number | null) => (model.value = v), ...props }, slots),
  })
  app.mount(el)
  apps.push({ app, el })
  return { model, el, input: el.querySelector('input')! }
}
// 真实输入：先改值，失焦时才应用到模型
async function type(input: HTMLInputElement, value: string) {
  input.value = value
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('blur'))
  await flush()
}

describe('NumberInput', () => {
  it('shows the model and maps an emptied field to null (reka emits undefined)', async () => {
    const { model, input } = mount(8080)
    await flush()
    expect(input.value).toBe('8080') // 缺省不分千位
    await type(input, '')
    expect(model.value).toBeNull()
  })

  it('writes a typed number back to the model', async () => {
    const { model, input } = mount(null)
    await type(input, '443')
    expect(model.value).toBe(443)
  })

  it('clamps to min and max', async () => {
    const { model, input } = mount(null, { min: 1, max: 65535 })
    await type(input, '70000')
    expect(model.value).toBe(65535)
  })

  it('lands id and aria attributes on the input element, so FormField labels and descriptions still work', async () => {
    const { el, input } = mount(null, { id: 'f1', 'aria-invalid': true, 'aria-describedby': 'f1-desc', placeholder: '自动' })
    await flush()
    expect(input.id).toBe('f1')
    expect(input.getAttribute('aria-invalid')).toBe('true')
    expect(input.getAttribute('aria-describedby')).toBe('f1-desc')
    expect(input.placeholder).toBe('自动')
    // 外层容器上不带这些属性
    expect(el.querySelectorAll('[id="f1"]')).toHaveLength(1)
  })

  it('snaps to whole steps by default, and keeps decimals with stepSnapping=false', async () => {
    const snapped = mount(null)
    await type(snapped.input, '2.5')
    expect(Number.isInteger(snapped.model.value)).toBe(true)

    const free = mount(null, { stepSnapping: false, formatOptions: { useGrouping: false, maximumFractionDigits: 3 } })
    await type(free.input, '2.5')
    expect(free.model.value).toBe(2.5)
  })

  it('renders the suffix slot', async () => {
    const { el } = mount(3, {}, { suffix: () => 's' })
    await flush()
    expect(el.textContent).toContain('s')
  })

  it('disables the input', async () => {
    const { input } = mount(3, { disabled: true })
    await flush()
    expect(input.disabled).toBe(true)
  })
})
