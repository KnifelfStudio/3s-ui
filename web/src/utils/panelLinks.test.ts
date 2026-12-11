import { describe, expect, it } from 'vitest'
import { PANEL_TARGETS, panelRoute } from './panelLinks'
import { settingsTabRoute } from './settingsTabs'

describe('panelRoute', () => {
  it('maps targets to routes', () => {
    expect(panelRoute({ target: 'certs' })).toEqual({ name: 'certs' })
    expect(panelRoute({ target: 'routing' })).toEqual({ name: 'routeRules' })
    expect(panelRoute({ target: 'logs' })).toEqual({ name: 'home', query: { open: 'logs' } })
    expect(panelRoute({ target: 'settings-general' })).toEqual(settingsTabRoute('general'))
    expect(panelRoute({ target: 'new-user' })).toEqual({ name: 'users', query: { new: '1' } })
    expect(panelRoute({ target: 'edit-inbound', id: 3, tab: 'security' })).toEqual({ name: 'inbounds', query: { edit: '3', tab: 'security' } })
  })
  it('knows every listed target', () => {
    for (const target of PANEL_TARGETS) expect(panelRoute({ target, id: 1 })).not.toBeNull()
  })
  it('rejects anything outside the list', () => {
    expect(panelRoute({ target: 'https://evil.test' })).toBeNull()
    expect(panelRoute({ target: 'edit-inbound' })).toBeNull()
  })
})
