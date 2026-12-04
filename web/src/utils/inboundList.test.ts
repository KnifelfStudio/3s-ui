// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import type { InboundHealth, PortState } from '../api/health'
import type { Inbound } from '../api/inbounds'
import type { TrafficReport } from '../api/traffic'
import type { User } from '../api/users'
import { filterUsers } from './userList'
import { boundUsers, countInbounds, filterInbounds, lacksUsers, trafficTotals, type InboundFilter } from './inboundList'

const inbound = (id: number, patch: Partial<Inbound> = {}): Inbound => ({
  id,
  name: `in${id}`,
  protocol: 'vless',
  port: 20000 + id,
  enabled: true,
  listener: {},
  tls: { mode: 'reality' },
  transport: { type: 'tcp' },
  options: {},
  created_at: '2026-01-01T00:00:00Z',
  ...patch,
})

const user = (id: number, inbound_ids: number[]): User => ({
  id,
  name: `user${id}`,
  enabled: true,
  quota_bytes: 0,
  expires_at: null,
  reset_day: 0,
  inbound_ids,
  created_at: '2026-01-01T00:00:00Z',
  used_bytes: 0,
  state: 'active',
})

const health = (...entries: [number, PortState][]): ReadonlyMap<number, InboundHealth> =>
  new Map(entries.map(([id, state]) => [id, { inbound_id: id, name: `in${id}`, protocol: 'vless', port: 20000 + id, network: 'tcp', state, detail: '' }]))

const ids = (list: Inbound[]) => list.map((i) => i.id)

describe('countInbounds', () => {
  const list = [inbound(1), inbound(2, { enabled: false }), inbound(3), inbound(4)]

  it('counts all, enabled, and the enabled ones with a port problem', () => {
    const h = health([1, 'ok'], [3, 'not_listening'], [4, 'occupied_by_other'])
    expect(countInbounds(list, h)).toEqual({ total: 4, enabled: 3, abnormal: 2 })
  })

  it('does not count unknown (could not be checked) as abnormal', () => {
    expect(countInbounds(list, health([1, 'unknown'], [3, 'ok'])).abnormal).toBe(0)
  })

  it('ignores a stale problem report for an inbound that is disabled now', () => {
    expect(countInbounds(list, health([2, 'not_listening'])).abnormal).toBe(0)
  })

  it('does not count inbounds the report has no entry for (just created)', () => {
    expect(countInbounds(list, health([1, 'not_listening'])).abnormal).toBe(1)
  })

  it('has abnormal null (not 0) when there is no health data', () => {
    expect(countInbounds(list, null)).toEqual({ total: 4, enabled: 3, abnormal: null })
  })

  it('is zero for an empty list', () => {
    expect(countInbounds([], health())).toEqual({ total: 0, enabled: 0, abnormal: 0 })
  })
})

describe('filterInbounds', () => {
  const list = [
    inbound(1, { name: 'Reality-HK', protocol: 'vless', port: 443 + 1000 }),
    inbound(2, { name: 'trojan-ws', protocol: 'trojan', port: 8443, enabled: false }),
    inbound(3, { name: 'hy2-fast', protocol: 'hysteria2', port: 31443 }),
    inbound(4, { name: 'vless-grpc', protocol: 'vless', port: 23456 }),
  ]
  const h = health([1, 'ok'], [3, 'not_listening'], [4, 'occupied_by_other'])
  const none: InboundFilter = { state: null, protocol: null, query: '' }
  const by = (patch: Partial<InboundFilter>, health: ReadonlyMap<number, InboundHealth> | null = h) => ids(filterInbounds(list, { ...none, ...patch }, health))

  it('returns everything, in order, when nothing is filtered (empty or blank query)', () => {
    expect(by({})).toEqual([1, 2, 3, 4])
    expect(by({ query: '   ' })).toEqual([1, 2, 3, 4])
  })

  it.each([
    ['enabled', [1, 3, 4]],
    ['abnormal', [3, 4]],
  ] as const)('keeps only the %s inbounds', (state, want) => {
    expect(by({ state })).toEqual(want)
  })

  it('matches each strip filter against its count, by construction', () => {
    const counts = countInbounds(list, h)
    expect(by({ state: 'enabled' })).toHaveLength(counts.enabled)
    expect(by({ state: 'abnormal' })).toHaveLength(counts.abnormal!)
    expect(by({})).toHaveLength(counts.total)
  })

  it('ignores the abnormal filter when there is no health data (that strip cell cannot be selected then)', () => {
    expect(by({ state: 'abnormal' }, null)).toEqual([1, 2, 3, 4])
  })

  it('shows nothing for the abnormal filter when health is known and nothing is wrong', () => {
    expect(by({ state: 'abnormal' }, health([1, 'ok']))).toEqual([])
  })

  it.each([
    ['vless', [1, 4]],
    ['trojan', [2]],
    ['hysteria2', [3]],
    ['tuic', []],
  ] as const)('keeps the %s inbounds', (protocol, want) => {
    expect(by({ protocol })).toEqual(want)
  })

  it.each([
    ['reality', [1]],
    ['  GRPC ', [4]],
    ['hy2', [3]],
    ['zzz', []],
    ['23456', [4]],
    ['443', [1, 2, 3]],
    ['8443', [2]],
  ])('searches name and port by %j', (query, want) => {
    expect(by({ query })).toEqual(want)
  })

  it('combines state, protocol and search', () => {
    expect(by({ state: 'abnormal', protocol: 'vless' })).toEqual([4])
    expect(by({ state: 'enabled', protocol: 'vless', query: 'reality' })).toEqual([1])
    expect(by({ state: 'abnormal', protocol: 'trojan' })).toEqual([])
    expect(by({ protocol: 'vless', query: '4' })).toEqual([1, 4])
  })

  it('does not change the input list', () => {
    const copy = [...list]
    filterInbounds(list, { state: 'enabled', protocol: 'vless', query: 'a' }, h)
    expect(list).toEqual(copy)
  })
})

describe('boundUsers', () => {
  const users = [user(1, [10, 11]), user(2, [11]), user(3, []), user(4, [10])]

  it.each([
    [10, [1, 4]],
    [11, [1, 2]],
    [12, []],
  ])('lists the users bound to inbound %i, in list order', (inboundId, want) => {
    expect(boundUsers(users, inboundId).map((u) => u.id)).toEqual(want)
  })

  it('is empty when there are no users', () => {
    expect(boundUsers([], 10)).toEqual([])
  })

  it('agrees with the users page: the users it filters by an inbound are the ones listed under it', () => {
    for (const id of [10, 11, 12]) {
      const onUsersPage = filterUsers(users, { state: null, inboundId: id, query: '' }, null)
      expect(boundUsers(users, id)).toEqual(onUsersPage)
    }
  })
})

describe('trafficTotals', () => {
  const report = (patch: Partial<TrafficReport>): TrafficReport => ({ available: true, reason: '', users: [], ...patch })

  it('adds up and down over all users', () => {
    const users = [
      { user_id: 1, up_bytes: 100, down_bytes: 1000 },
      { user_id: 2, up_bytes: 5, down_bytes: 50 },
    ]
    expect(trafficTotals(report({ users }))).toEqual({ up: 105, down: 1050 })
  })

  it('is 0 (known) when stats are available and nobody has traffic', () => {
    expect(trafficTotals(report({}))).toEqual({ up: 0, down: 0 })
  })

  it.each([
    ['no report yet', null],
    ['not running', report({ available: false, reason: 'not_running' })],
    ['unsupported', report({ available: false, reason: 'unsupported' })],
  ])('is null (unknown, not 0) when %s', (_, r) => {
    expect(trafficTotals(r)).toBeNull()
  })

  it('ignores leftover numbers in an unavailable report', () => {
    expect(trafficTotals(report({ available: false, reason: 'not_running', users: [{ user_id: 1, up_bytes: 9, down_bytes: 9 }] }))).toBeNull()
  })
})

describe('lacksUsers', () => {
  const naive = inbound(1, { protocol: 'naive' })
  const withState = (state: User['state']): User => ({ ...user(1, [1]), state })

  it.each([
    ['naive, no bound users', naive, [], true],
    ['naive, an active user', naive, [withState('active')], false],
    ['naive, an expiring user still counts', naive, [withState('expiring')], false],
    ['naive, only unusable users', naive, [withState('disabled'), withState('expired'), withState('exhausted')], true],
    ['snell, no bound users', inbound(2, { protocol: 'snell' }), [], true],
    ['vless never needs users', inbound(3), [], false],
    ['users not loaded: no verdict', naive, null, false],
  ] as const)('%s', (_, inb, bound, want) => {
    expect(lacksUsers(inb, bound as User[] | null)).toBe(want)
  })
})
