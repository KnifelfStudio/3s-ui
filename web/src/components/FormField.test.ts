// @vitest-environment happy-dom
import { createApp, h } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import { i18n } from '../i18n'
import FormField from './FormField.vue'

const roots: HTMLElement[] = []
type Scope = { id: string; invalid: boolean; describedby?: string }
function mount(fields: Record<string, unknown>[]) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp({
    render: () =>
      h(
        'div',
        fields.map((props) =>
          h(FormField, { label: '名称', ...props }, {
            // 调用方按文档把作用域里的 invalid、describedby 绑到控件上
            default: ({ id, invalid, describedby }: Scope) => h('input', { id, 'aria-invalid': invalid ? 'true' : undefined, 'aria-describedby': describedby }),
          }),
        ),
      ),
  })
    .use(i18n)
    .mount(el)
  return el
}
afterEach(() => roots.splice(0).forEach((el) => el.remove()))

describe('FormField', () => {
  it('points the label at the control through the slot id, and gives every field its own id', () => {
    const el = mount([{}, {}])
    const labels = [...el.querySelectorAll('label')]
    const inputs = [...el.querySelectorAll('input')]
    expect(labels).toHaveLength(2)
    for (const [i, label] of labels.entries()) {
      expect(label.htmlFor).not.toBe('')
      expect(label.htmlFor).toBe(inputs[i].id)
    }
    expect(inputs[0].id).not.toBe(inputs[1].id)
  })

  it('renders an error only when there is one', () => {
    expect(mount([{}]).querySelector('[data-slot="field-error"]')).toBeNull()
    expect(mount([{ error: '' }]).querySelector('[data-slot="field-error"]')).toBeNull()

    const el = mount([{ error: '不能为空' }])
    expect(el.querySelector('[data-slot="field-error"]')!.textContent?.trim()).toBe('不能为空')
    expect(el.querySelector('[data-slot="field"]')!.getAttribute('data-invalid')).toBe('true')
  })

  it('renders the description, and a hidden asterisk when required', () => {
    const el = mount([{ description: '用于登录', required: true }])
    expect(el.querySelector('[data-slot="field-description"]')!.textContent).toBe('用于登录')
    const star = el.querySelector('label span')!
    expect(star.textContent).toBe('*')
    expect(star.getAttribute('aria-hidden')).toBe('true')
    expect(mount([{}]).querySelector('label span')).toBeNull()
  })

  describe('slot scope for the control', () => {
    const input = (el: HTMLElement) => el.querySelector('input')!
    const target = (el: HTMLElement) => input(el).getAttribute('aria-describedby')

    it('describedby is absent when there is neither a description nor an error, and invalid is off', () => {
      const el = mount([{}])
      expect(input(el).hasAttribute('aria-describedby')).toBe(false)
      expect(input(el).hasAttribute('aria-invalid')).toBe(false)
    })

    it('lists only the description id when only a description is set, and the id exists on that element', () => {
      const el = mount([{ description: '用于登录' }])
      const id = target(el)!
      expect(id.split(' ')).toHaveLength(1)
      expect(el.querySelector(`[id="${id}"]`)!.getAttribute('data-slot')).toBe('field-description')
      expect(input(el).hasAttribute('aria-invalid')).toBe(false)
    })

    it('lists the error id when only an error is set, and marks the control invalid', () => {
      const el = mount([{ error: '不能为空' }])
      const id = target(el)!
      expect(id.split(' ')).toHaveLength(1)
      expect(el.querySelector(`[id="${id}"]`)!.getAttribute('data-slot')).toBe('field-error')
      expect(input(el).getAttribute('aria-invalid')).toBe('true')
    })

    it('lists the description and then the error when both are set, each id on its own element', () => {
      const el = mount([{ description: '用于登录', error: '不能为空' }])
      const [descId, errorId] = target(el)!.split(' ')
      expect(el.querySelector(`[id="${descId}"]`)!.getAttribute('data-slot')).toBe('field-description')
      expect(el.querySelector(`[id="${errorId}"]`)!.getAttribute('data-slot')).toBe('field-error')
      expect(descId).not.toBe(errorId)
    })

    it('an empty error counts as no error', () => {
      const el = mount([{ description: '用于登录', error: '' }])
      expect(target(el)!.split(' ')).toHaveLength(1)
      expect(input(el).hasAttribute('aria-invalid')).toBe(false)
    })
  })
})
