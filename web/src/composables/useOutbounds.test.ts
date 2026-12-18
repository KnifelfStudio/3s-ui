// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useOutbounds } from './useOutbounds'

const { createOutbound, createRouteRule, error } = vi.hoisted(() => ({ createOutbound: vi.fn(), createRouteRule: vi.fn(), error: vi.fn() }))
vi.mock('../api/outbounds', () => ({ createOutbound }))
vi.mock('../api/routeRules', () => ({ createRouteRule, listRouteRules: vi.fn(), getRouteSettings: vi.fn() }))
vi.mock('../api/dns', () => ({ listDnsServers: vi.fn() }))
vi.mock('vue-sonner', () => ({ toast: { error } }))

const input = { tag: 'tor', type: 'tor' as const, options: {} }

beforeEach(() => {
  vi.resetAllMocks()
  createOutbound.mockResolvedValue({ id: 1, ...input })
  createRouteRule.mockResolvedValue({ id: 7 })
})

describe('useOutbounds.create', () => {
  it('only creates the outbound by default', async () => {
    await useOutbounds().create(input)
    expect(createRouteRule).not.toHaveBeenCalled()
  })

  it('adds the .onion rule pointing at the created outbound', async () => {
    const o = useOutbounds()
    await o.create(input, true)
    expect(createRouteRule).toHaveBeenCalledWith(expect.objectContaining({ match: { domain_suffix: ['onion'] }, action: 'route', outbound: 'tor' }))
    expect(o.refs.value.rules).toHaveLength(1)
  })

  it('keeps the outbound and only warns when the rule fails', async () => {
    createRouteRule.mockRejectedValue(new Error('boom'))
    const o = useOutbounds()
    await expect(o.create(input, true)).resolves.toBeUndefined()
    expect(o.outbounds.value).toHaveLength(1)
    expect(error).toHaveBeenCalledOnce()
  })
})
