// @vitest-environment happy-dom
import { createApp, defineComponent, h, nextTick, type Component } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import { i18n } from '../../i18n'
import { NumberField, NumberFieldDecrement, NumberFieldIncrement } from './number-field'
import { Pagination, PaginationContent, PaginationFirst, PaginationItem, PaginationLast, PaginationNext, PaginationPrevious } from './pagination'
import { SidebarProvider } from './sidebar'
import { useSidebar } from './sidebar/utils'

// 生成物里的 reka-ui 组件自带英文 aria-label（"First Page"、"Increase"……），它们会盖住槽里的文字；
// 这里在真实挂载下确认我们的 t() 覆盖生效，而不是只看源码。
const roots: HTMLElement[] = []
function mount(component: Component) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  roots.push(el)
  createApp(component).use(i18n).mount(el)
  return el
}
afterEach(() => roots.splice(0).forEach((el) => el.remove()))

const labels = (el: HTMLElement) => [...el.querySelectorAll('[aria-label]')].map((n) => n.getAttribute('aria-label'))

describe('generated components expose translated accessible names', () => {
  it('pagination buttons', () => {
    const el = mount({
      render: () =>
        h(Pagination, { total: 50, itemsPerPage: 10, defaultPage: 2 }, () =>
          h(PaginationContent, null, () => [
            h(PaginationFirst),
            h(PaginationPrevious),
            h(PaginationItem, { value: 3 }),
            h(PaginationNext),
            h(PaginationLast),
          ]),
        ),
    })
    expect(labels(el)).toEqual(['首页', '上一页', '第 3 页', '下一页', '末页'])
  })

  it('number field steppers', () => {
    const el = mount({
      render: () => h(NumberField, { defaultValue: 1 }, () => [h(NumberFieldDecrement), h(NumberFieldIncrement)]),
    })
    expect(labels(el)).toEqual(['减少', '增加'])
  })
})

describe('sidebar provider', () => {
  it('keeps its state out of document.cookie and still emits update:open', async () => {
    document.cookie = ''
    const seen: boolean[] = []
    let toggle = () => {}
    const Probe = defineComponent({
      setup() {
        const sidebar = useSidebar()
        toggle = () => sidebar.setOpen(!sidebar.open.value)
        return () => h('i', { 'data-state': sidebar.state.value })
      },
    })
    const el = mount({
      render: () => h(SidebarProvider, { 'onUpdate:open': (v: boolean) => seen.push(v) }, () => h(Probe)),
    })
    expect(el.querySelector('i')?.getAttribute('data-state')).toBe('expanded')
    toggle()
    await nextTick()
    expect(seen).toEqual([false])
    expect(document.cookie).toBe('')
  })

  it('follows a controlled open prop', () => {
    const el = mount({ render: () => h(SidebarProvider, { open: false }, () => h(defineComponent({
      setup() {
        const sidebar = useSidebar()
        return () => h('i', { 'data-state': sidebar.state.value })
      },
    }))) })
    expect(el.querySelector('i')?.getAttribute('data-state')).toBe('collapsed')
  })
})
