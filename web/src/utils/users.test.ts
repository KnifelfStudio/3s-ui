// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import { credentialsValid, deleteUserErrorText, emptyUserDraft, isValidPassword, isValidUuid, toUserInput, typedCredentials } from './users'

describe('deleteUserErrorText', () => {
  it('points at the route rules page on 409 and passes other errors through', () => {
    const text = deleteUserErrorText(new ApiError(409, 'conflict', 'user "a" is used by route rule 1'))
    expect(text).toContain('路由规则')
    expect(text).toContain('route rule 1')
    expect(deleteUserErrorText(new ApiError(404, 'user_not_found', ''))).toBe('这个用户不存在或已被删除')
  })
})

const UUID = '0b8f3a52-6c1d-4f0e-9a77-3d2f5c1e8b90'

describe('user credentials', () => {
  const draft = (patch: Partial<ReturnType<typeof emptyUserDraft>> = {}) => ({ ...emptyUserDraft([1, 2, 3]), name: ' alice ', ...patch })

  it('sends nothing extra when nothing was typed', () => {
    const d = draft({ credentials: { 1: { uuid: '  ', password: '' }, 2: {} } })
    expect(toUserInput(d)).toEqual({ name: 'alice', quota_bytes: 0, expires_at: null, reset_day: 0, inbound_ids: [1, 2, 3] })
  })

  it('sends the default password and only the typed overrides of selected inbounds, trimmed', () => {
    const d = draft({
      inboundIds: [1, 2],
      defaultPassword: ' Sup3r-secret.pw ',
      credentials: { 1: { uuid: ` ${UUID} ` }, 2: { password: 'another_pass.42' }, 3: { uuid: UUID } /* 没勾选，丢掉 */ },
    })
    expect(typedCredentials(d)).toEqual([
      { inbound_id: 1, uuid: UUID },
      { inbound_id: 2, password: 'another_pass.42' },
    ])
    expect(toUserInput(d)).toMatchObject({
      default_password: 'Sup3r-secret.pw',
      credentials: [{ inbound_id: 1, uuid: UUID }, { inbound_id: 2, password: 'another_pass.42' }],
    })
  })

  it('treats an override on an unselected inbound as nothing typed', () => {
    expect(typedCredentials(draft({ inboundIds: [1], credentials: { 3: { uuid: UUID } } }))).toEqual([])
  })

  it.each([
    ['short', false],
    ['exactly8', true],
    ['has space1', false],
    ['quote"quote1', false],
    ['a.b_c~d-e9', true],
    ['x'.repeat(64), true],
    ['x'.repeat(65), false],
  ])('password %j valid = %s', (s, ok) => expect(isValidPassword(s)).toBe(ok))

  it.each([
    [UUID, true],
    [UUID.toUpperCase(), true],
    ['not-a-uuid', false],
    [UUID.replaceAll('-', ''), false],
  ])('uuid %j valid = %s', (s, ok) => expect(isValidUuid(s)).toBe(ok))

  it('blocks saving when a typed value is malformed', () => {
    expect(credentialsValid(draft())).toBe(true)
    expect(credentialsValid(draft({ defaultPassword: 'short' }))).toBe(false)
    expect(credentialsValid(draft({ credentials: { 1: { uuid: 'nope' } } }))).toBe(false)
    expect(credentialsValid(draft({ credentials: { 1: { password: 'short' } } }))).toBe(false)
    expect(credentialsValid(draft({ defaultPassword: 'Sup3r-secret.pw', credentials: { 1: { uuid: UUID } } }))).toBe(true)
  })
})
