// @vitest-environment happy-dom
import { createApp, h } from 'vue'
import { describe, expect, it } from 'vitest'
import { Progress } from '.'

// indicatorClass 是对生成物的本地改动（见 Progress.vue 头部）：重新生成组件会丢掉它，这里守住。
function indicatorClasses(indicatorClass?: string) {
  const el = document.createElement('div')
  createApp({ render: () => h(Progress, { modelValue: 40, indicatorClass }) }).mount(el)
  return el.querySelector('[data-slot=progress-indicator]')!.className.split(/\s+/)
}

describe('Progress indicatorClass', () => {
  it('keeps the primary indicator when not given', () => {
    expect(indicatorClasses()).toContain('bg-primary')
  })
  it('replaces the indicator colour instead of stacking with it', () => {
    const classes = indicatorClasses('bg-amber-500')
    expect(classes).toContain('bg-amber-500')
    expect(classes).not.toContain('bg-primary')
  })
})
