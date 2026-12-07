import { describe, expect, it } from 'vitest'
import { activeNavName, parseSettingsTab, revealScrollLeft, SETTINGS_TABS, settingsTabRoute } from './settingsTabs'

describe('parseSettingsTab', () => {
  it.each([
    ['missing', undefined, 'general'],
    ['null', null, 'general'],
    ['empty', '', 'general'],
    ['general', 'general', 'general'],
    ['security', 'security', 'security'],
    ['notify', 'notify', 'notify'],
    ['rules', 'rules', 'rules'],
    ['template', 'template', 'template'],
    ['a removed tab', 'subscription', 'general'],
    ['unknown value', 'zzz', 'general'],
    ['wrong case', 'Notify', 'general'],
    ['an old route name', 'account', 'general'],
    ['not a string', 7, 'general'],
    ['repeated parameter takes the first', ['notify', 'security'], 'notify'],
    ['repeated parameter, first unknown', ['zzz', 'notify'], 'general'],
    ['empty list', [], 'general'],
  ])('%s', (_name, raw, want) => {
    expect(parseSettingsTab(raw)).toBe(want)
  })
})

describe('settingsTabRoute', () => {
  it.each(SETTINGS_TABS)('%s links to the settings page with only the tab in the query', (tab) => {
    expect(settingsTabRoute(tab)).toEqual({ name: 'settings', query: { tab } })
  })
})

describe('activeNavName', () => {
  const leaves = ['home', 'inbounds', 'routing', 'certs', ...SETTINGS_TABS]

  it.each([
    ['a plain page', ['home'], {}, 'home'],
    ['a child of the routing section counts as routing', ['routing', 'routeRules'], {}, 'routing'],
    ['settings without a tab is general', ['settings'], {}, 'general'],
    ['settings follows the tab', ['settings'], { tab: 'notify' }, 'notify'],
    ['settings, security', ['settings'], { tab: 'security' }, 'security'],
    ['settings, subscription rules', ['settings'], { tab: 'rules' }, 'rules'],
    ['settings, a removed tab is general', ['settings'], { tab: 'subscription' }, 'general'],
    ['an unknown tab is general, like the page itself', ['settings'], { tab: 'zzz' }, 'general'],
    ['other query keys do not matter', ['settings'], { tab: 'notify', foo: 'x' }, 'notify'],
    ['the tab does not leak onto other pages', ['inbounds'], { tab: 'notify' }, 'inbounds'],
    ['a route that is not in the menu', ['login'], {}, ''],
    ['no matched routes', [], {}, ''],
  ])('%s', (_name, matched, query, want) => {
    expect(activeNavName(matched, query, leaves)).toBe(want)
  })
})

describe('revealScrollLeft', () => {
  // 视口宽 336，内容宽 514（英文 360px 下的标签栏）；默认两边各留 8。
  const bar = { scroll: 0, size: 336, total: 514 }
  it.each([
    ['already fully visible: stays', bar, { start: 10, size: 60 }, 0],
    ['fits with exactly the margin to spare: stays', bar, { start: 8, size: 100 }, 0],
    ['cut off on the right: scrolls just enough, keeping the margin', { ...bar, total: 800 }, { start: 400, size: 70 }, 142],
    ['beyond the end: clamped to the maximum scroll', bar, { start: 440, size: 70 }, 178],
    ['partly visible on the right: scrolls the missing part', { scroll: 100, size: 300, total: 800 }, { start: 380, size: 60 }, 148],
    ['cut off on the left: scrolls back keeping the margin', { ...bar, scroll: 178 }, { start: 20, size: 60 }, 12],
    ['at the very start: clamped to 0', { ...bar, scroll: 50 }, { start: 0, size: 60 }, 0],
    ['content narrower than the view: never scrolls', { scroll: 0, size: 336, total: 300 }, { start: 200, size: 90 }, 0],
    ['unmeasured (all zero, as in a test DOM): 0', { scroll: 0, size: 0, total: 0 }, { start: 0, size: 0 }, 0],
  ])('%s', (_name, view, item, want) => {
    expect(revealScrollLeft(view, item)).toBe(want)
  })
})
