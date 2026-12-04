// @vitest-environment happy-dom
import { createApp, h, nextTick, ref } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import { i18n } from '../i18n'
import PasswordInput from './PasswordInput.vue'

const roots: HTMLElement[] = []
function mount(attrs: Record<string, unknown> = {}) {
  const value = ref('')
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp({
    render: () => h(PasswordInput, { modelValue: value.value, 'onUpdate:modelValue': (v: string) => (value.value = v), ...attrs }),
  })
    .use(i18n)
    .mount(el)
  return { el, value, input: el.querySelector('input')!, toggle: el.querySelector('button')! }
}
afterEach(() => roots.splice(0).forEach((el) => el.remove()))

describe('PasswordInput', () => {
  it('toggles between hidden and visible, and the button name follows', async () => {
    const { input, toggle } = mount()
    expect(input.type).toBe('password')
    expect(toggle.type).toBe('button')
    expect(toggle.getAttribute('aria-label')).toBe('显示密码')

    toggle.click()
    await nextTick()
    expect(input.type).toBe('text')
    expect(toggle.getAttribute('aria-label')).toBe('隐藏密码')

    toggle.click()
    await nextTick()
    expect(input.type).toBe('password')
  })

  it('reflects v-model both ways', async () => {
    const { value, input } = mount()
    input.value = 'secret'
    input.dispatchEvent(new Event('input'))
    await nextTick()
    expect(value.value).toBe('secret')

    value.value = 'changed'
    await nextTick()
    expect(input.value).toBe('changed')
  })

  it('passes id, autocomplete, placeholder and disabled to the inner input', () => {
    const { input, toggle } = mount({ id: 'pw', autocomplete: 'current-password', placeholder: '••••', disabled: true })
    expect(input.id).toBe('pw')
    expect(input.autocomplete).toBe('current-password')
    expect(input.placeholder).toBe('••••')
    expect(input.disabled).toBe(true)
    expect(toggle.disabled).toBe(true)
  })
})
