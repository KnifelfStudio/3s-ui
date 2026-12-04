import { describe, expect, it } from 'vitest'
import type { ConnectionsReport } from '../api/connections'
import type { User } from '../api/users'
import { countByState, filterUsers, inboundTags, onlineUserIds, pageOf, sortUsers, usageRatio, type UserFilter } from './userList'

const GB = 1024 ** 3

const user = (id: number, patch: Partial<User> = {}): User => ({
  id,
  name: `user${id}`,
  enabled: true,
  quota_bytes: 0,
  expires_at: null,
  reset_day: 0,
  inbound_ids: [],
  created_at: '2026-01-01T00:00:00Z',
  used_bytes: 0,
  state: 'active',
  ...patch,
})

const ids = (users: User[]) => users.map((u) => u.id)

describe('countByState', () => {
  const users = [
    user(1),
    user(2),
    user(3, { state: 'expiring' }),
    user(4, { state: 'exhausted' }),
    user(5, { state: 'exhausted' }),
    user(6, { state: 'expired' }),
    user(7, { state: 'disabled', enabled: false }),
  ]

  it('counts every state and the online ones', () => {
    expect(countByState(users, new Set([1, 4]))).toEqual({ total: 7, online: 2, active: 2, expiring: 1, exhausted: 2, expired: 1, disabled: 1 })
  })

  it('has an online count of null when online is unknown, without touching the others', () => {
    expect(countByState(users, null)).toEqual({ total: 7, online: null, active: 2, expiring: 1, exhausted: 2, expired: 1, disabled: 1 })
  })

  it('does not count online ids that are not in the list (a user deleted since)', () => {
    expect(countByState(users, new Set([1, 99])).online).toBe(1)
  })

  it('is all zero for an empty list, and online is 0 (not null) when it is known', () => {
    expect(countByState([], new Set())).toEqual({ total: 0, online: 0, active: 0, expiring: 0, exhausted: 0, expired: 0, disabled: 0 })
  })

  it('has per-state counts that add up to the total', () => {
    const c = countByState(users, null)
    expect(c.active + c.expiring + c.exhausted + c.expired + c.disabled).toBe(c.total)
  })
})

describe('filterUsers', () => {
  const users = [
    user(1, { name: 'Alice', inbound_ids: [10, 11] }),
    user(2, { name: 'bob', inbound_ids: [11], state: 'expiring' }),
    user(3, { name: 'alicia', inbound_ids: [], state: 'disabled', enabled: false }),
    user(4, { name: 'Carol', inbound_ids: [10], state: 'exhausted' }),
    user(5, { name: 'dave', inbound_ids: [11], state: 'expired' }),
  ]
  const online = new Set([1, 5])
  const none: UserFilter = { state: null, inboundId: null, query: '' }
  const by = (patch: Partial<UserFilter>, on: ReadonlySet<number> | null = online) => ids(filterUsers(users, { ...none, ...patch }, on))

  it('returns everyone, in order, when nothing is filtered', () => {
    expect(by({})).toEqual([1, 2, 3, 4, 5])
  })

  it.each([
    ['active', [1]],
    ['expiring', [2]],
    ['disabled', [3]],
    ['exhausted', [4]],
    ['expired', [5]],
    ['online', [1, 5]],
  ] as const)('keeps only the %s users', (state, want) => {
    expect(by({ state })).toEqual(want)
  })

  it('matches each state filter against the count of that state', () => {
    const counts = countByState(users, online)
    expect(by({ state: 'active' })).toHaveLength(counts.active)
    expect(by({ state: 'expiring' })).toHaveLength(counts.expiring)
    expect(by({ state: 'exhausted' })).toHaveLength(counts.exhausted)
    expect(by({ state: 'expired' })).toHaveLength(counts.expired)
    expect(by({ state: 'disabled' })).toHaveLength(counts.disabled)
    expect(by({ state: 'online' })).toHaveLength(counts.online!)
  })

  it('ignores the online filter when online is unknown (the strip cell cannot be selected then)', () => {
    expect(by({ state: 'online' }, null)).toEqual([1, 2, 3, 4, 5])
  })

  it('shows nobody for the online filter when it is known and empty', () => {
    expect(by({ state: 'online' }, new Set())).toEqual([])
  })

  it.each([
    [10, [1, 4]],
    [11, [1, 2, 5]],
    [12, []],
  ])('keeps the users bound to inbound %i', (inboundId, want) => {
    expect(by({ inboundId })).toEqual(want)
  })

  it.each([
    ['ali', [1, 3]],
    ['ALICE', [1]],
    ['  bob  ', [2]],
    ['o', [2, 4]],
    ['   ', [1, 2, 3, 4, 5]],
    ['zzz', []],
  ])('searches the name by %j', (query, want) => {
    expect(by({ query })).toEqual(want)
  })

  it('combines state, inbound and search', () => {
    expect(by({ state: 'online', inboundId: 11 })).toEqual([1, 5])
    expect(by({ state: 'online', inboundId: 11, query: 'dav' })).toEqual([5])
    expect(by({ state: 'exhausted', inboundId: 11 })).toEqual([])
    expect(by({ inboundId: 10, query: 'c' })).toEqual([1, 4])
  })

  it('does not change the input list', () => {
    const copy = [...users]
    filterUsers(users, { state: 'active', inboundId: 10, query: 'a' }, online)
    expect(users).toEqual(copy)
  })
})

describe('sortUsers', () => {
  const sorted = (users: User[], key: Parameters<typeof sortUsers>[1], dir: 'asc' | 'desc') => ids(sortUsers(users, key, dir))

  it('sorts by creation time, ties broken by id', () => {
    const users = [
      user(3, { created_at: '2026-03-01T00:00:00Z' }),
      user(1, { created_at: '2026-02-01T00:00:00Z' }),
      user(2, { created_at: '2026-02-01T00:00:00Z' }),
      user(4, { created_at: '2026-01-01T00:00:00Z' }),
    ]
    expect(sorted(users, 'created', 'asc')).toEqual([4, 1, 2, 3])
    expect(sorted(users, 'created', 'desc')).toEqual([3, 2, 1, 4])
  })

  it('sorts names ignoring case and with numbers in numeric order', () => {
    const users = [user(1, { name: 'user10' }), user(2, { name: 'bob' }), user(3, { name: 'user2' }), user(4, { name: 'Alice' })]
    expect(sorted(users, 'name', 'asc')).toEqual([4, 2, 3, 1])
    expect(sorted(users, 'name', 'desc')).toEqual([1, 3, 2, 4])
  })

  describe('by used', () => {
    // 按用量占配额的比例排：1 号 5%，2 号 100%，3 号不限配额（没有比例，当作最小，哪怕用得最多），4 号 50%，5 号一点没用。
    const users = [
      user(1, { quota_bytes: 100 * GB, used_bytes: 5 * GB }),
      user(2, { quota_bytes: 2 * GB, used_bytes: 2 * GB }),
      user(3, { quota_bytes: 0, used_bytes: 500 * GB }),
      user(4, { quota_bytes: 10 * GB, used_bytes: 5 * GB }),
      user(5, { quota_bytes: 10 * GB, used_bytes: 0 }),
    ]

    it('puts unlimited users first ascending and last descending', () => {
      expect(sorted(users, 'used', 'asc')).toEqual([3, 5, 1, 4, 2])
      expect(sorted(users, 'used', 'desc')).toEqual([2, 4, 1, 5, 3])
    })

    it('puts a user over the quota after one exactly at it', () => {
      const over = [user(1, { quota_bytes: GB, used_bytes: 2 * GB }), user(2, { quota_bytes: GB, used_bytes: GB })]
      expect(sorted(over, 'used', 'asc')).toEqual([2, 1])
    })

    it('breaks ties by id', () => {
      const same = [user(2, { quota_bytes: 0 }), user(1, { quota_bytes: 0 }), user(3, { quota_bytes: GB, used_bytes: 0 })]
      expect(sorted(same, 'used', 'asc')).toEqual([1, 2, 3])
    })
  })

  describe('by expiry', () => {
    const users = [
      user(1, { expires_at: '2027-06-01T00:00:00Z' }),
      user(2, { expires_at: null }),
      user(3, { expires_at: '2026-12-01T00:00:00Z' }),
      user(4, { expires_at: null }),
    ]

    it('puts never-expiring users last ascending', () => {
      expect(sorted(users, 'expires', 'asc')).toEqual([3, 1, 2, 4])
    })

    it('puts never-expiring users first descending', () => {
      expect(sorted(users, 'expires', 'desc')).toEqual([4, 2, 1, 3])
    })

    it('sorts already-expired dates before later ones like any other date', () => {
      const mixed = [user(1, { expires_at: '2026-01-01T00:00:00Z', state: 'expired' }), user(2, { expires_at: '2025-01-01T00:00:00Z', state: 'expired' })]
      expect(sorted(mixed, 'expires', 'asc')).toEqual([2, 1])
    })
  })

  it('returns a new array and leaves the input alone', () => {
    const users = [user(2, { name: 'b' }), user(1, { name: 'a' })]
    const out = sortUsers(users, 'name', 'asc')
    expect(out).not.toBe(users)
    expect(ids(users)).toEqual([2, 1])
  })

  it('handles an empty list', () => {
    expect(sortUsers([], 'used', 'desc')).toEqual([])
  })
})

describe('onlineUserIds', () => {
  const conn = (user_id: number) => ({ id: `c${Math.random()}`, network: 'tcp', inbound_id: 1, user_id, source_ip: '1.1.1.1', source_port: 1, destination: 'a:1', outbound: 'direct', start: '', up_bytes: 0, down_bytes: 0 })
  const report = (patch: Partial<ConnectionsReport>): ConnectionsReport => ({ available: true, reason: '', now: '', connections: [], ...patch })

  it('is null while there is no report, and when the report is unavailable', () => {
    expect(onlineUserIds(null)).toBeNull()
    expect(onlineUserIds(report({ available: false, reason: 'not_running' }))).toBeNull()
    expect(onlineUserIds(report({ available: false, reason: 'unsupported' }))).toBeNull()
  })

  it('is empty (not null) when nobody is connected', () => {
    expect(onlineUserIds(report({}))).toEqual(new Set())
  })

  it('collects each user once and leaves out connections no user was matched to', () => {
    expect(onlineUserIds(report({ connections: [conn(3), conn(0), conn(3), conn(7)] }))).toEqual(new Set([3, 7]))
  })
})

describe('usageRatio', () => {
  it.each([
    [{ quota_bytes: 10 * GB, used_bytes: 5 * GB }, 0.5],
    [{ quota_bytes: 10 * GB, used_bytes: 0 }, 0],
    [{ quota_bytes: GB, used_bytes: 2 * GB }, 2],
    [{ quota_bytes: 0, used_bytes: 5 * GB }, null],
  ])('%j is %s of the quota (null = unlimited)', (patch, want) => {
    expect(usageRatio(user(1, patch))).toBe(want)
  })
})

describe('pageOf', () => {
  // 25 行、每页 10 条：1–10 在第 1 页，11–20 在第 2 页，21–25 在第 3 页。
  const rows = Array.from({ length: 25 }, (_, i) => user(i + 1))

  it.each([
    [1, 1],
    [10, 1],
    [11, 2],
    [20, 2],
    [21, 3],
    [25, 3],
  ])('puts user %s on page %s', (id, want) => {
    expect(pageOf(rows, id, 10)).toBe(want)
  })

  it('is null when the row is filtered out or the list is empty, so the caller leaves the page alone', () => {
    expect(pageOf(rows, 99, 10)).toBeNull()
    expect(pageOf([], 1, 10)).toBeNull()
  })
})

describe('inboundTags', () => {
  const names = new Map([
    [1, 'vless'],
    [2, 'trojan'],
    [3, 'hy2'],
    [4, 'tuic'],
  ])

  it.each([
    [[], [], []],
    [[1], ['vless'], []],
    [[1, 2], ['vless', 'trojan'], []],
    [[1, 2, 3], ['vless', 'trojan'], ['hy2']],
    [[4, 3, 2, 1], ['tuic', 'hy2'], ['trojan', 'vless']],
  ])('shows the first two of %j and folds the rest', (boundIds, shown, hidden) => {
    expect(inboundTags(boundIds, names)).toEqual({ shown, hidden })
  })

  it('falls back to #id for an inbound that is not in the list', () => {
    expect(inboundTags([1, 9], names)).toEqual({ shown: ['vless', '#9'], hidden: [] })
  })

  it('takes the number shown from the caller', () => {
    expect(inboundTags([1, 2, 3], names, 1)).toEqual({ shown: ['vless'], hidden: ['trojan', 'hy2'] })
  })
})
