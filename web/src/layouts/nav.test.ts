// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import type { RouteLocationRaw } from 'vue-router'
import { router } from '../router'
import { activeNavName } from '../utils/settingsTabs'
import { flattenNav, nav, navLabelKey, navPaletteItems, navTarget, navTrail, paletteActions } from './nav'

// 菜单、命令面板与路由表是三份各写各的清单：这里用真实的路由表核对它们对得上（高亮、书签、面板条目）。
const leaves = flattenNav(nav).map((n) => n.name)
const activeAt = (to: Parameters<typeof router.resolve>[0]) => {
  const r = router.resolve(to)
  return activeNavName(
    r.matched.map((m) => m.name),
    r.query,
    leaves,
  )
}

describe('菜单高亮', () => {
  it.each([
    ['总览', '/', 'home'],
    ['入站', '/inbounds', 'inbounds'],
    ['出站', '/routing/outbounds', 'outbounds'],
    ['路由的缺省页', '/routing', 'routing'],
    ['路由规则', '/routing/rules', 'routing'],
    ['DNS 是路由的页内标签', '/routing/dns', 'routing'],
    ['面板设置的标签', '/settings?tab=notify', 'notify'],
    ['面板设置缺省是通用', '/settings', 'general'],
    ['证书', '/certs', 'certs'],
  ])('%s', (_name, path, want) => {
    expect(activeAt(path)).toBe(want)
  })

  it.each(leaves)('菜单项 %s 点开后高亮的就是它自己', (name) => {
    expect(activeAt(navTarget(flattenNav(nav).find((n) => n.name === name)!))).toBe(name)
  })
})

describe('书签', () => {
  it.each([
    ['/routing', 'routing'],
    ['/routing/rules', 'routeRules'],
    ['/routing/outbounds', 'outbounds'],
    ['/routing/dns', 'dns'],
  ])('%s 仍是一个页面，不落到兜底', (path, name) => {
    expect(router.resolve(path).name).toBe(name)
  })

  it('/routing 进入路由规则', () => {
    const redirect = router.getRoutes().find((r) => r.name === 'routing')?.redirect
    expect(redirect).toEqual({ name: 'routeRules' })
  })
})

// router.resolve 不跟随重定向，所以直接看路由记录的 redirect 指向哪里。
describe('旧路径的重定向', () => {
  it.each([
    ['/logs', '/?open=logs'],
    ['/backup', '/?open=backup'],
    ['/notify', '/settings?tab=notify'],
    ['/security', '/settings?tab=security'],
    ['/account', '/settings?tab=security'],
  ])('%s 落到 %s', (path, want) => {
    const redirect = router.getRoutes().find((r) => r.path === path)?.redirect
    expect(redirect, path).toBeDefined()
    expect(router.resolve(redirect as RouteLocationRaw).fullPath).toBe(want)
  })
})

describe('命令面板的页面条目', () => {
  it('页面条目与动作都指向真实的页面', () => {
    for (const item of [...navPaletteItems, ...paletteActions]) expect(router.resolve(item.to).matched, item.key).not.toHaveLength(0)
  })

  it('DNS 作为「路由」下的页内标签可以搜到', () => {
    const dns = navPaletteItems.find((i) => i.key === 'dns')
    expect(dns).toMatchObject({ labelKey: 'nav.dns', groupKey: 'nav.routing', to: { name: 'dns' } })
    expect(activeAt(dns!.to)).toBe('routing')
  })

  it('出站与路由各有一条', () => {
    expect(navPaletteItems.filter((i) => ['outbounds', 'routing'].includes(i.key)).map((i) => i.to)).toEqual([{ name: 'outbounds' }, { name: 'routing' }])
  })
})

describe('顶栏页名', () => {
  it.each([
    [{ name: 'inbounds' }, ['nav.inbounds']],
    [{ name: 'dns' }, ['nav.routing']],
    [{ name: 'settings', query: { tab: 'notify' } }, ['nav.settings', 'nav.notify']],
  ])('%o -> %o', (to, want) => {
    expect(navTrail(activeAt(to)).map(navLabelKey)).toEqual(want)
  })

  it('不在菜单里的页面没有页名', () => {
    expect(navTrail(undefined)).toEqual([])
  })
})
